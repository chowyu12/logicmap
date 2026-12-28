package analysis

import (
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"strings"

	sql "github.com/xwb1989/sqlparser"
)

// Keep bindings local to a concrete receiver, never to a shared SQL helper.
type dbBindings struct {
	fields  map[string]map[string]string
	columns map[string][]string
}

func bindings(u *unit) *dbBindings {
	d := &dbBindings{map[string]map[string]string{}, map[string][]string{}}
	for _, f := range u.files {
		if f.tree == nil {
			continue
		}
		ast.Inspect(f.tree, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.TypeSpec:
				if st, ok := x.Type.(*ast.StructType); ok {
					for _, v := range st.Fields.List {
						if v.Tag == nil {
							continue
						}
						col := strings.Split(reflect.StructTag(lit(v.Tag)).Get("db"), ",")[0]
						if col != "" && col != "-" {
							d.columns[x.Name.Name] = append(d.columns[x.Name.Name], "`"+col+"`")
						}
					}
				}
			case *ast.CompositeLit:
				typ := ident(x.Type)
				if typ == "" {
					return true
				}
				for _, e := range x.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						key, val := ident(kv.Key), lit(kv.Value)
						if val == "" {
							val = lit(u.globals[ident(kv.Value)].expr)
						}
						if key == "" || val == "" {
							continue
						}
						if d.fields[typ] == nil {
							d.fields[typ] = map[string]string{}
						}
						if old, has := d.fields[typ][key]; has && old != val {
							val = ""
						}
						d.fields[typ][key] = val
					}
				}
			}
			return true
		})
	}
	return d
}

type sqlScope struct {
	resolveCall func(*ast.CallExpr) string

	*dbBindings
	u            *unit
	recv         string
	fieldsByName map[string]string
	locals       map[string]string
	lists        map[string][]string
}

func (s sqlScope) value(e ast.Expr, depth int) string {
	if depth > 16 || e == nil {
		return ""
	}
	next := func(v ast.Expr) string { return s.value(v, depth+1) }
	switch v := bare(e).(type) {
	case *ast.BasicLit:
		return lit(v)
	case *ast.Ident:
		if a, ok := s.locals[v.Name]; ok {
			return a
		}
		return next(s.u.globals[v.Name].expr)
	case *ast.SelectorExpr:
		if val, ok := s.locals[ident(v.X)+"."+v.Sel.Name]; ok {
			return val
		}
		if s.recv != "" && ident(v.X) == s.recv {
			return s.fieldsByName[v.Sel.Name]
		}
	case *ast.SliceExpr:
		// Generated UPDATE builders remove the trailing comma before Exec.
		if h, ok := v.High.(*ast.BinaryExpr); ok && v.Low == nil && h.Op == token.SUB {
			size, ok := h.X.(*ast.CallExpr)
			one, litOK := h.Y.(*ast.BasicLit)
			if ok && litOK && one.Value == "1" && ident(size.Fun) == "len" && len(size.Args) == 1 && ident(v.X) != "" && ident(v.X) == ident(size.Args[0]) {
				return strings.TrimSuffix(next(v.X), ",")
			}
		}
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			a, b := next(v.X), next(v.Y)
			if len(a)+len(b) > 1<<20 {
				return ""
			}
			if s.resolveCall != nil {
				if a == "" {
					a = sqlUnknown
				}
				if b == "" {
					b = sqlUnknown
				}
			}
			return a + b
		}
	case *ast.CallExpr:
		if s.resolveCall != nil {
			if val := s.resolveCall(v); val != "" {
				return val
			}
		}
		if len(v.Args) == 0 {
			return ""
		}
		switch shortName(v.Fun) {
		case "Sprintf":
			format := next(v.Args[0])
			for _, arg := range v.Args[1:] {
				i := strings.Index(format, "%")
				if i < 0 || i+1 >= len(format) {
					break
				}
				val := next(arg)
				if val == "" {
					val = "?"
					if s.resolveCall != nil {
						val = sqlUnknown
					}
				}
				if len(format)+len(val) > 1<<20 {
					return ""
				}
				format = format[:i] + val + format[i+2:]
			}
			return format
		case "Join":
			if len(v.Args) == 2 {
				if items, ok := s.lists[ident(v.Args[0])]; ok {
					return strings.Join(items, next(v.Args[1]))
				}
				if x := next(v.Args[0]); x != "" {
					return strings.Join(strings.Split(x, ","), next(v.Args[1]))
				}
				return "?"
			}
		case "Remove":
			cols := strings.Split(next(v.Args[0]), ",")
			for _, x := range v.Args[1:] {
				cols = slices.DeleteFunc(cols, func(c string) bool { return c == lit(x) })
			}
			return strings.Join(cols, ",")
		default:
			if len(v.Args) == 1 && strings.Contains(strings.ToLower(shortName(v.Fun)), "field") {
				if obj, ok := bare(v.Args[0]).(*ast.CompositeLit); ok {
					return strings.Join(s.columns[ident(obj.Type)], ",")
				}
			}
		}
	}
	return ""
}

func (t DatabaseTarget) scanSQL(m *method, d *dbBindings, emit func(DatabaseAccess, token.Pos)) bool {
	model := false
	scanStatements(m, d, nil, func(c *ast.CallExpr, query string) {
		if !strings.Contains(strings.ToLower(strings.ReplaceAll(query, "`", "")), strings.ToLower(t.Table)) {
			return
		}
		stmt, err := sql.Parse(query)
		if err != nil {
			return
		}
		sql.Walk(func(n sql.SQLNode) (bool, error) {
			if st, ok := n.(sql.Statement); ok {
				a := t.statement(st)
				if t.accepts(a) {
					a.Site = m.src.loc(c, "执行 SQL")
					emit(a, c.Lparen)
				}
			}
			return true, nil
		}, stmt)
	}, func(name string) {
		if t.table(strings.Trim(name, "`\"")) {
			model = true
		}
	})
	return model
}

func scanStatements(m *method, d *dbBindings, params map[string]string, emit func(*ast.CallExpr, string), binding func(string)) {
	scanSQLScope(m, d, params, func(x *ast.CallExpr, s sqlScope) {
		// Accept an optional context and result destination ahead of
		// the SQL string. Never search subsequent bind values.
		args := x.Args
		switch shortName(x.Fun) {
		case "GetAll", "GetAllWithContext", "Get", "Select", "GetContext", "SelectContext":
			args = args[:min(len(args), 3)]
		case "Query", "QueryContext", "QueryRow", "QueryRowContext", "Exec", "ExecContext", "NamedExec", "NamedExecContext", "PrepareContext", "PrepareBatch":
			args = args[:min(len(args), 2)]
		case "Raw", "Prepare":
			args = args[:min(len(args), 1)]
		default:
			return
		}
		for _, arg := range args {
			query := strings.TrimSpace(s.value(arg, 0))
			if query == "" {
				continue
			}
			emit(x, query)
			break
		}
	}, binding)
}
func scanSQLScope(m *method, d *dbBindings, params map[string]string, visit func(*ast.CallExpr, sqlScope), binding func(string), hooks ...func(*sqlScope)) {
	s := sqlScope{lists: map[string][]string{}, dbBindings: d, u: m.src.unit, locals: map[string]string{}}
	if r := m.decl.Recv; r != nil && len(r.List[0].Names) > 0 {
		s.recv = r.List[0].Names[0].Name
		s.fieldsByName = d.fields[ident(r.List[0].Type)]
	}
	for _, h := range hooks {
		h(&s)
	}
	for k, v := range params {
		s.locals[k] = v
	}
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if len(x.Rhs) == 1 && len(x.Lhs) > 1 && s.resolveCall != nil {
				if c, ok := x.Rhs[0].(*ast.CallExpr); ok {
					s.locals[ident(x.Lhs[0])] = s.resolveCall(c)
				}
			}
			if len(x.Rhs) != len(x.Lhs) {
				break
			}
			for i, l := range x.Lhs {
				if name := ident(l); name != "" {
					delete(s.lists, name)
					if obj, ok := x.Rhs[i].(*ast.CompositeLit); ok {
						if typ, ok := obj.Type.(*ast.ArrayType); ok && ident(typ.Elt) == "string" {
							for _, item := range obj.Elts {
								v := s.value(item, 0)
								if v == "" {
									v = "?"
								}
								s.lists[name] = append(s.lists[name], v)
							}
						}
					}
					val := s.value(x.Rhs[i], 0)
					if x.Tok == token.ADD_ASSIGN {
						val = s.locals[name] + val
					}
					if len(val) > 1<<20 {
						val = ""
					}
					s.locals[name] = val
				} else if _, ok := l.(*ast.SelectorExpr); ok {
					if v, ok := x.Rhs[i].(*ast.SelectorExpr); ok && binding != nil {
						binding(s.value(v, 0))
					}
				}
			}
		case *ast.ValueSpec:
			for i, k := range x.Names {
				if i < len(x.Values) {
					s.locals[k.Name] = s.value(x.Values[i], 0)
				}
			}
		case *ast.CallExpr:
			visit(x, s)
		}
		return true
	})
}

func (t DatabaseTarget) modelAccess(q *DatabaseQuery) DatabaseAccess {
	a := DatabaseAccess{Operation: "SELECT"}
	if t.Column == "" {
		a.role("查询", false)
		return a
	}
	for _, c := range q.references {
		if strings.EqualFold(strings.Trim(c.name, " `"), t.Column) {
			a.role(c.role, false)
		}
	}
	return a
}

func (out *CallerReport) databasePaths(apis []API, entries map[Location]*method, incoming map[*method][]arc, queue []*method) {
	t := *out.Database
	b, ids := callerGraph(queue, incoming)
	cache := map[*unit]*dbBindings{}
	for i, m := range queue {
		if m.decl.Body == nil {
			continue
		}
		u := m.src.unit
		d, seen := cache[u]
		if !seen {
			for _, src := range u.files {
				if strings.Contains(strings.ToLower(string(src.data)), strings.ToLower(t.Table[strings.LastIndex(t.Table, ".")+1:])) {
					d = bindings(u)
					break
				}
			}
			cache[u] = d
		}
		if d == nil {
			continue
		}
		model := t.scanSQL(m, d, func(a DatabaseAccess, pos token.Pos) {
			var tail []arc
			if calls := b.calls[i][pos]; len(calls) > 0 {
				tail = append(tail, arc{m, queue[calls[0].To], calls[0]})
			}
			out.paths(apis, entries, incoming, m, nil, tail, &a)
		})
		if !model || t.Access == "write" {
			continue
		}
		for _, step := range incoming[m] {
			e := step.edge
			e.From = ids[step.from]
			e.To = i
			q := b.modelQuery(i, e)
			if q == nil || !t.table(q.Tables[0]) {
				continue
			}
			a := t.modelAccess(q)
			if !t.accepts(a) {
				continue
			}
			// Pick the final row query, not the count query. Only traverse
			// package-local helpers downstream of this specific model binding.
			for _, loc := range q.Evidence {
				if loc.Name == "执行查询" {
					a.Site = loc
				}
			}
			tail := b.executionPath(i, a.Site)
			if tail != nil {
				out.paths(apis, entries, incoming, step.from, nil, append([]arc{step}, tail...), &a)
			}
		}
	}
}
func callerGraph(queue []*method, incoming map[*method][]arc) (flowBuilder, map[*method]int) {
	b := flowBuilder{methods: queue, graph: &CallGraph{}, calls: make([]map[token.Pos][]CallEdge, len(queue))}
	ids := map[*method]int{}
	for i, m := range queue {
		ids[m] = i
	}
	for i, m := range queue {
		for _, step := range incoming[m] {
			e := step.edge
			e.To = i
			e.From = ids[step.from]
			if b.calls[e.From] == nil {
				b.calls[e.From] = map[token.Pos][]CallEdge{}
			}
			b.calls[e.From][e.pos] = append(b.calls[e.From][e.pos], e)
			b.graph.Edges = append(b.graph.Edges, e)
		}
	}
	return b, ids
}
func (b *flowBuilder) executionPath(start int, site Location) []arc {
	paths := map[int][]arc{start: {}}
	queue := []int{start}
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		m := b.methods[id]
		here := m.loc.Root == site.Root && m.loc.Path == site.Path && m.loc.Line <= site.Line && site.Line <= m.src.set.Position(m.decl.End()).Line
		for _, e := range b.graph.Edges {
			if e.From != id {
				continue
			}
			dst := b.methods[e.To]
			step := arc{m, dst, e}
			if here && e.Line == site.Line {
				return append(paths[id], step)
			}
			if _, ok := paths[e.To]; !ok && dst.src.unit == m.src.unit {
				paths[e.To] = append(slices.Clone(paths[id]), step)
				queue = append(queue, e.To)
			}
		}
		if here {
			return paths[id]
		}
	}
	return nil
}
