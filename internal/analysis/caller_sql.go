package analysis

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"

	sql "github.com/xwb1989/sqlparser"
)

// Require a string argument flowing into an SQL execution call. A business
// method named Select, or a string used only as a bind value, isn't enough.
func sqlInput(m *method) int {
	if m == nil || m.decl.Body == nil {
		return -1
	}
	names := map[string]int{}
	i := 0
	for _, f := range m.decl.Type.Params.List {
		for _, n := range f.Names {
			if ident(f.Type) == "string" && n.Name != "_" {
				names[n.Name] = i
			}
			i++
		}
	}
	if len(names) == 0 {
		return -1
	}
	slot := -1
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var k int
		switch shortName(c.Fun) {
		case "SelectContext", "GetContext":
			k = 2
		case "Select":
			k = 1
			if len(c.Args) > 2 && (shortName(c.Args[0]) == "ctx" || shortName(c.Args[0]) == "context") {
				k = 2
			}
		case "ExecContext", "QueryContext", "QueryRowContext", "NamedExecContext":
			k = 1
		case "Exec", "Query", "QueryRow", "NamedExec", "Raw":
			k = 0
		default:
			return true
		}
		if len(c.Args) > k {
			if j, ok := names[ident(c.Args[k])]; ok {
				if slot != -1 && slot != j {
					slot = -2
				} else {
					slot = j
				}
			}
		}
		return true
	})
	return slot
}

type sqlTrace struct {
	infraSQL
	ids     map[*method]int
	callsAt map[*method]map[token.Pos]*ast.CallExpr
}

func (s *sqlTrace) call(a arc) *ast.CallExpr {
	if s.callsAt[a.from] == nil {
		index := map[token.Pos]*ast.CallExpr{}
		ast.Inspect(a.from.decl.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				index[c.Lparen] = c
			}
			return true
		})
		s.callsAt[a.from] = index
	}
	return s.callsAt[a.from][a.edge.pos]
}

// Resolve each incoming call separately before walking back to HTTP entries.
// Sharing a single shortest path to the client would drop sibling queries.
func (out *CallerReport) sqlPaths(apis []API, entries map[Location]*method, incoming map[*method][]arc, queue []*method, r *resolver, target *method, slot int) {
	b, ids := callerGraph(queue, incoming)
	b.resolver = r
	b.graph.Repositories = out.Repositories
	// Limit injection discovery to upstream methods which can select a model.
	near := []*method{target}
	seen := map[*method]bool{target: true}
	for start, depth := 0, 0; depth < 3; depth++ {
		end := len(near)
		for _, m := range near[start:end] {
			for _, a := range incoming[m] {
				if !seen[a.from] && a.edge.RPC == "" {
					near = append(near, a.from)
					seen[a.from] = true
				}
			}
		}
		start = end
	}
	r.infraBindings(b.graph, near)
	for i, dep := range b.graph.Framework {
		b.graph.Framework[i].Function = ids[near[dep.Function]]
	}
	s := sqlTrace{infraSQL{&b, map[*unit]*dbBindings{}}, ids, map[*method]map[token.Pos]*ast.CallExpr{}}
	var visit func([]arc)
	visit = func(tail []arc) {
		head := tail[0].from
		q, more := s.resolveQuery(tail, slot)
		expanded := false
		if more && len(tail) < 6 {
			for _, a := range incoming[head] {
				if a.edge.RPC != "" || a.from == target || slices.ContainsFunc(tail, func(v arc) bool { return v.from == a.from }) {
					continue
				}
				expanded = true
				visit(append([]arc{a}, tail...))
			}
		}
		if expanded {
			// Keep HTTP handlers which are themselves the enclosing function.
			entry := false
			for _, m := range entries {
				if m == head {
					entry = true
					break
				}
			}
			if !entry {
				return
			}
		}
		start := len(out.Matches)
		out.paths(apis, entries, incoming, head, nil, tail, nil)
		if expanded {
			matches := out.Matches[start:]
			out.Matches = out.Matches[:start]
			for _, p := range matches {
				if len(p.Edges) == len(tail) {
					out.Matches = append(out.Matches, p)
				}
			}
		}
		if q == nil || len(q.Tables) == 0 {
			if recovered := s.recoverSQL(tail, slot); recovered != nil {
				q = recovered
			}
		}
		if q == nil {
			q = &DatabaseQuery{}
		}
		for _, step := range tail[:len(tail)-1] {
			loc := step.from.loc
			loc.Line = step.edge.Line
			loc.Name = "调用方传参"
			q.Evidence = append(q.Evidence, loc)
		}
		end := tail[len(tail)-1]
		q.Evidence = append(q.Evidence, Location{Root: end.from.loc.Root, Repo: end.from.loc.Repo, Path: end.from.loc.Path, Name: "SQL 传参", Line: end.edge.Line})
		queryTemplate(q)
		q.FlowLines = nil
		for _, section := range q.Sections() {
			if section.Title != "源码依据" && section.Title != "调用路径" {
				q.FlowLines = append(q.FlowLines, section.Title+" · "+strings.Join(section.Lines, "、"))
			}
		}
		if len(q.Tables) == 0 {
			q.FlowLines = append(q.FlowLines, "表名未确认 · SQL 依赖运行时参数或未解析的构造逻辑")
		}
		for i := start; i < len(out.Matches); i++ {
			out.Matches[i].Query = q
		}
	}
	for _, a := range incoming[target] {
		if a.from != target {
			visit([]arc{a})
		}
	}
	slices.SortStableFunc(out.Matches, func(a, b CallerPath) int { return a.apiIndex - b.apiIndex })
	out.groupSQL()
}

func (s *sqlTrace) resolveQuery(tail []arc, slot int) (*DatabaseQuery, bool) {
	last := tail[len(tail)-1]
	c := s.call(last)
	if c == nil || len(c.Args) <= slot {
		return nil, false
	}
	m := last.from
	arg := c.Args[slot]
	body := m.src.text(m.decl.Body)
	if len(tail) > 1 {
		parent := tail[len(tail)-2]
		if strings.Contains(body, ".BaseTable") && strings.Contains(body, ".Joins") {
			if q := s.joinQuery(parent, tail); q != nil {
				return q, false
			}
			if len(tail) == 2 && hasStringParam(parent.from) {
				return nil, true
			}
		}
		// Bind generated option structs to the concrete receiver on this path.
		if _, ok := arg.(*ast.SelectorExpr); ok && parent.from.src.unit == m.src.unit {
			if q := s.derivedQuery(parent); q != nil {
				return q, false
			}
			if parent.from.decl.Recv == nil {
				return nil, false
			}
			if len(tail) == 2 {
				return nil, true
			}
			edge := tail[len(tail)-3].edge
			edge.From = s.ids[tail[len(tail)-3].from]
			edge.To = s.ids[parent.from]
			bound := s.boundTable(edge)
			if q := s.inlineOptions(parent.from, s.call(parent), bound); q != nil {
				return q, false
			}
			if q := s.modelQuery(edge.To, edge); q != nil {
				for _, ev := range q.Evidence {
					if ev.Name == "执行查询" && ev.Root == m.loc.Root && ev.Path == m.loc.Path && ev.Line == last.edge.Line {
						return q, false
					}
				}
			}
		}
	}
	if len(tail) == 1 {
		if _, ok := arg.(*ast.SelectorExpr); ok || strings.Contains(body, ".BaseTable") || strings.Contains(body, "ConcatSelectParam") {
			return nil, true
		}
	}
	params := map[string]string{}
	for _, a := range tail[:len(tail)-1] {
		call := s.call(a)
		if call == nil {
			return nil, false
		}
		next := map[string]string{}
		for i, v := range call.Args {
			if name := sqlParameter(a.to, i); name != "" {
				next[name] = s.argument(a.from, call, v, params)
			}
		}
		params = next
	}
	if name := ident(arg); name != "" && strings.Contains(body, "switch") {
		for _, stmt := range m.decl.Body.List {
			if stmt.Pos() >= c.Pos() {
				break
			}
			if sw, ok := stmt.(*ast.SwitchStmt); ok {
				assigned := false
				ast.Inspect(sw, func(n ast.Node) bool {
					if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && ident(a.Lhs[0]) == name {
						assigned = true
					}
					return !assigned
				})
				if assigned {
					if branches := s.recoverSQL(tail, slot); branches != nil && len(branches.Branches) > 1 {
						return branches, false
					}
				}
			}
		}
	}
	text := s.argument(m, c, arg, params)
	q := parsedCallerSQL(text)
	if q != nil {
		q.SQL = text
		q.SQLKind = "静态模板 · 分支和绑定值待核对"
		if lit(arg) != "" {
			q.SQLKind = "源码 SQL"
		}
		// A caller can supply the projection or predicates as well as the table.
		if strings.Contains(text, sqlUnknown) && len(tail) < 4 && hasStringParam(tail[0].from) {
			return q, true
		}
		if strings.Contains(body, "ConcatSelectParam") && len(tail) > 1 {
			s.mapConditions(q, tail[len(tail)-2])
		}
		return q, false
	}
	if sel, ok := arg.(*ast.SelectorExpr); ok {
		if x, ok := sel.X.(*ast.Ident); ok {
			if src, _ := infraResult(m, x); src != nil {
				if q := s.inlineOptions(m, src, ""); q != nil {
					return q, false
				}
			}
		}
		if len(tail) >= 2 {
			parent := tail[len(tail)-2]
			if q := s.inlineOptions(parent.from, s.call(parent), ""); q != nil {
				return q, false
			}
		}
		return nil, false
	}
	if len(tail) == 1 {
		if x, ok := bare(arg).(*ast.Ident); ok {
			if builder, index := infraResult(m, x); builder != nil && index > 0 && len(s.calls[s.ids[m]][builder.Lparen]) == 1 {
				return nil, true
			}
		}
	}
	if len(tail) == 1 && m.decl.Recv != nil && strings.Contains(body, ".table") && s.scope(s.ids[m]).fieldsByName["table"] == "" {
		return nil, true
	}
	if len(tail) < 4 && hasStringParam(tail[0].from) {
		return nil, true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(text)), "select ") {
		return &DatabaseQuery{SQL: text, SQLKind: "部分还原"}, false
	}
	return nil, false
}
func hasStringParam(m *method) bool {
	for _, f := range m.decl.Type.Params.List {
		if ident(f.Type) == "string" {
			return true
		}
	}
	return false
}

func (s *sqlTrace) argument(m *method, call *ast.CallExpr, arg ast.Expr, params map[string]string) string {
	id := s.ids[m]
	sc := s.scope(id)
	var text string
	scanSQLScope(m, sc.dbBindings, params, func(c *ast.CallExpr, scope sqlScope) {
		if c == call {
			text = scope.value(arg, 0)
		}
	}, nil, func(scope *sqlScope) {
		scope.resolveCall = func(c *ast.CallExpr) string {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && len(c.Args) > 0 && sel.Sel.Name == "In" && strings.HasSuffix(m.src.imports[ident(sel.X)], "/sqlx") {
				return scope.value(c.Args[0], 1)
			}
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "String" && ident(sel.X) != "" {
				return assembledSQL(m, c, ident(sel.X), *scope)
			}
			if shortName(c.Fun) == "TableName" {
				return s.expr(id, c, 0)
			}
			edges := s.calls[id][c.Lparen]
			if len(edges) != 1 || edges[0].RPC != "" {
				return ""
			}
			dst := edges[0].To
			fn := s.methods[dst]
			if fn.decl.Body == nil || fn.decl.Type.Results == nil || len(fn.decl.Type.Results.List) == 0 || ident(fn.decl.Type.Results.List[0].Type) != "string" {
				return ""
			}
			body := fn.decl.Body.List
			if len(body) == 0 {
				return ""
			}
			ret, ok := body[len(body)-1].(*ast.ReturnStmt)
			if !ok || len(ret.Results) == 0 {
				return ""
			}
			sc := s.scope(dst)
			if len(body) == 1 {
				for i, x := range c.Args {
					if name := sqlParameter(fn, i); name != "" {
						sc.locals[name] = scope.value(x, 1)
					}
				}
				sc.resolveCall = func(*ast.CallExpr) string { return "" }
				return sc.value(ret.Results[0], 0)
			}
			if name := ident(ret.Results[0]); name != "" {
				for _, stmt := range body {
					if a, ok := stmt.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && ident(a.Lhs[0]) == name {
						if v := sc.value(a.Rhs[0], 0); strings.HasPrefix(strings.ToUpper(strings.TrimSpace(v)), "FROM ") {
							return v + " " + sqlUnknown
						}
					}
				}
			}
			return ""
		}
	})
	return text
}

func parsedCallerSQL(text string) *DatabaseQuery {
	if len(text) == 0 || len(text) > 1<<20 {
		return nil
	}
	for offset := 0; offset < len(text); {
		idx := strings.Index(text[offset:], sqlUnknown)
		if idx < 0 {
			break
		}
		i := offset + idx
		offset = i + len(sqlUnknown)
		prefix := strings.ToLower(text[:i])
		if strings.HasSuffix(strings.TrimSpace(prefix), "from") || strings.HasSuffix(strings.TrimSpace(prefix), "join") ||
			(i > 0 && strings.ContainsAny(text[i-1:i], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.`") && (strings.Contains(prefix, " from ") && !strings.Contains(prefix, " where ") && !strings.Contains(prefix, " order by "))) {
			return nil
		}
	}
	st, err := sql.Parse(text)
	if err == nil {
		if sel, ok := st.(*sql.Select); ok {
			q := &DatabaseQuery{}
			sql.Walk(func(n sql.SQLNode) (bool, error) {
				switch v := n.(type) {
				case *sql.AliasedTableExpr:
					if t, ok := v.Expr.(sql.TableName); ok {
						name := strings.ReplaceAll(sql.String(t), "`", "")
						if name != "dual" && infraTableName.MatchString(name) && !slices.Contains(q.Tables, name) {
							q.Tables = append(q.Tables, name)
						}
					}
				case *sql.JoinTableExpr:
					if v.Condition.On != nil {
						q.Rules = append(q.Rules, "关联条件 · "+sql.String(v.Condition.On))
					}
				}
				return true, nil
			}, sel.From)
			if len(q.Tables) == 0 {
				return nil
			}
			for _, e := range sel.SelectExprs {
				q.Columns = append(q.Columns, sql.String(e))
			}
			if sel.Where != nil {
				q.Filters = []string{sql.String(sel.Where.Expr)}
			}
			if sel.OrderBy != nil {
				q.Order = sql.String(sel.OrderBy)
			}
			if sel.Limit != nil {
				q.Pagination = sql.String(sel.Limit)
			}
			return q
		}
	}
	q := queryFromSQL(text, false)
	if q == nil || len(q.Tables) == 0 || !infraTableName.MatchString(q.Tables[0]) {
		return nil
	}
	if err != nil {
		q.Rules = append(q.Rules, "SQL 部分动态拼接，条件和字段可能不完整")
	}
	return q
}

// Unwrap a local query-parameter builder only when its return is unambiguous.
func (s *sqlTrace) builder(id int, x ast.Expr) (int, ast.Expr) {
	for i := 0; i < 5; i++ {
		if _, ok := x.(*ast.Ident); ok {
			_, v := infraScope(s.resolver, s.methods[id]).resolve(x)
			if v != nil && v.Pos() < x.Pos() {
				x = v
				continue
			}
		}
		c, ok := x.(*ast.CallExpr)
		if !ok {
			break
		}
		edges := s.calls[id][c.Lparen]
		if len(edges) != 1 || edges[0].RPC != "" {
			break
		}
		dst := edges[0].To
		body := s.methods[dst].decl.Body
		if body == nil || len(body.List) == 0 {
			break
		}
		ret, ok := body.List[len(body.List)-1].(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 {
			break
		}
		id, x = dst, ret.Results[0]
	}
	return id, x
}
func (s *sqlTrace) joinQuery(a arc, tail []arc) *DatabaseQuery {
	c := s.call(a)
	if c == nil || len(c.Args) == 0 {
		return nil
	}
	slot := -1
	for i := range c.Args {
		param := sqlParameter(a.to, i)
		if param != "" && strings.Contains(a.to.src.text(a.to.decl.Body), param+".BaseTable") {
			slot = i
			break
		}
	}
	if slot < 0 {
		return nil
	}
	id, x := s.builder(s.ids[a.from], c.Args[slot])
	obj, ok := bare(x).(*ast.CompositeLit)
	if !ok {
		return nil
	}
	q := &DatabaseQuery{}
	var base []string
	for _, e := range obj.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		switch ident(kv.Key) {
		case "BaseTable":
			k, v := s.builder(id, kv.Value)
			val := s.scope(k).value(v, 0)
			if val == "" && len(tail) > 2 && k == s.ids[a.from] {
				up := tail[len(tail)-3]
				if call := s.call(up); call != nil {
					for i, x := range call.Args {
						if ident(v) != "" && sqlParameter(a.from, i) == ident(v) {
							val = s.scope(s.ids[up.from]).value(x, 0)
						}
					}
				}
			}
			if val == "" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(val)), "as ") {
				val = s.expr(k, v, 0)
			}
			if hit := infraTableName.FindStringSubmatch(strings.ReplaceAll(strings.TrimSpace(val), "`", "")); hit != nil && !strings.EqualFold(hit[1], "as") {
				q.sqlFrom = val
				base = []string{hit[1]}
			} else if sub := derivedTable(val); sub != nil {
				q.sqlFrom = val
				base = sub.Tables
				q.Filters = append(q.Filters, sub.Filters...)
				q.Rules = append(q.Rules, sub.Rules...)
			}
		case "Joins":
			s.joins(id, kv.Value, q)
		case "SelectWhere":
			k, options := s.builder(id, kv.Value)
			ast.Inspect(options, func(n ast.Node) bool {
				if v, ok := n.(*ast.KeyValueExpr); ok {
					switch ident(v.Key) {
					case "SelectRows":
						q.Columns = s.projection(k, v.Value)
					case "OrderBy":
						q.Order = lit(v.Value)
					}
				}
				return true
			})
		}
	}
	if len(base) == 0 {
		return nil
	}
	q.Tables = append(base, q.Tables...)
	q.evidence(s.methods[id], obj, "组装查询")
	if id == s.ids[a.from] {
		q.conditionsAt(s.flowBuilder, id, a.to.src.unit, obj)
	} else {
		q.addConditions(s.flowBuilder, id, a.to.src.unit)
	}
	return q
}
func (s *sqlTrace) projection(id int, v ast.Expr) []string {
	if c, ok := v.(*ast.CallExpr); ok && len(c.Args) == 2 && lit(c.Args[1]) == "," {
		v = c.Args[0]
	}
	id, v = s.builder(id, v)
	if obj, ok := v.(*ast.CompositeLit); ok {
		var cols []string
		for _, e := range obj.Elts {
			if x := lit(e); x != "" {
				cols = append(cols, x)
			}
		}
		return cols
	}
	if text := s.expr(id, v, 0); text != "" {
		return strings.Split(text, ",")
	}
	return nil
}
func (s *sqlTrace) mapConditions(q *DatabaseQuery, a arc) {
	c := s.call(a)
	if c == nil || len(c.Args) == 0 {
		return
	}
	id, v := s.builder(s.ids[a.from], c.Args[len(c.Args)-1])
	obj, ok := bare(v).(*ast.CompositeLit)
	if !ok {
		return
	}
	m := s.methods[id]
	for _, e := range obj.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok || ident(kv.Key) != "Params" || ident(kv.Value) == "" {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			if n == nil || n.Pos() >= obj.Pos() {
				return false
			}
			if a, ok := n.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 {
				if x, ok := a.Lhs[0].(*ast.IndexExpr); ok && ident(x.X) == ident(kv.Value) && lit(x.Index) != "" {
					q.Filters = append(q.Filters, lit(x.Index)+" · 按条件传入 "+m.src.text(a.Rhs[0]))
					q.evidence(m, a, "筛选参数")
				}
			}
			return true
		})
	}
}

func derivedTable(text string) *DatabaseQuery {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "(") {
		return nil
	}
	end := strings.LastIndex(text, ")")
	if end < 1 || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(text[1:end])), "select ") {
		return nil
	}
	return parsedCallerSQL(text[1:end])
}

func (s *sqlTrace) derivedQuery(a arc) *DatabaseQuery {
	call := s.call(a)
	if call == nil || len(call.Args) == 0 {
		return nil
	}
	name := ident(call.Args[len(call.Args)-1])
	if name == "" {
		return nil
	}
	var q *DatabaseQuery
	sc := s.scope(s.ids[a.from])
	ast.Inspect(a.from.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= call.Pos() {
			return false
		}
		v, ok := n.(*ast.AssignStmt)
		if !ok || len(v.Lhs) != 1 || len(v.Rhs) != 1 {
			return true
		}
		sel, ok := v.Lhs[0].(*ast.SelectorExpr)
		if !ok || ident(sel.X) != name {
			return true
		}
		switch sel.Sel.Name {
		case "tableName":
			source := sc.value(v.Rhs[0], 0)
			q = derivedTable(source)
			if q != nil {
				q.sqlFrom = source
				q.evidence(a.from, v, "构造派生表")
			}
		case "SelectRows":
			if q != nil {
				if columns := sc.value(v.Rhs[0], 0); columns != "" {
					q.Columns = strings.Split(columns, ",")
				}
			}
		}
		return true
	})
	return q
}

func (s *sqlTrace) inlineOptions(m *method, call *ast.CallExpr, bound string) *DatabaseQuery {
	if call == nil {
		return nil
	}
	sc := s.scope(s.ids[m])
	if bound != "" {
		sc.fieldsByName = map[string]string{"table": bound}
	}
	for _, arg := range call.Args {
		obj, ok := bare(arg).(*ast.CompositeLit)
		if !ok {
			continue
		}
		q := &DatabaseQuery{}
		for _, e := range obj.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			switch ident(kv.Key) {
			case "tableName":
				if hit := infraTableName.FindStringSubmatch(sc.value(kv.Value, 0)); hit != nil {
					q.Tables = []string{hit[1]}
				}
			case "SelectRows":
				if cols := sc.value(kv.Value, 0); cols != "" {
					q.Columns = strings.Split(cols, ",")
				}
			}
		}
		if len(q.Tables) > 0 {
			q.conditionsAt(s.flowBuilder, s.ids[m], m.src.unit, obj)
			q.evidence(m, obj, "查询参数")
			return q
		}
	}
	return nil
}

func (b *flowBuilder) boundTable(edge CallEdge) string {
	m := b.methods[edge.To]
	if m.decl.Recv == nil {
		return ""
	}
	for _, dep := range b.graph.Framework {
		if dep.Kind == "数据库" && !dep.Candidate && dep.Function == edge.From && dep.pos == edge.pos {
			return strings.Trim(modelTable(m.src.unit, dep.constructor, ident(m.decl.Recv.List[0].Type)), "`")
		}
	}
	return ""
}

// Recover one iteration of a repeated SELECT builder. Never concatenate
// unrelated builders or treat UNION separators as independent queries.
func assembledSQL(m *method, end *ast.CallExpr, name string, sc sqlScope) string {
	var buf strings.Builder
	sc.resolveCall = func(*ast.CallExpr) string { return "" }
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= end.Pos() || buf.Len() > 1<<20 {
			return false
		}
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || ident(sel.X) != name {
			return true
		}
		if sel.Sel.Name == "Reset" {
			buf.Reset()
		}
		if sel.Sel.Name == "WriteString" && len(c.Args) == 1 {
			v := sc.value(c.Args[0], 0)
			if v == "" {
				v = sqlUnknown
			}
			buf.WriteString(v)
		}
		return false
	})
	text := strings.TrimSpace(buf.String())
	if strings.HasPrefix(strings.ToUpper(text), "UNION ALL ") {
		text = strings.TrimSpace(text[len("UNION ALL "):])
	}
	if strings.HasPrefix(text, "(") && strings.HasSuffix(text, ")") {
		text = text[1 : len(text)-1]
	}
	return text
}
