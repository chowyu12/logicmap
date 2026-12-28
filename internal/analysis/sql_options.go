package analysis

import (
	"fmt"
	"go/ast"
	"slices"
	"strings"
)

// Resolve a projection built by a helper which ranges over tagged fields
// and prefixes each selected column with an alias.
func (f sqlFrame) projectionText(x ast.Expr) string {
	if b, ok := x.(*ast.BinaryExpr); ok {
		l, r := f.projectionText(b.X), f.projectionText(b.Y)
		if l == "" || r == "" {
			return ""
		}
		return l + r
	}
	c, ok := x.(*ast.CallExpr)
	if !ok {
		return f.value(x)
	}
	sub, ok := f.child(c)
	if !ok || len(c.Args) != 3 {
		return f.value(x)
	}
	fn := f.methods[sub.id]
	var loops bool
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if loop, ok := n.(*ast.RangeStmt); ok && ident(loop.X) == sqlParameter(fn, 1) {
			loops = true
		}
		return true
	})
	if !loops || !strings.Contains(strings.ToLower(fn.src.text(fn.decl.Body)), " as ") {
		return ""
	}
	alias, prefix := f.value(c.Args[0]), f.value(c.Args[2])
	if alias == "" {
		return ""
	}
	var fields []string
	decl := f.sc.u.globals[ident(c.Args[1])].expr
	if init, ok := decl.(*ast.CallExpr); ok && len(init.Args) > 0 && strings.Contains(strings.ToLower(shortName(init.Fun)), "field") {
		if obj, ok := bare(init.Args[0]).(*ast.CompositeLit); ok {
			fields = f.sc.columns[ident(obj.Type)]
		}
	}
	if len(fields) == 0 {
		fields = f.list(c.Args[1])
	}
	var out []string
	for _, field := range fields {
		out = append(out, alias+"."+field+" AS "+prefix+strings.Trim(field, "`"))
	}
	return strings.Join(out, ", ")
}
func (f sqlFrame) aliasedJoin(call *ast.CallExpr, dst sqlFrame) *DatabaseQuery {
	fn := f.methods[f.id]
	body := f.methods[dst.id]
	if !strings.Contains(body.src.text(body.decl.Body), ".BaseTable") {
		return nil
	}
	q := &DatabaseQuery{}
	var spec string
	for i, arg := range call.Args {
		name := sqlParameter(body, i)
		if name == "" || !strings.Contains(body.src.text(body.decl.Body), name+".BaseTable") {
			continue
		}
		spec = ident(arg)
		_, x := f.builder(f.id, arg)
		obj, ok := bare(x).(*ast.CompositeLit)
		if !ok {
			continue
		}
		for _, e := range obj.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			switch ident(kv.Key) {
			case "BaseTable":
				v := f.value(kv.Value)
				if hit := infraTableName.FindStringSubmatch(strings.ReplaceAll(v, "`", "")); hit != nil {
					q.sqlFrom = v
					q.Tables = []string{hit[1]}
					q.evidence(fn, kv, "调用方传入主表")
				}
			case "Joins":
				f.joinItems(q, kv.Value, false)
			}
		}
	}
	if q.sqlFrom == "" {
		return nil
	}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= call.Pos() {
			return false
		}
		a, ok := n.(*ast.AssignStmt)
		if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
			return true
		}
		if sel, ok := a.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "Joins" && ident(sel.X) == spec {
			f.joinItems(q, a.Rhs[0], true)
		}
		if v := f.projectionText(a.Rhs[0]); strings.Contains(strings.ToUpper(v), " AS ") && strings.Contains(v, ",") {
			q.Columns = strings.Split(v, ",")
			q.evidence(fn, a, "投影列")
		}
		return false
	})
	return q
}
func (f sqlFrame) joinItems(q *DatabaseQuery, x ast.Expr, optional bool) {
	ast.Inspect(x, func(n ast.Node) bool {
		obj, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		var table, on, kind string
		for _, e := range obj.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				switch ident(kv.Key) {
				case "Table":
					table = f.value(kv.Value)
				case "On":
					on = f.value(kv.Value)
				case "Type":
					kind = strings.ToUpper(f.value(kv.Value))
				}
			}
		}
		if table == "" {
			return true
		}
		if hit := infraTableName.FindStringSubmatch(strings.ReplaceAll(table, "`", "")); hit != nil {
			if !slices.Contains(q.Tables, hit[1]) {
				q.Tables = append(q.Tables, hit[1])
			}
			if kind == "" {
				kind = "{{JOIN 类型}}"
			}
			if on == "" {
				on = sqlUnknown
			}
			q.sqlJoins = append(q.sqlJoins, kind+" "+table+" ON "+on)
			label := "关联条件 · "
			if optional {
				label = "可选关联 · "
			}
			q.Rules = append(q.Rules, label+table+" ON "+on)
		}
		return false
	})
}
func (f sqlFrame) optionsQuery(arg ast.Expr, tail []arc) *DatabaseQuery {
	id, ok := bare(arg).(*ast.Ident)
	if !ok {
		return nil
	}
	fn := f.methods[f.id]
	c, slot := infraResult(fn, id)
	if c == nil || slot != 0 || len(c.Args) != 2 {
		return nil
	}
	child, ok := f.child(c)
	if !ok {
		return nil
	}
	gen := f.methods[child.id]
	bound := false
	ast.Inspect(gen.decl.Body, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && ident(a.Rhs[0]) == sqlParameter(gen, 0) {
			if sel, ok := a.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "tableName" && ident(sel.X) == sqlParameter(gen, 1) {
				bound = true
			}
		}
		return true
	})
	if !bound {
		return nil
	}
	opts, ok := bare(c.Args[1]).(*ast.CompositeLit)
	if !ok {
		return nil
	}
	q := &DatabaseQuery{}
	tables := []string{f.value(c.Args[0])}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() > c.Pos() || n.End() < c.End() {
			return false
		}
		if r, ok := n.(*ast.RangeStmt); ok && ident(r.Value) != "" && ident(r.Value) == ident(c.Args[0]) {
			tables = f.list(r.X)
		}
		return true
	})
	for _, name := range tables {
		if hit := infraTableName.FindStringSubmatch(name); hit != nil {
			q.Tables = append(q.Tables, hit[1])
		}
	}
	if len(q.Tables) == 0 {
		return nil
	}
	q.evidence(fn, c, "传入查询表和选项")
	// Preserve only the argument proven to reach the builder's table slot.
	if len(tail) > 1 && len(q.Tables) == 1 && ident(c.Args[0]) != "" {
		if site := f.call(tail[len(tail)-2]); site != nil {
			for j, x := range site.Args {
				if arg, ok := x.(*ast.Ident); ok && sqlParameter(fn, j) == ident(c.Args[0]) {
					q.tableArg = arg.Name
					q.tablePos = j + 1
				}
			}
		}
	}
	var suffix string
	for _, e := range opts.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		switch ident(kv.Key) {
		case "SelectRows":
			q.Columns = f.projection(f.id, kv.Value)
		case "OrderBy":
			q.Order = f.value(kv.Value)
		case "Size":
			if size, ok := kv.Value.(*ast.BasicLit); ok {
				q.Pagination = size.Value
			}
		case "GroupBy":
			if group := f.list(kv.Value); len(group) > 0 {
				suffix = " GROUP BY " + strings.Join(group, ", ")
			}
		case "Condition":
			if len(tail) > 1 {
				up := tail[len(tail)-2]
				if caller := f.call(up); caller != nil {
					for j, x := range caller.Args {
						if ident(kv.Value) != "" && ident(kv.Value) == sqlParameter(fn, j) {
							f.frame(f.ids[up.from]).fields(q, x, gen.src.unit, 0)
						}
					}
				}
			}
		}
	}
	if q.Order != "" {
		suffix += " ORDER BY " + q.Order
	}
	if q.Pagination != "" {
		suffix += " LIMIT " + q.Pagination
	}
	var statements []string
	for _, t := range q.Tables {
		tmp := *q
		tmp.Tables = []string{t}
		tmp.Pagination = ""
		tmp.Order = ""
		queryTemplate(&tmp)
		statements = append(statements, tmp.SQL+suffix)
		if len(q.Tables) > 1 {
			q.Branches = append(q.Branches, SQLBranch{Guard: "循环逐表查询", Tables: tmp.Tables, SQL: tmp.SQL + suffix, Columns: tmp.Columns, Filters: tmp.Filters})
		}
	}
	q.SQL = strings.Join(statements, ";\n")
	q.SQLKind = "结构重建 · 按调用参数选表"
	if len(tables) > 1 {
		q.Rules = append(q.Rules, "循环逐表查询")
	}
	return q
}

// Follow only arguments of the current invocation. A helper shared by
// multiple routes can receive a different predicate list at each site.
func (f sqlFrame) predicates(q *DatabaseQuery, caller arc, model *unit) {
	c := f.call(caller)
	if c == nil {
		return
	}
	src := f.frame(f.ids[caller.from])
	for _, arg := range c.Args {
		if x, ok := arg.(*ast.Ident); ok {
			if call, index := infraResult(caller.from, x); call != nil && index == 0 {
				arg = call
			} else if _, init := infraScope(f.resolver, caller.from).resolve(x); init != nil {
				arg = init
			}
		}
		src.fields(q, arg, model, 0)
	}
}
func (f sqlFrame) fields(q *DatabaseQuery, root ast.Node, u *unit, depth int) {
	if depth > 3 || root == nil {
		return
	}
	m := f.methods[f.id]
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if child, ok := f.child(x); ok {
				helper := f.methods[child.id]
				if helper.decl.Type.Results != nil {
					typ := helper.src.text(helper.decl.Type.Results)
					if strings.Contains(typ, "Condition") || strings.Contains(typ, "Query") || strings.Contains(typ, "Where") || strings.Contains(typ, "Filter") || depth == 0 {
						child.fields(q, helper.decl.Body, u, depth+1)
					}
				}
			}
		case *ast.CompositeLit:
			var field, op, value string
			for _, e := range x.Elts {
				kv, ok := e.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				switch ident(kv.Key) {
				case "FieldName", "Column":
					field = lit(kv.Value)
				case "Operator":
					op = lit(kv.Value)
					if op == "" {
						op = constantString(u, shortName(kv.Value))
					}
				case "Value":
					value = m.src.text(kv.Value)
				}
			}
			if field != "" && value != "" {
				cmp := map[string]string{"=": "等于", "<>": "不等于", "!=": "不等于", "<": "小于", "<=": "小于等于", ">": "大于", ">=": "大于等于", "in": "属于", "like": "模糊匹配"}[strings.ToLower(strings.TrimSpace(op))]
				if cmp == "" {
					cmp = "按条件传入 "
				}
				filter := field + " · " + cmp + value
				if !slices.Contains(q.Filters, filter) {
					q.Filters = append(q.Filters, filter)
					q.evidence(m, x, "候选筛选条件")
					if q.filterGuard == nil {
						q.filterGuard = make(map[string]string)
					}
					at := fmt.Sprintf("%s:%d", m.src.path, m.src.line(x))
					if when := predicateGuard(m, x); when != "" {
						at = when + " · " + at
					}
					q.filterGuard[filter] = at
				}
				return false
			}
		}
		return true
	})
}
