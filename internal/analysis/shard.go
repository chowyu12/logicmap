package analysis

import (
	"bytes"

	"encoding/json"
	"fmt"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Rules are discovered only for a reachable dynamic model call. Never run
// workspace code, or import a different version of a helper on a cache miss.
type shardRule struct {
	selector                               *method
	readSite                               string
	configRead                             string
	skipMissing                            bool
	startupFile                            string
	loading                                []string
	namespace, prefix, idField, tableField string
	width, offset, bits                    int
	positive, numeric                      bool
	evidence                               []string
}

func (r *resolver) shardPackage(src *source, alias string) *unit {
	if alias == "" {
		return src.unit
	}
	if units := r.imports(src, alias); len(units) == 1 && (units[0].cacheKey == "" || units[0].cacheKey == src.requires[src.imports[alias]]) {
		r.load(units[0])
		return units[0]
	}
	imp := src.imports[alias]
	key := src.requires[imp]
	mod, _, _ := strings.Cut(key, "@")
	dir, err := moduleDir(key)
	if err != nil || !(imp == mod || strings.HasPrefix(imp, mod+"/")) || strings.Contains(imp, "..") {
		return nil
	}
	dir = filepath.Join(dir, strings.TrimPrefix(imp, mod))
	files, _ := os.ReadDir(dir)
	u := &unit{cacheKey: key}
	for _, file := range files {
		name := file.Name()
		if !file.Type().IsRegular() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		info, err := file.Info()
		if err != nil || info.Size() > configLimit {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		u.files = append(u.files, &source{unit: u, path: name, data: data})
	}
	r.load(u)
	return u
}
func shardFunction(u *unit, name string) *method {
	if u == nil {
		return nil
	}
	var found *method
	for _, group := range u.funcs {
		for _, m := range group {
			if m.decl.Name.Name == name && m.decl.Recv == nil {
				if found != nil {
					return nil
				}
				found = m
			}
		}
	}
	return found
}
func shardInt(e ast.Expr) (int, bool) {
	n, ok := e.(*ast.BasicLit)
	if !ok || n.Kind != token.INT {
		return 0, false
	}
	v, err := strconv.Atoi(n.Value)
	return v, err == nil
}

func (s *shardRule) schema(fn *method, field string) {
	if fn == nil {
		return
	}
	u := fn.src.unit
	var id, typ string
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		switch a := n.(type) {
		case *ast.CallExpr:
			if shortName(a.Fun) == "HasPrefix" && len(a.Args) == 2 {
				s.prefix = lit(a.Args[1])
				if s.prefix == "" {
					s.prefix = lit(u.globals[ident(a.Args[1])].expr)
				}
			}
		case *ast.AssignStmt:
			if len(a.Lhs) != 1 || len(a.Rhs) != 1 {
				return true
			}
			if ix, ok := a.Lhs[0].(*ast.IndexExpr); ok {
				if key, ok := ix.Index.(*ast.SelectorExpr); ok && ident(key.X) == ident(a.Rhs[0]) {
					id = key.Sel.Name
					_, val := (redisScope{m: fn}).resolve(a.Rhs[0])
					if obj, ok := val.(*ast.CompositeLit); ok {
						typ = ident(obj.Type)
					}
				}
			}
		}
		return true
	})
	if typ == "" {
		return
	}
	for _, file := range u.files {
		if file.tree == nil {
			continue
		}
		for _, decl := range file.tree.Decls {
			d, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range d.Specs {
				t, ok := spec.(*ast.TypeSpec)
				if !ok || t.Name.Name != typ {
					continue
				}
				obj, ok := t.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, f := range obj.Fields.List {
					if len(f.Names) != 1 || f.Tag == nil {
						continue
					}
					tag, _, _ := strings.Cut(reflect.StructTag(lit(f.Tag)).Get("json"), ",")
					switch f.Names[0].Name {
					case id:
						s.idField = tag
					case field:
						s.tableField = tag
					}
				}
			}
		}
	}
	if s.idField == "" || s.tableField == "" {
		return
	}
	s.evidence = append(s.evidence, fn.src.path+" · "+fn.decl.Name.Name)
}
func (s *shardRule) mapping(cfg *redisConfigs, f *source, group, table string) {
	r := cfg.resolver
	for _, u := range r.dirs {
		if u.repo != f.repo || u.moduleRoot != f.moduleRoot {
			continue
		}
		for _, src := range u.files {
			if !bytes.Contains(src.data, []byte(group)) || !r.parseSource(src) {
				continue
			}
			for _, decl := range src.tree.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				var dest string
				for _, stmt := range fn.Body.List {
					if a, ok := stmt.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && shortName(a.Lhs[0]) == group {
						if len(a.Rhs) != 1 {
							continue
						}
						if decode, ok := a.Rhs[0].(*ast.CallExpr); ok && len(decode.Args) == 1 {
							if sel, ok := decode.Fun.(*ast.SelectorExpr); ok {
								s.bindConfig(cfg, src, fn, decode, group)
								s.schema(shardFunction(r.shardPackage(src, ident(sel.X)), sel.Sel.Name), table)
								s.evidence = append(s.evidence, src.path+" · "+fn.Name.Name)
								if s.tableField != "" {
									return
								}
							}
						}
						dest = ident(a.Rhs[0])
					}
				}
				if dest == "" {
					continue
				}
				for _, stmt := range fn.Body.List {
					loop, ok := stmt.(*ast.RangeStmt)
					if !ok {
						continue
					}
					_, expr := (redisScope{m: &method{src: src, decl: fn}}).resolve(loop.X)
					decode, ok := expr.(*ast.CallExpr)
					if !ok || len(decode.Args) != 1 {
						continue
					}
					sel, ok := decode.Fun.(*ast.SelectorExpr)
					if !ok {
						continue
					}
					for _, st := range loop.Body.List {
						a, ok := st.(*ast.AssignStmt)
						if !ok || len(a.Lhs) != 1 {
							continue
						}
						ix, ok := a.Lhs[0].(*ast.IndexExpr)
						if !ok || ident(ix.X) != dest || ident(ix.Index) != ident(loop.Key) {
							continue
						}
						obj, ok := bare(a.Rhs[0]).(*ast.CompositeLit)
						if !ok {
							continue
						}
						for _, it := range obj.Elts {
							kv, ok := it.(*ast.KeyValueExpr)
							if !ok || ident(kv.Key) != table {
								continue
							}
							field, ok := kv.Value.(*ast.SelectorExpr)
							if !ok || ident(field.X) != ident(loop.Value) {
								continue
							}
							s.bindConfig(cfg, src, fn, decode, group)
							s.schema(shardFunction(r.shardPackage(src, ident(sel.X)), sel.Sel.Name), field.Sel.Name)
							s.evidence = append(s.evidence, src.path+" · "+fn.Name.Name)
							return
						}
					}
				}
			}
		}
	}
}

// Follow the prefix slice through decimal conversions, including an if initializer.
// Require the computed value to be returned by the parser.
func (s *shardRule) parser(m *method) bool {
	if m == nil || m.decl.Type.Params.NumFields() != 1 || len(m.decl.Type.Params.List[0].Names) != 1 {
		return false
	}
	input := m.decl.Type.Params.List[0].Names[0].Name
	type step struct{ width, bits, offset int }
	vars := map[string]step{input: {}}
	var expr func(ast.Expr) step
	expr = func(e ast.Expr) step {
		switch x := e.(type) {
		case *ast.Ident:
			return vars[x.Name]
		case *ast.SliceExpr:
			if _, ok := vars[ident(x.X)]; !ok || x.Low != nil && m.src.text(x.Low) != "0" {
				break
			}
			if w, ok := shardInt(x.High); ok && w > 0 && w <= 18 {
				return step{width: w}
			}
		case *ast.CallExpr:
			if len(x.Args) == 0 {
				break
			}
			if ident(x.Fun) == "string" {
				return expr(x.Args[0])
			}
			sel, ok := x.Fun.(*ast.SelectorExpr)
			if !ok || m.src.imports[ident(sel.X)] != "strconv" {
				break
			}
			a := expr(x.Args[0])
			if a.width == 0 {
				break
			}
			switch sel.Sel.Name {
			case "Atoi":
				a.bits = 64
			case "ParseInt":
				if len(x.Args) != 3 || m.src.text(x.Args[1]) != "10" {
					break
				}
				a.bits, _ = shardInt(x.Args[2])
			}
			if a.bits > 0 && a.bits <= 64 {
				return a
			}
		case *ast.BinaryExpr:
			a := expr(x.X)
			n, ok := shardInt(x.Y)
			if ok && a.bits > 0 && (x.Op == token.SUB || x.Op == token.ADD) {
				if x.Op == token.SUB {
					n = -n
				}
				a.offset += n
				return a
			}
		}
		return step{}
	}
	var result step
	ambiguous := false
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			if len(x.Rhs) != 1 {
				return true
			}
			name := ident(x.Lhs[0])
			v := expr(x.Rhs[0])
			if c, ok := x.Rhs[0].(*ast.CallExpr); ok && len(c.Args) > 0 && ident(c.Args[0]) == input {
				f := m.src.text(c.Fun)
				if f == "[]rune" || f == "[]byte" || shortName(c.Fun) == "FormatInt" && len(c.Args) == 2 && m.src.text(c.Args[1]) == "10" {
					vars[name] = step{}
					return true
				}
			}
			if v.width > 0 {
				vars[name] = v
			} else {
				delete(vars, name)
			}
		case *ast.ReturnStmt:
			if len(x.Results) > 0 {
				v := expr(x.Results[0])
				if v.bits > 0 {
					if result.bits > 0 && result != v {
						ambiguous = true
					}
					result = v
				}
			}
		}
		return true
	})
	if ambiguous || result.bits == 0 {
		return false
	}
	s.width, s.bits, s.offset = result.width, result.bits, result.offset
	s.numeric = strings.HasPrefix(ident(m.decl.Type.Params.List[0].Type), "int")
	s.evidence = append(s.evidence, m.src.path+" · "+m.decl.Name.Name)
	return true
}

func (b *flowBuilder) shardHelper(id int, e ast.Expr) *method {
	if x, ok := e.(*ast.Ident); ok {
		c, slot := infraResult(b.methods[id], x)
		if c == nil || slot != 0 {
			return nil
		}
		e = c
	}
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return nil
	}
	if edges := b.calls[id][c.Lparen]; len(edges) == 1 {
		return b.methods[edges[0].To]
	}
	return nil
}

func (b *flowBuilder) shardSource(id int, arg ast.Expr) *shardRule {
	m := b.methods[id]
	var group, selector *method
	var target *ast.SelectorExpr
	var key string
	if field, ok := arg.(*ast.SelectorExpr); ok {
		ix, ok := field.X.(*ast.IndexExpr)
		if !ok {
			return nil
		}
		if ident(ix.Index) == "" {
			return nil
		}
		inRange := false
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			loop, ok := n.(*ast.RangeStmt)
			if ok && loop.Body.Pos() < arg.Pos() && loop.Body.End() > arg.End() && ident(loop.Key) == ident(ix.Index) && ident(loop.X) == ident(ix.X) {
				inRange = true
			}
			return true
		})
		if !inRange {
			return nil
		}
		group = b.shardHelper(id, ix.X)
		if group == nil {
			return nil
		}
		ast.Inspect(group.decl.Body, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok || ident(kv.Key) != field.Sel.Name {
				return true
			}
			target, _ = kv.Value.(*ast.SelectorExpr)
			return false
		})
	} else if getter := b.shardHelper(id, arg); getter != nil {
		selector = getter
		body := getter.decl.Body.List
		if len(body) == 0 {
			return nil
		}
		ret, ok := body[len(body)-1].(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 {
			return nil
		}
		target, _ = ret.Results[0].(*ast.SelectorExpr)
		if target == nil || getter.decl.Type.Params.NumFields() != 1 || len(getter.decl.Type.Params.List[0].Names) != 1 {
			return nil
		}
		sel, valid := target.X.(*ast.IndexExpr)
		if !valid || ident(sel.Index) != getter.decl.Type.Params.List[0].Names[0].Name {
			return nil
		}
		x, ok := arg.(*ast.Ident)
		if !ok {
			return nil
		}
		c, _ := infraResult(m, x)
		if c == nil || len(c.Args) != 1 {
			return nil
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			loop, ok := n.(*ast.RangeStmt)
			if !ok || loop.Body.Pos() > arg.Pos() || loop.End() < arg.Pos() || ident(loop.Key) != ident(c.Args[0]) {
				return true
			}
			group = b.shardHelper(id, loop.X)
			return true
		})
	}
	if target == nil || group == nil {
		return nil
	}
	ix, ok := target.X.(*ast.IndexExpr)
	if !ok {
		return nil
	}
	key = ident(ix.Index)
	if _, ok := arg.(*ast.Ident); ok {
		key = ""
		body := group.decl.Body.List
		if len(body) == 0 {
			return nil
		}
		ret, ok := body[len(body)-1].(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 || ident(ret.Results[0]) == "" {
			return nil
		}
		ast.Inspect(group.decl.Body, func(n ast.Node) bool {
			a, ok := n.(*ast.AssignStmt)
			if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
				return true
			}
			if dst, ok := a.Lhs[0].(*ast.IndexExpr); ok && ident(dst.X) == ident(ret.Results[0]) {
				if c, ok := a.Rhs[0].(*ast.CallExpr); ok && ident(c.Fun) == "append" {
					key = ident(dst.Index)
				}
			}
			return true
		})
	}
	if key == "" {
		return nil
	}
	s := &shardRule{selector: selector}
	if _, direct := arg.(*ast.SelectorExpr); direct {
		s.selector = group
		s.skipMissing = skipMissingIndex(group, ix)
	}
	ast.Inspect(group.decl.Body, func(n ast.Node) bool {
		if guard, ok := n.(*ast.IfStmt); ok && len(guard.Body.List) > 0 {
			cmp, ok := guard.Cond.(*ast.BinaryExpr)
			end, exits := guard.Body.List[len(guard.Body.List)-1].(*ast.BranchStmt)
			if ok && exits && end.Tok == token.CONTINUE && cmp.Op == token.LEQ && ident(cmp.X) == key && group.src.text(cmp.Y) == "0" {
				s.positive = true
			}
		}
		a, ok := n.(*ast.AssignStmt)
		if !ok || len(a.Rhs) != 1 || ident(a.Lhs[0]) != key {
			return true
		}
		c, ok := a.Rhs[0].(*ast.CallExpr)
		if !ok || len(c.Args) != 1 {
			return true
		}
		alias := ""
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
			alias = ident(sel.X)
		}
		s.parser(shardFunction(b.resolver.shardPackage(group.src, alias), shortName(c.Fun)))
		return true
	})
	if s.width == 0 {
		return nil
	}
	cfg := &redisConfigs{resolver: b.resolver, repos: b.graph.Repositories, namespaces: map[configScope]map[string]string{}}
	s.mapping(cfg, m.src, shortName(ix.X), target.Sel.Name)
	if s.tableField == "" || s.idField == "" || s.namespace == "" || s.prefix == "" {
		return nil
	}
	return s
}

type shardLookup struct {
	configOnly bool
	configEnv  string
	auto       *apolloDiscovery
	docs       []configDoc
	profile    liveProfile
	values     []string
	cache      map[shardScope]shardResult
}
type shardRow struct{ Key, Value string }

var shardNumber = regexp.MustCompile("^[0-9]{1,19}$")
var shardName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]{0,63}$")

func (o *TraceOptions) initShards() error {
	if o.ShardValues == "" && o.ShardProfile == "" && o.ShardConfig == "" {
		return nil
	}
	l := &shardLookup{cache: map[shardScope]shardResult{}}
	if o.ShardValues != "" || o.ShardProfile == "" {
		for _, code := range strings.Split(o.ShardValues, ",") {
			code = strings.TrimSpace(code)
			if !shardNumber.MatchString(code) || len(l.values) >= 100 {
				return fmt.Errorf("分表输入需要 1–100 个用逗号分隔的数字串，每个最多 19 位")
			}
			if !slices.Contains(l.values, code) {
				l.values = append(l.values, code)
			}
		}
	}
	if env, ok := strings.CutPrefix(o.ShardProfile, "config:"); ok {
		if env != "" && !profileName.MatchString(env) {
			return fmt.Errorf("配置环境名无效")
		}
		if o.ShardConfig != "" || o.FetchDeps || o.LiveProfile != "" {
			return fmt.Errorf("仅看本地配置不能与映射导入、下载或实时查询混用")
		}
		l.configOnly, l.configEnv = true, env
		o.shards = l
		o.Logic = true
		return nil
	}
	if o.ShardConfig != "" {
		docs, err := readConfigFile(o.ShardConfig, "本地分表映射")
		if err != nil {
			return err
		}
		l.docs = docs
	}
	if o.ShardProfile == "auto" || strings.HasPrefix(o.ShardProfile, "auto:") {
		env := ""
		if o.ShardProfile != "auto" {
			env = strings.TrimPrefix(o.ShardProfile, "auto:")
			if !profileName.MatchString(env) {
				return fmt.Errorf("自动发现环境名无效")
			}
		}
		if o.ShardConfig != "" {
			return fmt.Errorf("自动发现不能与本地映射文件混用")
		}
		l.auto = &apolloDiscovery{env: env, cache: map[apolloTarget]shardResult{}}
	} else if o.ShardProfile != "" {
		name, direct := strings.CutPrefix(o.ShardProfile, "direct:")
		p, err := readProfile(name)
		if err != nil {
			return err
		}
		if p.ConfigService != nil {
			if err := p.ConfigService.validate(p.ShardCluster); err != nil {
				return err
			}
		} else if direct {
			return fmt.Errorf("此配置缺少 configService，未执行其他查询")
		} else if err := p.validateLive(); err != nil {
			return err
		} else if p.Discovery == nil || p.Shards == nil {
			return fmt.Errorf("配置缺少 discovery 或 shards 查询")
		}
		l.profile = p
	}
	o.shards = l
	o.Logic = true
	return nil
}
func (s *shardRule) table(rows []shardRow, id string) string {
	name := ""
	for _, row := range rows {
		if !strings.HasPrefix(row.Key, s.prefix) {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(row.Value), &obj) != nil || strings.Trim(string(obj[s.idField]), "\"") != id {
			continue
		}
		var v string
		if json.Unmarshal(obj[s.tableField], &v) != nil || !shardName.MatchString(v) {
			return "表名无效"
		}
		if name != "" && name != v {
			return "配置冲突"
		}
		name = v
	}
	return name
}

func (b *flowBuilder) describeShard(q *DatabaseQuery, id int, s *shardRule) {
	if s == nil || len(q.Filters) != 1 {
		return
	}
	field, _, ok := strings.Cut(q.Filters[0], " · 属于")
	if !ok {
		return
	}
	q.Shard = true
	if b.resolver.config.shards == nil || !b.resolver.config.shards.configOnly {
		q.Rules = append(q.Rules, s.loading...)
	}
	q.ShardSource = s.namespace + " / " + s.prefix + "*"
	q.Rules = append(q.Rules, fmt.Sprintf("分表规则 · %s 前 %d 位转十进制整数，偏移 %+d 得到 %s", field, s.width, s.offset, s.idField),
		fmt.Sprintf("选表 · %s / %s* 中按 %s 匹配，读取 %s", s.namespace, s.prefix, s.idField, s.tableField),
		"源码依据 · "+strings.Join(s.evidence, " → "))
	q.Tables = []string{"动态表（" + s.namespace + " · " + s.tableField + "）"}
	if s.positive {
		q.Rules = append(q.Rules, s.idField+" 必须大于 0，否则跳过该项")
	}
	l := b.resolver.config.shards
	if l == nil || b.resolver.http == nil {
		return
	}
	groups := map[string][]string{}
	var ids []string
	for _, v := range l.values {
		if s.numeric {
			x, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				q.Rules = append(q.Rules, v+" 超出输入范围")
				continue
			}
			v = strconv.FormatInt(x, 10)
		}
		if len(v) < s.width {
			q.Rules = append(q.Rules, v+" 位数不足，无法按前缀路由")
			continue
		}
		n, err := strconv.ParseInt(v[:s.width], 10, s.bits)
		if err != nil {
			q.Rules = append(q.Rules, v+" 超出解析范围")
			continue
		}
		if s.positive && n+int64(s.offset) <= 0 {
			q.Rules = append(q.Rules, v+" 分组值不大于 0，跳过")
			continue
		}
		key := strconv.FormatInt(n+int64(s.offset), 10)
		if groups[key] == nil {
			ids = append(ids, key)
		}
		groups[key] = append(groups[key], v)
	}
	if len(ids) == 0 && len(l.values) > 0 {
		q.Tables = []string{"无可路由的输入"}
		return
	}
	found := l.resolve(s, b.resolver.http.config, b.methods[id].src)
	q.ShardDiagnostics = found.notes
	q.Rules = append(q.Rules, found.notes...)
	if len(ids) == 0 {
		return
	}
	q.Rules = append(q.Rules, "输入按进入数据库分支计算，未验证缓存命中或实际执行")
	var tables []string
	for _, key := range ids {
		name := s.table(found.rows, key)
		if name == "" && found.published && s.skipMissing && s.completeIDs(found.rows) {
			q.Rules = append(q.Rules, fmt.Sprintf("%s=%s → 当前发布无映射，按源码跳过该组，不查分表（%s）", s.idField, key, strings.Join(groups[key], ", ")))
			continue
		}
		local := s.table(found.local, key)
		if l.profile.ConfigService != nil {
			if name == "" {
				name = "物理表未确认"
			} else if local != "" && local != name {
				q.Rules = append(q.Rules, s.idField+"="+key+" 本地映射与当前下发不一致")
			}
			if l.profile.ConfigService.Simulation && shardName.MatchString(name) {
				name = "模拟 · " + name
			}
		} else if name == "" && local != "" {
			name = "本地候选 · " + local
			q.Rules = append(q.Rules, s.idField+"="+key+" 使用本地候选，未核实线上映射")
		} else if local != "" && name != local {
			name = "本地与远端配置冲突"
		}
		if name == "" {
			name = "物理表未确认"
		}
		if !slices.Contains(tables, name) {
			tables = append(tables, name)
		}
		q.Rules = append(q.Rules, fmt.Sprintf("%s=%s → %s · %s IN (%s)", s.idField, key, name, field, strings.Join(groups[key], ", ")))
	}
	if len(tables) == 0 {
		tables = []string{"当前发布无可查询的分组"}
	}
	q.Tables = tables
}
func cacheMissGuard(m *method, read, query token.Pos) bool {
	var misses string
	found := false
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || found || n.Pos() > read || n.End() < query {
			return false
		}
		block, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		misses = ""
		for _, st := range block.List {
			if st.End() >= query {
				break
			}
			if a, ok := st.(*ast.AssignStmt); ok {
				if len(a.Rhs) == 1 && len(a.Lhs) == 2 {
					if c, ok := a.Rhs[0].(*ast.CallExpr); ok && c.Lparen == read {
						misses = ident(a.Lhs[1])
						continue
					}
				}
				for _, x := range a.Lhs {
					if ident(x) == misses {
						misses = ""
					}
				}
			}
			guard, ok := st.(*ast.IfStmt)
			if !ok || misses == "" || misses == "_" || guard.Init != nil || guard.Else != nil || len(guard.Body.List) == 0 {
				continue
			}
			cmp, ok := guard.Cond.(*ast.BinaryExpr)
			if !ok || (cmp.Op != token.LEQ && cmp.Op != token.EQL) || m.src.text(cmp.Y) != "0" {
				continue
			}
			size, ok := cmp.X.(*ast.CallExpr)
			if !ok || ident(size.Fun) != "len" || len(size.Args) != 1 || ident(size.Args[0]) != misses {
				continue
			}
			switch end := guard.Body.List[len(guard.Body.List)-1].(type) {
			case *ast.BranchStmt:
				found = end.Tok == token.CONTINUE
			case *ast.ReturnStmt:
				found = true
			}
			if found {
				break
			}
		}
		return !found
	})
	if !found {
		return false
	}
	// A guard on an unrelated collection must not shrink this query.
	found = false
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() > query || n.End() < query {
			return false
		}
		c, ok := n.(*ast.CallExpr)
		if !ok || c.Lparen != query {
			return true
		}
		for _, arg := range c.Args {
			if ident(arg) == misses {
				found = true
				break
			}
			_, expr := (redisScope{m: m}).resolve(arg)
			if expr == nil || expr.Pos() <= read {
				continue
			}
			ast.Inspect(expr, func(x ast.Node) bool {
				if id, ok := x.(*ast.Ident); ok && id.Name == misses {
					found = true
				}
				return !found
			})
		}
		return false
	})
	return found
}

// Read the size and projection of the returned query object, not unrelated
// conditions elsewhere in the caller.
func (q *DatabaseQuery) helperSelection(fn, caller *method, call *ast.CallExpr) {
	body := fn.decl.Body.List
	if len(body) == 0 {
		return
	}
	ret, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return
	}
	sc := redisScope{m: fn}
	e := ret.Results[0]
	if _, ok := e.(*ast.Ident); ok {
		_, e = sc.resolve(e)
	}
	obj, ok := bare(e).(*ast.CompositeLit)
	if !ok || shortName(obj.Type) != "SelectFromWhere" {
		return
	}
	for _, item := range obj.Elts {
		kv, ok := item.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		switch ident(kv.Key) {
		case "Size":
			size := kv.Value
			if cast, ok := size.(*ast.CallExpr); ok && len(cast.Args) == 1 && strings.HasPrefix(ident(cast.Fun), "int") {
				size = cast.Args[0]
			}
			if _, ok := size.(*ast.Ident); ok {
				_, size = sc.resolve(size)
			}
			if c, ok := size.(*ast.CallExpr); ok && ident(c.Fun) == "len" && len(c.Args) == 1 {
				_, v := (redisScope{m: caller}).child(fn, call.Args).resolve(c.Args[0])
				if v != nil && v.Pos() >= call.Pos() && v.End() <= call.End() {
					q.Pagination = "行数上限为 " + caller.src.text(v) + " 的元素个数"
				}
			}
		case "SelectRows":
			cols := lit(kv.Value)
			if name := ident(kv.Value); name != "" {
				for _, d := range fn.src.tree.Decls {
					init, ok := d.(*ast.FuncDecl)
					if !ok || init.Name.Name != "init" || init.Body == nil {
						continue
					}
					for _, st := range init.Body.List {
						a, ok := st.(*ast.AssignStmt)
						if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 || ident(a.Lhs[0]) != name {
							continue
						}
						value := lit(a.Rhs[0])
						if value == "" {
							return
						}
						if a.Tok == token.ASSIGN {
							cols = value
						} else if a.Tok == token.ADD_ASSIGN && cols != "" {
							cols += value
						}
					}
				}
			}
			if cols != "" {
				q.Columns = strings.Split(cols, ",")
				for j := range q.Columns {
					q.Columns[j] = strings.TrimSpace(q.Columns[j])
				}
			}
		}
	}
}

// Only treat missing mappings as skipped when the same map lookup is
// guarded by a continue before the group is built in the same loop.
func skipMissingIndex(group *method, target *ast.IndexExpr) bool {
	skip := false
	ast.Inspect(group.decl.Body, func(n ast.Node) bool {
		loop, ok := n.(*ast.RangeStmt)
		if !ok || target.Pos() < loop.Body.Pos() || target.End() > loop.End() {
			return true
		}
		for _, stmt := range loop.Body.List {
			cond, ok := stmt.(*ast.IfStmt)
			if !ok || cond.End() >= target.Pos() || len(cond.Body.List) == 0 {
				continue
			}
			init, ok := cond.Init.(*ast.AssignStmt)
			if !ok || len(init.Lhs) != 2 || len(init.Rhs) != 1 || group.src.text(init.Rhs[0]) != group.src.text(target) {
				continue
			}
			test, ok := cond.Cond.(*ast.UnaryExpr)
			end, exit := cond.Body.List[len(cond.Body.List)-1].(*ast.BranchStmt)
			if ok && test.Op == token.NOT && ident(test.X) != "" && ident(test.X) == ident(init.Lhs[1]) && exit && end.Tok == token.CONTINUE && end.Label == nil {
				skip = true
			}
		}
		return true
	})
	return skip
}
func (s *shardRule) completeIDs(rows []shardRow) bool {
	for _, row := range rows {
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(row.Value), &fields) != nil {
			return false
		}
		if _, err := strconv.ParseInt(strings.Trim(string(fields[s.idField]), "\""), 10, 64); err != nil {
			return false
		}
	}
	return true
}
