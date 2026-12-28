package analysis

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

// Rules are discovered only for a reachable dynamic model call. Never run
// workspace code, or import a different version of a helper on a cache miss.
type skuRule struct {
	cacheMethod, writeMethod                       string
	module, namespace, prefix, idField, tableField string
	keyItem, fallback, sep1, sep2                  string
	width, bits, offset, ttl, limit                int
	examples                                       map[string]string
	evidence                                       []string
}

func (r *resolver) skuPackage(src *source, alias string) *unit {
	if alias == "" {
		return src.unit
	}
	if units := r.imports(src, alias); len(units) == 1 {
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
func skuFunction(u *unit, name string) *method {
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
func skuInt(e ast.Expr) (int, bool) {
	n, ok := e.(*ast.BasicLit)
	if !ok || n.Kind != token.INT {
		return 0, false
	}
	v, err := strconv.Atoi(n.Value)
	return v, err == nil
}

// Match a decimal prefix parse and the arithmetic on its result, including
// the common []rune(input) conversion before slicing.
func (rule *skuRule) parser(m *method) bool {
	if m == nil || m.decl.Type.Params.NumFields() != 1 || len(m.decl.Type.Params.List[0].Names) != 1 {
		return false
	}
	input := m.decl.Type.Params.List[0].Names[0].Name
	var parsed string
	for _, st := range m.decl.Body.List {
		switch a := st.(type) {
		case *ast.AssignStmt:
			if len(a.Rhs) != 1 {
				continue
			}
			c, ok := a.Rhs[0].(*ast.CallExpr)
			if !ok {
				continue
			}
			if len(c.Args) == 1 && ident(c.Args[0]) == input && (m.src.text(c.Fun) == "[]rune" || m.src.text(c.Fun) == "[]byte") {
				input = ident(a.Lhs[0])
				continue
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || m.src.imports[ident(sel.X)] != "strconv" || len(c.Args) == 0 {
				continue
			}
			bits := 64
			switch sel.Sel.Name {
			case "Atoi":
			case "ParseInt":
				if len(c.Args) != 3 {
					return false
				}
				base, _ := skuInt(c.Args[1])
				bits, ok = skuInt(c.Args[2])
				if !ok || bits > 64 || base != 10 {
					return false
				}
			default:
				continue
			}
			arg := c.Args[0]
			if conv, ok := arg.(*ast.CallExpr); ok && ident(conv.Fun) == "string" && len(conv.Args) == 1 {
				arg = conv.Args[0]
			}
			part, ok := arg.(*ast.SliceExpr)
			if !ok || ident(part.X) != input || part.Low != nil && m.src.text(part.Low) != "0" {
				continue
			}
			width, ok := skuInt(part.High)
			if !ok || width < 1 || width > 18 {
				return false
			}
			rule.width, rule.bits = width, bits
			parsed = ident(a.Lhs[0])
		case *ast.ReturnStmt:
			if parsed == "" || len(a.Results) == 0 {
				continue
			}
			e := a.Results[0]
			if x, ok := e.(*ast.BinaryExpr); ok && (x.Op == token.SUB || x.Op == token.ADD) {
				value, ok := skuInt(x.Y)
				if !ok {
					return false
				}
				if x.Op == token.SUB {
					value = -value
				}
				rule.offset = value
				e = x.X
			}
			if ident(e) != parsed {
				return false
			}
			rule.evidence = append(rule.evidence, m.src.path+" · "+m.decl.Name.Name)
			return true
		}
	}
	return false
}

func skuParts(e ast.Expr) []ast.Expr {
	if x, ok := e.(*ast.BinaryExpr); ok && x.Op == token.ADD {
		return append(skuParts(x.X), skuParts(x.Y)...)
	}
	return []ast.Expr{e}
}
func (s *skuRule) redis(b *flowBuilder, id int) {
	m := b.methods[id]
	if !bytes.Contains(m.src.data, []byte("MGet")) {
		return
	}
	var keys string
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && shortName(c.Fun) == "MGet" && len(c.Args) > 0 && c.Ellipsis.IsValid() {
			keys = ident(c.Args[len(c.Args)-1])
		}
		return true
	})
	if keys == "" {
		return
	}
	for _, st := range m.decl.Body.List {
		loop, ok := st.(*ast.RangeStmt)
		if !ok || loop.Value == nil {
			continue
		}
		for _, stmt := range loop.Body.List {
			a, ok := stmt.(*ast.AssignStmt)
			if !ok || len(a.Rhs) != 1 || ident(a.Lhs[0]) != keys {
				continue
			}
			appendCall, ok := a.Rhs[0].(*ast.CallExpr)
			if !ok || ident(appendCall.Fun) != "append" || len(appendCall.Args) != 2 || ident(appendCall.Args[0]) != keys {
				continue
			}
			scope := redisScope{m: m}
			_, expr := scope.resolve(appendCall.Args[1])
			parts := skuParts(expr)
			if len(parts) != 5 || ident(parts[4]) != ident(loop.Value) || lit(parts[1]) == "" || lit(parts[3]) == "" {
				continue
			}
			format, ok := parts[2].(*ast.CallExpr)
			if !ok || shortName(format.Fun) != "FormatInt" || len(format.Args) != 2 || m.src.text(format.Args[1]) != "10" {
				continue
			}
			if len(m.decl.Type.Params.List) == 0 || len(m.decl.Type.Params.List[0].Names) == 0 || ident(format.Args[0]) != m.decl.Type.Params.List[0].Names[0].Name {
				continue
			}
			_, origin := scope.resolve(parts[0])
			get, ok := origin.(*ast.CallExpr)
			if !ok {
				continue
			}
			edges := b.calls[id][get.Lparen]
			if len(edges) != 1 {
				continue
			}
			helper := b.methods[edges[0].To]
			body := helper.decl.Body.List
			if len(body) != 3 {
				continue
			}
			read, ok := body[0].(*ast.AssignStmt)
			if !ok || len(read.Lhs) != 2 || len(read.Rhs) != 1 {
				continue
			}
			index, ok := read.Rhs[0].(*ast.IndexExpr)
			if !ok || !baseKeyName.MatchString(lit(index.Index)) {
				continue
			}
			guard, ok := body[1].(*ast.IfStmt)
			if !ok || guard.Else != nil || len(guard.Body.List) != 1 {
				continue
			}
			cond, ok := guard.Cond.(*ast.UnaryExpr)
			if !ok || cond.Op != token.NOT || ident(cond.X) != ident(read.Lhs[1]) {
				continue
			}
			fallback, ok := guard.Body.List[0].(*ast.AssignStmt)
			if !ok || ident(fallback.Lhs[0]) != ident(read.Lhs[0]) {
				continue
			}
			ret, ok := body[2].(*ast.ReturnStmt)
			if !ok || len(ret.Results) != 1 || ident(ret.Results[0]) != ident(read.Lhs[0]) {
				continue
			}

			s.keyItem, s.fallback, s.sep1, s.sep2 = lit(index.Index), lit(fallback.Rhs[0]), lit(parts[1]), lit(parts[3])
			s.evidence = append(s.evidence, m.decl.Name.Name+" → "+helper.decl.Name.Name)
		}
	}
}

// Read JSON tags from the actual decoder's result type and bind the
// routing id via the map index, rather than assuming provider field names.
func (s *skuRule) schema(fn *method, field string) {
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
	// Documentation examples are hints only, never configuration.
	for _, file := range u.files {
		if file.tree == nil {
			continue
		}
		for _, group := range file.tree.Comments {
			var doc map[string]json.RawMessage
			if json.Unmarshal([]byte(group.Text()), &doc) != nil {
				continue
			}
			for _, item := range doc {
				s.example(item, "")
			}
		}
	}
}
func (s *skuRule) example(raw json.RawMessage, table string) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return
	}
	if x := obj[s.tableField]; x != nil {
		_ = json.Unmarshal(x, &table)
	}
	if x := obj[s.idField]; x != nil && tableNameOK(table) {
		id := strings.Trim(string(x), "\"")
		if old, ok := s.examples[id]; ok && old != table {
			s.examples[id] = ""
		} else {
			s.examples[id] = table
		}
	}
	for _, v := range obj {
		if len(v) > 0 && v[0] == '{' {
			s.example(v, table)
		}
	}
}

func (b *flowBuilder) skuRules() {
	cfg := &redisConfigs{resolver: b.resolver, repos: b.graph.Repositories, namespaces: map[configScope]map[string]string{}}
	for site, q := range b.queries {
		if len(q.Tables) != 1 || q.shardField == "" || len(q.Filters) != 1 || !strings.HasPrefix(strings.ToLower(q.Filters[0]), "sku · 属于") {
			continue
		}
		m := b.methods[site.id]
		s := &skuRule{module: cfg.scope(m.src).module.Name, examples: map[string]string{}}
		for _, edge := range b.graph.Edges {
			if edge.From != site.id || b.methods[edge.To].src.unit != m.src.unit {
				continue
			}
			child := b.methods[edge.To]
			if strings.Contains(child.src.text(child.decl.Body), "MGet") && cacheMissGuard(m, edge.pos, site.pos) {
				s.redis(b, edge.To)
				if s.keyItem != "" {
					s.cacheMethod = child.decl.Name.Name
				}
			}
			if !strings.Contains(strings.ToLower(child.src.text(child.decl.Body)), "sku") {
				continue
			}
			ast.Inspect(child.decl.Body, func(n ast.Node) bool {
				a, ok := n.(*ast.AssignStmt)
				if !ok || len(a.Lhs) != 2 || len(a.Rhs) != 1 {
					return true
				}
				c, ok := a.Rhs[0].(*ast.CallExpr)
				if !ok || len(c.Args) != 1 {
					return true
				}
				fn, ok := c.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				ix, ok := c.Args[0].(*ast.IndexExpr)
				if !ok || !strings.EqualFold(shortName(ix.X), "sku") {
					return true
				}
				var candidate skuRule
				if !candidate.parser(skuFunction(b.resolver.skuPackage(child.src, ident(fn.X)), fn.Sel.Name)) {
					return true
				}
				ast.Inspect(child.decl.Body, func(node ast.Node) bool {
					kv, ok := node.(*ast.KeyValueExpr)
					if !ok || ident(kv.Key) != q.shardField {
						return true
					}
					field, ok := kv.Value.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					byID, ok := field.X.(*ast.IndexExpr)
					if !ok || ident(byID.Index) != ident(a.Lhs[0]) {
						return true
					}
					s.width, s.bits, s.offset = candidate.width, candidate.bits, candidate.offset
					s.evidence = append(s.evidence, candidate.evidence...)
					s.mapping(cfg, m.src, shortName(byID.X), field.Sel.Name)
					return true
				})
				return true
			})
		}
		if s.width == 0 {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			guard, ok := n.(*ast.IfStmt)
			if !ok {
				return true
			}
			c, ok := guard.Cond.(*ast.BinaryExpr)
			if !ok || c.Op != token.LAND {
				return true
			}
			cmp, ok := c.Y.(*ast.BinaryExpr)
			if !ok || cmp.Op != token.LEQ {
				return true
			}
			size, ok := cmp.X.(*ast.CallExpr)
			if !ok || ident(size.Fun) != "len" || len(size.Args) != 1 {
				return true
			}
			ast.Inspect(guard.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if ok && strings.HasPrefix(strings.ToUpper(shortName(call.Fun)), "MSET") && len(call.Args) == 3 && ident(call.Args[1]) == ident(size.Args[0]) {
					s.limit, _ = skuInt(cmp.Y)
					s.ttl, _ = skuInt(call.Args[2])
					s.writeMethod = shortName(call.Fun)
				}
				return true
			})
			return true
		})
		s.evidence = append(s.evidence, m.src.path+" · "+m.decl.Name.Name)
		q.sku = s
	}
}

func (s *skuRule) mapping(cfg *redisConfigs, f *source, group, table string) {
	r := cfg.resolver
	for _, u := range r.dirs {
		if u.repo != f.repo || u.moduleRoot != f.moduleRoot {
			continue
		}
		for _, src := range u.files {
			if !bytes.Contains(src.data, []byte(group)) || !bytes.Contains(src.data, []byte(table)) || !r.parseSource(src) {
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
							s.namespace = cfg.namespace(src, shortName(decode.Args[0]))
							s.schema(skuFunction(r.skuPackage(src, ident(sel.X)), sel.Sel.Name), field.Sel.Name)
							s.evidence = append(s.evidence, src.path+" · "+fn.Name.Name)
							return
						}
					}
				}
			}
		}
	}
}

// Only split paths when the cache helper's second result controls an
// early exit before this specific database call in the same block.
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
