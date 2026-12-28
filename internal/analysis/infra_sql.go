package analysis

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

// Keep generated model bindings on the path that selected the client. A
// method can be shared by two ServiceContext fields on different instances.
func (b *flowFrame) bindInstance(q *DatabaseQuery) {
	if q.Instance != "" {
		return
	}
	for i := len(b.stack) - 2; i >= 0; i-- {
		from, to := b.stack[i], b.stack[i+1]
		if b.methods[from].src.repo != b.methods[to].src.repo {
			break
		}
		match := b.infraEdge(from, to, "数据库")
		if match != nil {
			q.Instance = match.Instance
			q.Evidence = append(slices.Clone(q.Evidence), match.Init)
			return
		}
	}
}

var infraTableName = regexp.MustCompile("(?i)^[\x60]?([a-z_][a-z0-9_.$]*)[\x60]?(?:\\s+(?:as\\s+)?[a-z_][a-z0-9_]*)?$")
var infraUpdate = regexp.MustCompile("(?i)^update\\s+[`]?([a-z_][a-z0-9_.$]*)[`]?\\s+set\\s+[`]?\\?[`]?\\s*=")

type infraSQL struct {
	*flowBuilder
	cache map[*unit]*dbBindings
}

func (s infraSQL) scope(id int) sqlScope {
	m := s.methods[id]
	u := m.src.unit
	if s.cache[u] == nil {
		s.cache[u] = bindings(u)
	}
	sc := sqlScope{dbBindings: s.cache[u], u: u, locals: map[string]string{}}
	if recv := m.decl.Recv; recv != nil && len(recv.List[0].Names) > 0 {
		sc.recv = recv.List[0].Names[0].Name
		sc.fieldsByName = sc.fields[ident(recv.List[0].Type)]
	}
	return sc
}

// Follow the first result of a SQL builder, including (sql, args, err).
// TableName is resolved from its actual receiver, never from the model name.
func (s infraSQL) expr(id int, e ast.Expr, depth int) string {
	if depth > 12 || e == nil {
		return ""
	}
	m := s.methods[id]
	next := func(x ast.Expr) string { return s.expr(id, x, depth+1) }
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		if call, slot := infraResult(m, x); call != nil && slot == 0 {
			return next(call)
		}
		_, v := infraScope(s.resolver, m).resolve(x)
		if v != nil && v.Pos() < x.Pos() {
			return next(v)
		}
	case *ast.BasicLit:
		return lit(x)
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			a, b := next(x.X), next(x.Y)
			if a != "" && b != "" && len(a)+len(b) < 65536 {
				return a + b
			}
		}
	case *ast.SelectorExpr:
		if v := s.scope(id).value(x, 0); v != "" {
			return v
		}
		return s.receiverTable(id, x, depth)
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && m.src.imports[ident(sel.X)] == "fmt" && sel.Sel.Name == "Sprintf" && len(x.Args) > 0 {
			format := lit(x.Args[0])
			for _, arg := range x.Args[1:] {
				i := strings.Index(format, "%")
				if i < 0 || i+1 >= len(format) || !strings.ContainsRune("svd", rune(format[i+1])) {
					return ""
				}
				v := next(arg)
				if v == "" {
					v = "?"
				}
				if len(format)+len(v) > 65536 {
					return ""
				}
				format = format[:i] + v + format[i+2:]
			}
			return format
		}
		edges := s.calls[id][x.Lparen]
		if len(edges) != 1 || edges[0].RPC != "" {
			return ""
		}
		target := edges[0].To
		body := s.methods[target].decl.Body.List
		if len(body) == 0 {
			return ""
		}
		if ret, ok := body[len(body)-1].(*ast.ReturnStmt); ok && len(ret.Results) > 0 {
			if shortName(x.Fun) == "TableName" && len(body) == 1 {
				return s.scope(target).value(ret.Results[0], 0)
			}
			if len(ret.Results) > 1 {
				return s.expr(target, ret.Results[0], depth+1)
			}
		}
	}
	return ""
}

func (s infraSQL) join(id int, c *ast.CallExpr) *DatabaseQuery {
	edges := s.calls[id][c.Lparen]
	if len(edges) != 1 || len(c.Args) != 3 {
		return nil
	}
	helper := s.methods[edges[0].To]
	body := helper.src.text(helper.decl.Body)
	if !strings.Contains(body, ".BaseTable") || !strings.Contains(body, ".Joins") || !strings.Contains(body, ".Select(") {
		return nil
	}
	m := s.methods[id]
	arg := c.Args[2]
	if _, ok := arg.(*ast.Ident); ok {
		_, arg = infraScope(s.resolver, m).resolve(arg)
	}
	obj, ok := bare(arg).(*ast.CompositeLit)
	if !ok || shortName(obj.Type) != "JoinSelectFromWhere" {
		return nil
	}
	q := &DatabaseQuery{}
	var base []string
	for _, elt := range obj.Elts {
		kv, ok := elt.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		switch ident(kv.Key) {
		case "BaseTable":
			if hit := infraTableName.FindStringSubmatch(strings.TrimSpace(s.expr(id, kv.Value, 0))); hit != nil {
				base = []string{hit[1]}
			} else {
				base = s.tableArgs(id, kv.Value, q)
				if len(base) > 0 {

					q.Rules = append(q.Rules, "调用方按分支传入表名，候选主表分别查询")
				}
			}
		case "Joins":
			s.joins(id, kv.Value, q)
		}
	}
	if len(base) == 0 {
		return nil
	}
	q.Alternatives = len(base) > 1 && len(q.Tables) == 0
	q.Tables = append(base, q.Tables...)
	q.evidence(m, obj, "组装关联表")
	q.evidence(helper, helper.decl, "执行关联查询")
	q.addConditions(s.flowBuilder, id, helper.src.unit)
	return q
}

func (s infraSQL) discover(id int, mark func(int)) {
	m := s.methods[id]
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		site := dbSite{id, c.Lparen}
		if s.queries[site] != nil {
			return true
		}
		var q *DatabaseQuery
		switch shortName(c.Fun) {
		case "JoinQueryList":
			q = s.join(id, c)
		case "Select", "Get":
			if len(c.Args) < 3 {
				return true
			}
			for _, d := range s.graph.Framework {
				if d.Function == id && d.pos == c.Lparen && d.Kind == "数据库" && !d.Candidate {
					sql := s.expr(id, c.Args[2], 0)
					if q = literalQuery(sql); q != nil {
						q.Rules = append(q.Rules, "查询由辅助函数拼接，动态条件需核实")
						q.evidence(m, c, "执行拼接查询")
					}
					break
				}
			}
		}
		if q != nil {
			q.response(s.graph.API)
			s.queries[site] = q
			mark(id)
		}
		return true
	})
}

// A generated receiver can represent multiple physical tables. Select only
// the literal returned by the factory used for this particular injection.
func modelTable(u *unit, ctor, recv string) string {
	fns := u.funcs["."+ctor]
	if ctor == "" || len(fns) != 1 {
		return ""
	}
	body := fns[0].decl.Body.List
	if len(body) == 0 {
		return ""
	}
	ret, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return ""
	}
	obj, ok := bare(ret.Results[0]).(*ast.CompositeLit)
	if !ok || ident(obj.Type) != recv {
		return ""
	}
	for _, e := range obj.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok && ident(kv.Key) == "table" {
			if name := lit(kv.Value); infraTableName.MatchString(name) {
				return name
			}
		}
	}
	return ""
}

func (s infraSQL) modelSites(mark func(int)) {
	for _, dep := range s.graph.Framework {
		if dep.Kind != "数据库" || dep.Candidate || dep.Operation == "ExecInTx" || dep.Operation == "TableName" {
			continue
		}
		site := dbSite{dep.Function, dep.pos}
		edges := s.calls[dep.Function][dep.pos]
		if len(edges) != 1 || s.queries[site] != nil {
			continue
		}
		id := edges[0].To
		m := s.methods[id]
		if m.decl.Recv == nil {
			continue
		}
		sc := s.scope(id)
		recv := ident(m.decl.Recv.List[0].Type)
		table := modelTable(m.src.unit, dep.constructor, recv)
		if table == "" {
			table = sc.fieldsByName["table"]
		}
		name := infraTableName.FindStringSubmatch(table)
		if name == nil {
			continue
		}
		d := &dbBindings{columns: sc.columns, fields: map[string]map[string]string{recv: {"table": table}}}
		var results []*DatabaseQuery
		scanStatements(m, d, nil, func(c *ast.CallExpr, statement string) {
			if s.queries[dbSite{id, c.Lparen}] != nil {
				return
			}
			var q *DatabaseQuery
			switch shortName(c.Fun) {
			case "Exec", "ExecContext":
				if hit := infraUpdate.FindStringSubmatch(statement); hit != nil && hit[1] == name[1] {
					q = &DatabaseQuery{Tables: []string{name[1]}, Operation: "更新", Rules: []string{"更新列由传入的映射决定，筛选条件运行时拼接"}}
				}
			case "Get", "Select":
				if !strings.HasPrefix(strings.ToLower(statement), "select ") {
					return
				}
				if candidate := literalQuery(statement); candidate != nil && slices.Contains(candidate.Tables, name[1]) {
					q = candidate
				}
				for _, join := range sqlJoin.FindAllStringSubmatch(statement, -1) {
					if q == nil && strings.Trim(join[1], "`") == name[1] {
						q = &DatabaseQuery{Tables: []string{name[1]}}
					}
				}
				if q != nil {
					q.Rules = append(q.Rules, "按注入模型的构造函数选表，查询分支与条件需核实")
				}
			}
			if q != nil {
				q.evidence(m, c, "模型执行 SQL")
				results = append(results, q)
			}
		}, nil)
		// A conditional count may end with a subquery, obscuring the simple
		// branch. Only accept a statement assigned to the actual query variable.
		if len(results) == 0 {
			body := m.decl.Body.List
			if len(body) > 0 {
				if ret, ok := body[len(body)-1].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
					if call, ok := ret.Results[0].(*ast.CallExpr); ok && len(s.calls[id][call.Lparen]) == 1 {
						fn := s.methods[s.calls[id][call.Lparen][0].To]
						if fn.src.unit == m.src.unit && fn.decl.Recv != nil && ident(fn.decl.Recv.List[0].Type) == recv {
							m = fn
						}
					}
				}
			}
		}
		if len(results) == 0 && strings.Contains(strings.ToUpper(m.src.text(m.decl.Body)), "COUNT(") {
			sc.fieldsByName = d.fields[recv]
			ast.Inspect(m.decl.Body, func(x ast.Node) bool {
				c, ok := x.(*ast.CallExpr)
				if !ok || shortName(c.Fun) != "Get" || len(c.Args) < 3 || ident(c.Args[2]) == "" {
					return true
				}
				ast.Inspect(m.decl.Body, func(n ast.Node) bool {
					a, ok := n.(*ast.AssignStmt)
					if !ok || a.End() > c.Pos() || len(a.Lhs) != len(a.Rhs) {
						return true
					}
					for j, lhs := range a.Lhs {
						if ident(lhs) != ident(c.Args[2]) {
							continue
						}
						raw := sc.value(a.Rhs[j], 0)
						if q := literalQuery(raw); q != nil && strings.HasPrefix(strings.ToUpper(raw), "SELECT COUNT(") && q.Tables[0] == name[1] {
							q.Rules = append(q.Rules, "按条件分支统计记录数，其他分支可能使用子查询")
							q.evidence(m, a, "统计分支")
							q.evidence(m, c, "执行统计")
							results = append(results, q)
						}
					}
					return true
				})
				return true
			})
		}
		if len(results) == 1 {
			q := results[0]
			if dep.guard != "" {
				alt := modelTable(m.src.unit, dep.alternate.constructor, recv)
				if hit := infraTableName.FindStringSubmatch(alt); hit != nil && hit[1] != name[1] {
					q.Tables = append(q.Tables, hit[1])
					q.Alternatives = len(q.Tables) == 2
					q.Rules = append(q.Rules, dep.guard+" 成立时使用 "+dep.alternate.key+" · "+hit[1]+"，否则使用 "+dep.Instance+" · "+name[1])
					q.Evidence = append(q.Evidence, dep.alternate.init)
				}
			}
			if q.Operation == "" {
				q.response(s.graph.API)
			}
			s.queries[site] = q
			mark(site.id)
		}
	}
}

// Return the defining call and result slot for a local multi-value assignment.
func infraResult(m *method, x *ast.Ident) (*ast.CallExpr, int) {
	var call *ast.CallExpr
	slot := 0
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= x.Pos() {
			return false
		}
		if block, ok := n.(*ast.BlockStmt); ok && block.End() < x.Pos() {
			return false
		}
		a, ok := n.(*ast.AssignStmt)
		if !ok || a.End() >= x.Pos() {
			return true
		}
		for j, lhs := range a.Lhs {
			if ident(lhs) != x.Name {
				continue
			}
			call = nil
			if len(a.Rhs) == 1 {
				call, _ = a.Rhs[0].(*ast.CallExpr)
				slot = j
			}
		}
		return true
	})
	return call, slot
}

func (s infraSQL) receiverTable(id int, sel *ast.SelectorExpr, depth int) string {
	m := s.methods[id]
	if m.decl.Recv == nil {
		return ""
	}
	recv := m.decl.Recv.List[0]
	if len(recv.Names) != 1 || ident(sel.X) != recv.Names[0].Name {
		return ""
	}
	var table string
	for j, ctor := range s.methods {
		if ctor.src.unit != m.src.unit || ctor.decl.Recv != nil || !strings.HasPrefix(ctor.decl.Name.Name, "New") {
			continue
		}
		body := ctor.decl.Body.List
		if len(body) == 0 {
			continue
		}
		ret, ok := body[len(body)-1].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			continue
		}
		obj, ok := bare(ret.Results[0]).(*ast.CompositeLit)
		if !ok || ident(obj.Type) != ident(recv.Type) {
			continue
		}
		for _, elt := range obj.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok && ident(kv.Key) == sel.Sel.Name {
				val := s.expr(j, kv.Value, depth+1)
				if val == "" || table != "" && val != table {
					return ""
				}
				table = val
			}
		}
	}
	return table
}

// Resolve a table parameter per reachable call site. Never choose one
// arbitrary literal when the same query helper serves several branches.
func (s infraSQL) tableArgs(id int, arg ast.Expr, q *DatabaseQuery) []string {
	m := s.methods[id]
	slot := 0
	for _, param := range m.decl.Type.Params.List {
		for _, name := range param.Names {
			if name.Name != ident(arg) {
				slot++
				continue
			}
			var tables []string
			for _, edge := range s.graph.Edges {
				if edge.To != id || edge.RPC != "" {
					continue
				}
				caller := s.methods[edge.From]
				ast.Inspect(caller.decl.Body, func(n ast.Node) bool {
					if n == nil || n.Pos() > edge.pos || n.End() < edge.pos {
						return false
					}
					c, ok := n.(*ast.CallExpr)
					if !ok || c.Lparen != edge.pos || len(c.Args) <= slot {
						return true
					}
					val := sqlArgument(caller, c.Args[slot])
					if hit := infraTableName.FindStringSubmatch(strings.TrimSpace(val)); hit != nil && !slices.Contains(tables, hit[1]) {
						tables = append(tables, hit[1])
						q.evidence(caller, c, "传入表名 · "+hit[1])
					}
					return false
				})
			}
			return tables
		}
	}
	return nil
}

func (s infraSQL) joins(id int, arg ast.Expr, q *DatabaseQuery) {
	// Join specs can be assembled by append or returned as one of several values.
	name, ok := arg.(*ast.Ident)
	if ok {
		if call, slot := infraResult(s.methods[id], name); call != nil && len(s.calls[id][call.Lparen]) == 1 {
			target := s.calls[id][call.Lparen][0].To
			body := s.methods[target].decl.Body.List
			if len(body) > 0 {
				if ret, ok := body[len(body)-1].(*ast.ReturnStmt); ok && len(ret.Results) > slot {
					id, arg = target, ret.Results[slot]
				}
			}
		}
	}
	visit := func(e ast.Expr) {
		ast.Inspect(e, func(n ast.Node) bool {
			if obj, ok := n.(*ast.CompositeLit); ok {
				var table, on, kind string
				for _, e := range obj.Elts {
					if kv, ok := e.(*ast.KeyValueExpr); ok {
						switch ident(kv.Key) {
						case "Table":
							table = strings.TrimSpace(s.expr(id, kv.Value, 0))
						case "On":
							on = s.expr(id, kv.Value, 0)
						case "Type":
							kind = strings.ToUpper(strings.TrimSpace(lit(kv.Value)))
						}
					}
				}
				if table != "" && on != "" {
					if kind == "" {
						kind = "{{JOIN 类型}}"
					} else if !strings.Contains(kind, "JOIN") {
						kind += " JOIN"
					}
					q.sqlJoins = append(q.sqlJoins, kind+" "+table+" ON "+on)
				}
			}
			item, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			if ident(item.Key) == "Table" {
				hit := infraTableName.FindStringSubmatch(strings.ReplaceAll(strings.TrimSpace(s.expr(id, item.Value, 0)), "`", ""))
				if hit != nil && strings.EqualFold(hit[1], "as") {
					hit = nil
				}
				if hit == nil {
					q.Rules = append(q.Rules, "关联表动态生成，未确认")
				} else if !slices.Contains(q.Tables, hit[1]) {
					q.Tables = append(q.Tables, hit[1])
					q.evidence(s.methods[id], item, "关联表 · "+hit[1])
				}
			}
			if ident(item.Key) == "On" && lit(item.Value) != "" {
				q.Rules = append(q.Rules, "关联条件 · "+lit(item.Value))
			}
			return false
		})
	}
	if v, ok := arg.(*ast.Ident); ok {
		ast.Inspect(s.methods[id].decl.Body, func(n ast.Node) bool {
			if n == nil || n.Pos() >= v.Pos() {
				return false
			}
			if _, ok := n.(*ast.FuncLit); ok {
				return false
			}
			a, ok := n.(*ast.AssignStmt)
			if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 || ident(a.Lhs[0]) != v.Name {
				return true
			}
			visit(a.Rhs[0])
			return false
		})
		q.Rules = append(q.Rules, "列出按条件组装的候选关联表，实际组合取决于请求")
	} else {
		visit(arg)
	}
}
