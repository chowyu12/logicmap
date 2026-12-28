package analysis

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// DatabaseQuery records static evidence for one call site. API fields are
// kept separate from SELECT columns: transformations may change either set.
type DatabaseQuery struct {
	filterGuard map[string]string
	tableArg    string // identifier bound to the table parameter at the parent call
	tablePos    int
	Branches    []SQLBranch `json:",omitempty"`
	defaultAnd  bool
	SQL         string `json:",omitempty"`
	sqlFrom     string
	sqlJoins    []string
	SQLKind     string `json:",omitempty"`

	FlowLines                 []string `json:",omitempty"`
	ShardDiagnostics          []string `json:",omitempty"`
	ShardSource               string   `json:",omitempty"`
	Shard                     bool     `json:",omitempty"`
	shard                     *shardRule
	Alternatives              bool     `json:",omitempty"`
	Instance                  string   `json:",omitempty"`
	Engine                    string   `json:",omitempty"`
	Operation                 string   `json:",omitempty"`
	Writes                    []string `json:",omitempty"`
	references                []columnRef
	Path                      []string
	Tables                    []string
	Count                     bool
	Order, Pagination         string
	Filters, Columns, Returns []string
	Rules                     []string
	Evidence                  []Location
}
type columnRef struct{ name, role string }
type QuerySection struct {
	Title string
	Lines []string
}

func (q *DatabaseQuery) Sections() []QuerySection {
	var out []QuerySection
	add := func(title string, lines []string) {
		if len(lines) > 0 {
			out = append(out, QuerySection{title, lines})
		}
	}
	add("调用路径", q.Path)
	if q.Instance != "" {
		add("数据库实例", []string{q.Instance})
	}
	if q.Operation != "" {
		add(q.Operation+"表", q.Tables)
		add("写入列", q.Writes)
	} else {
		if q.Shard {
			add("按分组选表（静态推断）", q.Tables)
		} else if q.Alternatives {
			add("候选主表（按条件选择）", q.Tables)
		} else {
			add("查询表", q.Tables)
		}
	}
	if q.Count {
		add("查询方式", []string{"统计符合条件的记录数，并查询明细"})
	}
	for _, item := range []struct{ title, value string }{{"排序", q.Order}, {"分页", q.Pagination}} {
		if item.value != "" {
			add(item.title, []string{item.value})
		}
	}
	add("条件规则", q.Rules)
	add("筛选条件", q.Filters)
	add("数据库读取列", q.Columns)
	add("接口返回字段", q.Returns)
	var refs []string
	for _, e := range q.Evidence {
		refs = append(refs, fmt.Sprintf("%s · %s:%d", e.Name, e.Path, e.Line))
	}
	add("源码依据", refs)
	return out
}
func (q *DatabaseQuery) summary() string {
	action := "查询"
	if q.Operation != "" {
		action = q.Operation
	}
	if q.Count {
		action = "统计并查询"
	}
	if q.Engine != "" {
		action += " " + q.Engine
	}
	if q.Instance != "" {
		action += " " + q.Instance + " ·"
	}
	sep := "、"
	if q.Alternatives {
		sep = " 或 "
		action += " 按条件选表"
	}
	s := action + " " + strings.Join(q.Tables, sep)
	if q.Order != "" {
		s += "，" + q.Order
	}
	if q.Pagination == "仅取一条" || strings.EqualFold(q.Pagination, "分页子句 limit 1") {
		if len(q.Filters) == 1 && strings.HasPrefix(q.Filters[0], "满足 ") {
			s += "，" + strings.TrimSuffix(strings.ReplaceAll(q.Filters[0], "`", ""), " = ?") + " 条件"
		}
		s += "，仅取一条"
	} else if strings.HasPrefix(q.Pagination, "行数上限为") {
		s += "，" + q.Pagination
	} else if q.Pagination != "" {
		s += "，支持分页"
	}
	return s
}
func (q *DatabaseQuery) evidence(m *method, n ast.Node, label string) {
	loc := m.src.loc(n, label)
	if !slices.Contains(q.Evidence, loc) {
		q.Evidence = append(q.Evidence, loc)
	}
}

var (
	sqlSelect  = regexp.MustCompile("(?is)^\\s*select\\s+(.+?)\\s+from\\s+([a-z0-9_.$`\"]+)")
	sqlJoin    = regexp.MustCompile("(?i)\\bjoin\\s+([a-z0-9_.$`\"]+)")
	sqlWhere   = regexp.MustCompile(`(?is)\bwhere\s+(.+?)(?:\border\s+by\b|\bgroup\s+by\b|\blimit\b|;|$)`)
	sqlOrder   = regexp.MustCompile(`(?is)\border\s+by\s+(.+?)(?:\blimit\b|\boffset\b|;|$)`)
	sqlLimit   = regexp.MustCompile(`(?is)\b(limit\s+[^;]+)`)
	orderField = regexp.MustCompile("(?i)^[a-z0-9_.`]+\\s+(asc|desc)$")
)

func orderText(order string) string {
	order = strings.TrimSpace(strings.ReplaceAll(order, "`", ""))
	if strings.Contains(order, ",") {
		var parts []string
		for _, part := range strings.Split(order, ",") {
			parts = append(parts, strings.TrimPrefix(orderText(part), "按 "))
		}
		return "按 " + strings.Join(parts, "、")
	}
	if !orderField.MatchString(order) {
		return "按 " + order + " 排序"
	}
	field, dir := strings.Fields(order)[0], strings.Fields(order)[1]
	if strings.EqualFold(dir, "desc") {
		return "按 " + field + " 降序"
	}
	return "按 " + field + " 升序"
}
func fieldText(v APIField) string {
	note, _, _ := strings.Cut(v.Comment, "。")
	if note != "" {
		return note + "（" + v.Name + "）"
	}
	return v.Name
}
func (q *DatabaseQuery) response(api *API) {
	if api == nil {
		return
	}
	for _, v := range api.ResponseFields {
		q.Returns = append(q.Returns, fieldText(v))
		for _, field := range api.items[v.Name] {
			field.Name = v.Name + "[]." + field.Name
			q.Returns = append(q.Returns, fieldText(field))
		}
	}
}
func literalQuery(sql string) *DatabaseQuery {
	hits := sqlSelect.FindStringSubmatch(sql)
	if hits == nil {
		return nil
	}
	q := &DatabaseQuery{Tables: []string{strings.Trim(hits[2], "`\"")}}
	for _, match := range sqlJoin.FindAllStringSubmatch(sql, -1) {
		q.Tables = append(q.Tables, strings.Trim(match[1], "`\""))
	}
	for _, col := range strings.Split(hits[1], ",") {
		q.Columns = append(q.Columns, strings.TrimSpace(col))
	}
	if m := sqlWhere.FindStringSubmatch(sql); m != nil {
		q.Filters = []string{"满足 " + strings.TrimSpace(m[1])}
	}
	if m := sqlOrder.FindStringSubmatch(sql); m != nil {
		q.Order = orderText(m[1])
	}
	if m := sqlLimit.FindStringSubmatch(sql); m != nil {
		q.Pagination = "分页子句 " + m[1]
	}
	return q
}

type dbSite struct {
	id  int
	pos token.Pos
}

func (b *flowBuilder) discoverQueries(mark func(int)) {
	b.queries = map[dbSite]*DatabaseQuery{}
	incoming := make([][]CallEdge, len(b.methods))
	for _, e := range b.graph.Edges {
		incoming[e.To] = append(incoming[e.To], e)
	}
	for i, m := range b.methods {
		if m.decl.Recv == nil || !strings.Contains(m.src.text(m.decl.Body), "=") {
			continue
		}
		// Bind receiver state only to calls of this concrete model method.
		for _, edge := range incoming[i] {
			if edge.RPC != "" || len(b.calls[edge.From][edge.pos]) > 1 {
				continue
			}
			if q := b.modelQuery(i, edge); q != nil {
				b.queries[dbSite{edge.From, edge.pos}] = q
				mark(edge.From)
			}
		}
	}
}
func (b *flowBuilder) modelQuery(id int, edge CallEdge) *DatabaseQuery {
	m := b.methods[id]
	recv := m.decl.Recv.List[0]
	if len(recv.Names) == 0 {
		return nil
	}
	assignments := map[string]ast.Expr{}
	var receiverFields []string
	var rowType string
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.AssignStmt:
			if len(v.Lhs) != 1 || len(v.Rhs) != 1 {
				return true
			}
			lhs, ok := v.Lhs[0].(*ast.SelectorExpr)
			if !ok {
				return true
			}
			assignments[lhs.Sel.Name] = v.Rhs[0]
			if s, ok := v.Rhs[0].(*ast.SelectorExpr); ok && ident(s.X) == recv.Names[0].Name {
				receiverFields = append(receiverFields, lhs.Sel.Name)
			}
		case *ast.CallExpr:
			if x, ok := v.Fun.(*ast.IndexExpr); ok {
				rowType = ident(x.Index)
			}
		}
		return true
	})
	if len(receiverFields) == 0 {
		return nil
	}
	// Follow package-local helpers to SQL construction and execution.
	q := &DatabaseQuery{}
	queue := []int{id}
	seen := map[int]bool{id: true}
	var tableKey, orderKey, limitKey, offsetExpr, pageKey, projectionKey string
	positive := map[string]bool{}
	var countSQL, rowsSQL, executes, readsCount bool
	for j := 0; j < len(queue); j++ {
		k := queue[j]
		h := b.methods[k]
		for _, e := range b.graph.Edges {
			if e.From == k && !seen[e.To] && b.methods[e.To].src.unit == m.src.unit {
				queue = append(queue, e.To)
				seen[e.To] = true
			}
		}
		ast.Inspect(h.decl.Body, func(n ast.Node) bool {
			if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 {
				if strings.Contains(strings.ToLower(shortName(a.Lhs[0])), "combin") && strings.ToLower(constantString(h.src.unit, shortName(a.Rhs[0]))) == "and" {
					q.defaultAnd = true
					q.Rules = append(q.Rules, "默认用 AND 连接筛选条件，需同时满足。")
					q.evidence(h, a, "条件组合")
				}
			}
			if guard, ok := n.(*ast.IfStmt); ok {
				if cond, ok := guard.Cond.(*ast.BinaryExpr); ok && cond.Op == token.GTR && h.src.text(cond.Y) == "0" {
					positive[shortName(cond.X)] = true
				}
			}
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch shortName(c.Fun) {
			case "Get", "GetContext", "Select", "SelectContext", "Query", "QueryContext", "QueryRow", "QueryRowContext":
				executes = true
				for _, a := range c.Args {
					if strings.Contains(strings.ToLower(shortName(a)), "count") || strings.Contains(strings.ToLower(lit(a)), "count(") {
						readsCount = true
					}
				}
				q.evidence(h, c, "执行查询")
				for _, edge := range b.calls[k][c.Lparen] {
					dst := b.methods[edge.To]
					for _, gap := range b.graph.Gaps {
						if gap.From == edge.To && strings.Contains(gap.Reason, "工作区外") && strings.HasSuffix(gap.Name, "Context") {
							loc := dst.loc
							loc.Line = gap.Line
							loc.Name = "数据库客户端 " + gap.Name
							if !slices.Contains(q.Evidence, loc) {
								q.Evidence = append(q.Evidence, loc)
							}
						}
					}
				}
			}
			if len(c.Args) < 2 || shortName(c.Fun) != "Sprintf" {
				return true
			}
			format := strings.ToLower(strings.Join(strings.Fields(lit(c.Args[0])), " "))
			arg := c.Args[len(c.Args)-1]
			switch {
			case strings.HasPrefix(format, "select ") && strings.Contains(format, " from %s"):
				if strings.Contains(format, "count(") {
					countSQL = true
				} else {
					rowsSQL = true
					if strings.HasPrefix(format, "select %s from ") {
						projectionKey = shortName(c.Args[1])
					}
				}
				tableKey = shortName(arg)
				q.evidence(h, c, "构造查询")
			case strings.HasPrefix(format, "order by %"):
				orderKey = shortName(arg)
				q.evidence(h, c, "排序")
			case strings.HasPrefix(format, "limit %"):
				limitKey = shortName(arg)
				q.evidence(h, c, "分页")
			case strings.HasPrefix(format, "offset %"):
				offsetExpr = h.src.text(arg)
				if x, ok := arg.(*ast.BinaryExpr); ok && x.Op == token.MUL && shortName(x.Y) == limitKey {
					if sub, ok := bare(x.X).(*ast.BinaryExpr); ok && sub.Op == token.SUB && h.src.text(sub.Y) == "1" {
						pageKey = shortName(sub.X)
						offsetExpr = "（页码 − 1）× 每页条数"
					}
				}
			}
			return true
		})
	}
	if !executes || !rowsSQL || !slices.Contains(receiverFields, tableKey) {
		return nil
	}
	key := shortName(assignments[tableKey])
	typ := ident(recv.Type)
	for _, src := range m.src.files {
		if src.tree == nil {
			continue
		}
		for _, decl := range src.tree.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Recv != nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				obj, ok := n.(*ast.CompositeLit)
				if !ok || ident(obj.Type) != typ {
					return true
				}
				for _, item := range obj.Elts {
					kv, ok := item.(*ast.KeyValueExpr)
					if !ok || ident(kv.Key) != key {
						continue
					}
					table := strings.Trim(lit(kv.Value), "`\"")
					if table != "" && !slices.Contains(q.Tables, table) {
						q.Tables = append(q.Tables, table)
						q.Evidence = append(q.Evidence, src.loc(kv, "模型表名"))
					}
				}
				return false
			})
		}
	}
	q.Count = countSQL && readsCount
	q.evidence(m, m.decl, "模型查询")
	caller := b.methods[edge.From]
	var call *ast.CallExpr
	ast.Inspect(caller.decl.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && c.Lparen == edge.pos {
			call = c
			return false
		}
		return true
	})
	if call == nil {
		return nil
	}
	b.bindModelTable(q, edge.From, call, m.src.unit, typ, key)
	if key == "table" && len(q.Tables) > 1 {
		if bound := b.boundTable(edge); bound != "" && slices.Contains(q.Tables, bound) {
			q.Tables = []string{bound}
			q.Rules = append(q.Rules, "按当前调用方注入的模型构造函数选表")
		}
	}
	if len(q.Tables) != 1 {
		return nil
	}
	q.evidence(caller, call, "调用模型")
	for _, arg := range call.Args {
		if _, ok := arg.(*ast.Ident); !ok {
			continue
		}
		_, init := (redisScope{m: caller}).resolve(arg)
		if helper, ok := init.(*ast.CallExpr); ok {
			edges := b.calls[edge.From][helper.Lparen]
			if len(edges) == 1 {
				q.addConditions(b, edges[0].To, m.src.unit)
				if q.shard != nil {
					fn := b.methods[edges[0].To]
					q.helperSelection(fn, caller, helper)
					j := 0
					for _, p := range fn.decl.Type.Params.List {
						for _, name := range p.Names {
							if j < len(helper.Args) {
								for k, v := range q.Filters {
									if strings.HasSuffix(v, " · 属于"+name.Name) {
										q.Filters[k] = strings.TrimSuffix(v, name.Name) + caller.src.text(helper.Args[j])
									}
								}
							}
							j++
						}
					}
				}
			}
		}
	}
	values := map[string]ast.Expr{}
	for _, arg := range call.Args {
		if _, ok := arg.(*ast.Ident); !ok {
			continue
		}
		_, expr := (redisScope{m: caller}).resolve(arg)
		obj, ok := bare(expr).(*ast.CompositeLit)
		if !ok || shortName(obj.Type) != "SelectFromWhere" {
			continue
		}
		q.conditionsAt(b, edge.From, m.src.unit, obj)
		for _, item := range obj.Elts {
			if kv, ok := item.(*ast.KeyValueExpr); ok {
				values[ident(kv.Key)] = kv.Value
			}
		}
		q.evidence(caller, obj, "本次查询条件")
	}
	ast.Inspect(call, func(n ast.Node) bool {
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			values[ident(kv.Key)] = kv.Value
		}
		if obj, ok := n.(*ast.CompositeLit); ok {
			var key, value string
			for _, elt := range obj.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					switch strings.ToLower(ident(kv.Key)) {
					case "fieldname", "column":
						key = lit(kv.Value)
					case "value":
						value = caller.src.text(kv.Value)
					}
				}
			}
			if key != "" && value != "" {
				q.Filters = append(q.Filters, key+" · "+value)
				q.references = append(q.references, columnRef{key, "筛选"})
			}
		}
		if c, ok := n.(*ast.CallExpr); ok {
			for _, e := range b.calls[edge.From][c.Lparen] {
				q.addConditions(b, e.To, m.src.unit)
			}
		}
		return true
	})
	order := lit(assignments[orderKey])
	if arg := values[orderKey]; arg != nil {
		order = lit(arg)
	}
	if order != "" {
		q.Order = orderText(order)
		for _, part := range strings.Split(order, ",") {
			if fields := strings.Fields(part); len(fields) > 0 {
				q.references = append(q.references, columnRef{fields[0], "排序"})
			}
		}
		if values[orderKey] == nil {
			q.Order = "默认" + q.Order
			q.evidence(m, assignments[orderKey], "默认排序")
		}
	}
	if q.Pagination == "" && limitKey != "" {
		size := shortName(values[limitKey])
		page := shortName(values[pageKey])
		var defaults []string
		if b.graph.API != nil {
			for _, v := range b.graph.API.RequestFields {
				if v.Default == "" {
					continue
				}
				switch normField(v.Name) {
				case normField(page):
					defaults = append(defaults, "默认第 "+v.Default+" 页")
				case normField(size):
					defaults = append(defaults, "每页默认 "+v.Default+" 条")
				}
			}
		}
		parts := defaults
		if positive[limitKey] {
			parts = append(parts, "每页条数大于 0 时限制行数")
		} else {
			parts = append(parts, "限制行数 "+size)
		}
		if offsetExpr != "" {
			prefix := ""
			if positive[pageKey] {
				prefix = "页码大于 0 时"
			}
			parts = append(parts, prefix+"偏移量为 "+offsetExpr)
		}
		q.Pagination = strings.Join(parts, "，")
	}
	if n := assignments[limitKey]; n != nil && m.src.text(n) == "1" {
		q.Pagination = "仅取一条"
	} else if q.shard == nil && !q.Count && values[limitKey] == nil && assignments[limitKey] == nil && values[pageKey] == nil {
		q.Pagination = ""
	}
	if size, ok := values["Size"].(*ast.CallExpr); ok && len(size.Args) == 1 {
		count := size
		if inner, ok := size.Args[0].(*ast.CallExpr); ok {
			count = inner
		}
		if ident(count.Fun) == "len" && len(count.Args) == 1 {
			q.Pagination = "行数上限为 " + caller.src.text(count.Args[0]) + " 的元素个数"
		}
	}
	if q.shard != nil {
		for _, e := range b.graph.Edges {
			if e.From == edge.From && e.pos < call.Lparen && cacheMissGuard(caller, e.pos, call.Lparen) {
				fn := b.methods[e.To]
				ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
					if c, ok := n.(*ast.CallExpr); ok && shortName(c.Fun) == "MGet" {
						q.Rules = append(q.Rules, "缓存分支 · 批量读取后，仅未取到有效值的集合非空时查表")
						q.evidence(fn, c, "批量读取缓存")
					}
					return true
				})
			}
		}
	}
	b.describeShard(q, edge.From, q.shard)
	if strings.HasPrefix(q.Pagination, "行数上限为") {
		for i, filter := range q.Filters {
			if col, arg, ok := strings.Cut(filter, " · 属于"); ok {
				scope := "本批"
				if q.Shard {
					scope = "当前分组"
				}
				q.Filters[i] = col + " IN (" + arg + ") · 仅查询" + scope + "传入的值"
			}
		}
	}
	b.queryFlowLines(q, edge.From)
	q.response(b.graph.API)
	if q.Shard && len(q.Columns) > 0 {
		for _, name := range q.Columns {
			q.references = append(q.references, columnRef{name, "读取列"})
		}
		return q
	}
	if explicit := values[projectionKey]; explicit != nil {
		if cols := lit(explicit); cols != "" {
			q.Columns = strings.Split(cols, ",")
			for i, name := range q.Columns {
				name = strings.TrimSpace(name)
				q.Columns[i] = name
				q.references = append(q.references, columnRef{name, "读取列"})
			}
		}
		return q
	}
	if cols := lit(assignments[projectionKey]); cols != "" {
		q.Columns = strings.Split(cols, ",")
		for _, name := range q.Columns {
			q.references = append(q.references, columnRef{name, "读取列"})
		}
		return q
	}
	if projectionKey == "" || assignments[projectionKey] == nil || !refersToType(m.src.unit, assignments[projectionKey], rowType, 0) {
		return q
	}
	for _, src := range m.src.files {
		if src.tree == nil {
			continue
		}
		for _, d := range src.tree.Decls {
			decl, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range decl.Specs {
				t, ok := spec.(*ast.TypeSpec)
				if !ok || t.Name.Name != rowType {
					continue
				}
				st, ok := t.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, field := range st.Fields.List {
					if field.Tag == nil {
						continue
					}
					col := strings.Split(reflect.StructTag(lit(field.Tag)).Get("db"), ",")[0]
					if col != "" && col != "-" {
						q.references = append(q.references, columnRef{col, "读取列"})
						q.Columns = append(q.Columns, fieldText(APIField{Name: col, Comment: strings.TrimSpace(field.Comment.Text())}))
					}
				}
				q.Evidence = append(q.Evidence, src.loc(t, "模型字段"))
			}
		}
	}
	return q
}
func normField(s string) string { return strings.ToLower(strings.ReplaceAll(s, "_", "")) }

// Resolve comparison constants from the model's declarations. The helper's
// parameter position binds a column literal to its actual operator(s).
func (q *DatabaseQuery) addConditions(b *flowBuilder, id int, model *unit) {
	q.conditionsAt(b, id, model, b.methods[id].decl.Body)
}
func (q *DatabaseQuery) conditionsAt(b *flowBuilder, id int, model *unit, root ast.Node) {
	m := b.methods[id]
	ops := map[string]string{"=": "等于", ">=": "大于等于", "<=": "小于等于", ">": "大于", "<": "小于", "!=": "不等于", "like": "模糊匹配", "in": "属于"}
	constants := map[string]string{}
	for _, f := range model.files {
		if f.tree == nil {
			continue
		}
		for _, d := range f.tree.Decls {
			decl, ok := d.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				continue
			}
			for _, spec := range decl.Specs {
				if v, ok := spec.(*ast.ValueSpec); ok && len(v.Values) == 1 && len(v.Names) == 1 {
					if s := strings.ToLower(lit(v.Values[0])); ops[s] != "" {
						constants[v.Names[0].Name] = s
					}
				}
			}
		}
	}
	before := len(q.Filters)
	// Bind literal column/value pairs, including conditions built by ranging
	// over a slice of field descriptors. Require the loop to consume the key.
	ast.Inspect(root, func(n ast.Node) bool {
		add := func(key, val, op string) {
			if key != "" && val != "" {
				q.Filters = append(q.Filters, key+" · "+op+val)
				q.references = append(q.references, columnRef{key, "筛选"})
			}
		}
		switch x := n.(type) {
		case *ast.RangeStmt:
			values, ok := bare(x.X).(*ast.CompositeLit)
			if !ok {
				return true
			}
			var keyField, valField string
			ast.Inspect(x.Body, func(v ast.Node) bool {
				kv, ok := v.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				if sel, ok := kv.Value.(*ast.SelectorExpr); ok && ident(sel.X) == ident(x.Value) {
					switch strings.ToLower(ident(kv.Key)) {
					case "fieldname", "column":
						keyField = sel.Sel.Name
					case "value":
						valField = sel.Sel.Name
					}
				}
				return true
			})
			if keyField == "" || valField == "" {
				return true
			}
			for _, entry := range values.Elts {
				if obj, ok := bare(entry).(*ast.CompositeLit); ok {
					var key, val string
					for _, elt := range obj.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							switch ident(kv.Key) {
							case keyField:
								key = lit(kv.Value)
							case valField:
								val = shortName(kv.Value)
								if c, ok := kv.Value.(*ast.CallExpr); ok {
									val = strings.TrimPrefix(shortName(c.Fun), "Get")
								}
							}
						}
					}
					add(key, val, "")
				}
			}
		case *ast.CompositeLit:
			var key, val, op string
			for _, elt := range x.Elts {
				if kv, ok := elt.(*ast.KeyValueExpr); ok {
					switch strings.ToLower(ident(kv.Key)) {
					case "fieldname", "column":
						key = lit(kv.Value)
					case "value":
						val = m.src.text(kv.Value)
					case "operator":
						op = ops[constants[shortName(kv.Value)]]
					}
				}
			}
			add(key, val, op)
		}
		return true
	})
	guards := b.omittedValues()
	hasRange := false
	ast.Inspect(root, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		for _, e := range b.calls[id][c.Lparen] {
			helper := b.methods[e.To]
			params := map[string]int{}
			for _, field := range helper.decl.Type.Params.List {
				for _, name := range field.Names {
					params[name.Name] = len(params)
				}
			}
			var column string
			var tests []string
			ast.Inspect(helper.decl.Body, func(n ast.Node) bool {
				obj, ok := n.(*ast.CompositeLit)
				if !ok {
					return true
				}
				var op, col string
				for _, item := range obj.Elts {
					kv, ok := item.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if pos, ok := params[ident(kv.Value)]; ok && pos < len(c.Args) && lit(c.Args[pos]) != "" {
						col = lit(c.Args[pos])
					}
					if s := constants[shortName(kv.Value)]; s != "" {
						op = s
					}
					if s := strings.ToLower(lit(kv.Value)); ops[s] != "" {
						op = s
					}
				}
				if col != "" && op != "" {
					column = col
					tests = append(tests, op)
				}
				return true
			})
			if column == "" {
				continue
			}
			label := column
			if b.graph.API != nil {
				for _, f := range b.graph.API.RequestFields {
					if normField(f.Name) == normField(column) {
						label = fieldText(f)
						break
					}
				}
			}
			var desc []string
			for _, op := range tests {
				desc = append(desc, ops[op])
			}
			rule := strings.Join(desc, "、") + "传入值"
			if slices.Equal(tests, []string{">=", "<="}) && rangeBounds(helper) {
				rule = "第 1 项为起点，第 2 项为终点，包含边界"
				hasRange = true
				for _, link := range b.graph.Edges {
					if link.From != e.To {
						continue
					}
					convert := b.methods[link.To]
					ast.Inspect(convert.decl.Body, func(n ast.Node) bool {
						call, ok := n.(*ast.CallExpr)
						if !ok {
							return true
						}
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Unix" && convert.src.imports[ident(sel.X)] == "time" && len(call.Args) == 2 && convert.src.text(call.Args[1]) == "0" {
							rule = "秒级时间戳，" + strings.TrimPrefix(rule, "秒级时间戳，")
							q.evidence(convert, call, "时间转换")
						}
						return true
					})
				}
			}
			if gate := guards[normField(column)]; gate != "" {
				rule += "（" + gate + "）"
			}
			q.references = append(q.references, columnRef{column, "筛选"})
			q.Filters = append(q.Filters, label+" · "+rule)
			q.evidence(helper, helper.decl, "比较条件")
		}
		return true
	})
	if len(q.Filters) > before {
		q.evidence(m, m.decl, "组装筛选条件")
		if hasRange {
			q.Rules = append(q.Rules, "范围条件按传入项生效，只有起点时不设上限。")
		}
		if slices.ContainsFunc(q.Filters, func(s string) bool { return strings.Contains(s, "不参与筛选") }) {
			q.Rules = append(q.Rules, "已识别的空值会在请求转换时省略，具体见各字段。")
		}
	}
}

// Match request-field conversions whose callee explicitly returns nil for
// zero/empty input. Do not derive omission behavior from the Go type alone.
func (b *flowBuilder) omittedValues() map[string]string {
	result := map[string]string{}
	if b.graph.API == nil {
		return result
	}
	for i, m := range b.methods {
		if m.loc.Repo != b.graph.API.Repo {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			c, ok := kv.Value.(*ast.CallExpr)
			if !ok || len(c.Args) != 1 {
				return true
			}
			name := normField(ident(kv.Key))
			if name == "" || name != normField(shortName(c.Args[0])) {
				return true
			}
			for _, e := range b.calls[i][c.Lparen] {
				fn := b.methods[e.To]
				body := fn.decl.Body.List
				if len(body) < 1 || len(fn.decl.Type.Params.List) != 1 || len(fn.decl.Type.Params.List[0].Names) != 1 {
					continue
				}
				guard, ok := body[0].(*ast.IfStmt)
				if !ok || len(guard.Body.List) != 1 {
					continue
				}
				ret, ok := guard.Body.List[0].(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 || ident(ret.Results[0]) != "nil" {
					continue
				}
				cond, ok := guard.Cond.(*ast.BinaryExpr)
				if !ok || cond.Op != token.EQL {
					continue
				}
				param := fn.decl.Type.Params.List[0].Names[0].Name
				if ident(cond.X) == param {
					switch fn.src.text(cond.Y) {
					case "0":
						result[name] = "0 不参与筛选"
					case `""`:
						result[name] = "空字符串不参与筛选"
					}
				}
			}
			return true
		})
	}
	return result
}

func constantString(u *unit, name string) string {
	for _, f := range u.files {
		if f.tree == nil {
			continue
		}
		for _, d := range f.tree.Decls {
			decl, ok := d.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				continue
			}
			for _, spec := range decl.Specs {
				if v, ok := spec.(*ast.ValueSpec); ok && len(v.Names) == 1 && v.Names[0].Name == name && len(v.Values) == 1 {
					return lit(v.Values[0])
				}
			}
		}
	}
	return ""
}
func sqlArgument(m *method, arg ast.Expr) string {
	if s := lit(arg); s != "" {
		return s
	}
	name := ident(arg)
	if name == "" {
		return ""
	}
	value := ""
	matches := 0
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= arg.Pos() {
			return false
		}
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == 1 && len(x.Rhs) == 1 && ident(x.Lhs[0]) == name {
				matches++
				value = lit(x.Rhs[0])
			}
		case *ast.ValueSpec:
			if len(x.Names) == 1 && len(x.Values) == 1 && x.Names[0].Name == name {
				matches++
				value = lit(x.Values[0])
			}
		}
		return true
	})
	if matches == 1 {
		return value
	}
	if matches == 0 {
		return constantString(m.src.unit, name)
	}
	return ""
}

// A row type alone does not prove that all columns were requested. Check
// the projection initializer's dependency on that type before using db tags.
func refersToType(u *unit, expr ast.Expr, typ string, depth int) bool {
	if typ == "" || depth > 5 {
		return false
	}
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if found {
			return false
		}
		if id, ok := n.(*ast.Ident); ok {
			if id.Name == typ {
				found = true
				return false
			}
			if v, ok := u.globals[id.Name]; ok {
				found = refersToType(u, v.expr, typ, depth+1)
			}
		}
		return true
	})
	return found
}

func rangeBounds(m *method) bool {
	var bounds []string
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if x, ok := n.(*ast.BinaryExpr); ok && x.Op == token.GEQ {
			if c, ok := x.X.(*ast.CallExpr); ok && ident(c.Fun) == "len" {
				bounds = append(bounds, m.src.text(x.Y))
			}
		}
		return true
	})
	return slices.Equal(bounds, []string{"1", "2"})
}

// Record only collection guards on unambiguous call sites. An empty batch
// often returns early, while optional work runs inside a positive guard.
func (b *flowFrame) batchGuards(q *DatabaseQuery, call *ast.CallExpr) {
	for i, id := range b.stack {
		m := b.methods[id]
		pos := call.Lparen
		if i+1 < len(b.stack) {
			pos = token.NoPos
			for _, e := range b.graph.Edges {
				if e.From == id && e.To == b.stack[i+1] {
					if pos != token.NoPos {
						pos = token.NoPos
						break
					}
					pos = e.pos
				}
			}
		}
		if pos == token.NoPos || m.decl.Body == nil {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			if n == nil || pos < n.Pos() || pos > n.End() {
				return false
			}
			block, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}
			for _, st := range block.List {
				guard, ok := st.(*ast.IfStmt)
				if !ok || guard.Pos() >= pos || guard.Else != nil || guard.Init != nil || len(guard.Body.List) == 0 {
					continue
				}
				cmp, ok := guard.Cond.(*ast.BinaryExpr)
				if !ok || m.src.text(cmp.Y) != "0" {
					continue
				}
				length, ok := cmp.X.(*ast.CallExpr)
				if !ok || ident(length.Fun) != "len" || len(length.Args) != 1 || ident(length.Args[0]) == "" {
					continue
				}
				inside := guard.Body.Pos() < pos && pos < guard.Body.End()
				exit := false
				switch x := guard.Body.List[len(guard.Body.List)-1].(type) {
				case *ast.ReturnStmt:
					exit = true
				case *ast.BranchStmt:
					exit = x.Tok == token.CONTINUE
				}
				if (inside && cmp.Op == token.GTR) || (guard.End() < pos && exit && (cmp.Op == token.EQL || cmp.Op == token.LEQ)) {
					rule := "调用条件 · " + m.src.text(length.Args[0]) + " 非空"
					if !slices.Contains(q.Rules, rule) {
						q.Rules = append(q.Rules, rule)
						q.evidence(m, guard.Cond, "调用条件")
					}
				}
			}
			return true
		})
	}
}

// Prefer the model constructed at this call site over a package default.
func (b *flowBuilder) bindModelTable(q *DatabaseQuery, id int, call *ast.CallExpr, model *unit, typ, key string) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	caller := b.methods[id]
	init := sel.X
	if _, ok := init.(*ast.Ident); ok {
		_, init = (redisScope{m: caller}).resolve(init)
	}
	ctor, ok := init.(*ast.CallExpr)
	if !ok {
		return
	}
	edges := b.calls[id][ctor.Lparen]
	if len(edges) != 1 {
		return
	}
	fn := b.methods[edges[0].To]
	if fn.src.unit != model || fn.decl.Body == nil {
		return
	}
	var tables []string
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		obj, ok := n.(*ast.CompositeLit)
		if !ok || ident(obj.Type) != typ {
			return true
		}
		for _, item := range obj.Elts {
			kv, ok := item.(*ast.KeyValueExpr)
			if !ok || ident(kv.Key) != key {
				continue
			}
			arg := kv.Value
			if _, ok := arg.(*ast.Ident); ok {
				scope := (redisScope{m: caller}).child(fn, ctor.Args)
				_, arg = scope.resolve(arg)
			}
			table := strings.Trim(lit(arg), "`")
			if table == "" {
				table = "动态表"
				if arg != nil {
					q.shard = b.shardSource(id, arg)
				}
				if field, ok := arg.(*ast.SelectorExpr); ok && arg.Pos() >= ctor.Pos() && arg.End() <= ctor.End() {
					table += "（按 " + caller.src.text(field) + " 选择）"
				}
			}
			if !slices.Contains(tables, table) {
				tables = append(tables, table)
			}
		}
		return false
	})
	if len(tables) == 0 {
		return
	}
	q.Tables = tables
	q.Evidence = slices.DeleteFunc(q.Evidence, func(l Location) bool { return l.Name == "模型表名" })
	q.evidence(caller, ctor, "实际模型构造参数")
}
