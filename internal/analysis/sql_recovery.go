package analysis

import (
	"go/ast"
	"go/token"
	"maps"
	"slices"
	"strings"
)

// Only explore builders on the selected argument path. Local bindings and
// alternative receivers belong to this call, not to the shared client.
type sqlFrame struct {
	*sqlTrace
	id     int
	sc     sqlScope
	depth  int
	guard  string
	choice token.Pos
	omit   bool
}

func (s *sqlTrace) frame(id int) sqlFrame {
	sc := s.scope(id)
	sc.lists = map[string][]string{}
	return sqlFrame{sqlTrace: s, id: id, sc: sc}
}
func (f sqlFrame) clone() sqlFrame {
	f.sc.locals = maps.Clone(f.sc.locals)
	f.sc.lists = maps.Clone(f.sc.lists)
	return f
}
func (f sqlFrame) child(c *ast.CallExpr) (sqlFrame, bool) {
	edges := f.calls[f.id][c.Lparen]
	if len(edges) != 1 || edges[0].RPC != "" || f.depth >= 5 {
		return sqlFrame{}, false
	}
	dst := edges[0].To
	if f.methods[dst].decl.Body == nil {
		return sqlFrame{}, false
	}
	child := f.frame(dst)
	child.depth = f.depth + 1
	child.choice, child.omit = f.choice, f.omit
	return child, true
}
func (f sqlFrame) bind(c *ast.CallExpr, child sqlFrame) {
	for i, v := range c.Args {
		key := sqlParameter(child.methods[child.id], i)
		if key == "" {
			continue
		}
		switch a := bare(v).(type) {
		case *ast.BasicLit, *ast.Ident, *ast.SelectorExpr:
			child.sc.locals[key] = f.sc.value(a, 0)
		}
	}
}
func (f sqlFrame) value(x ast.Expr) string {
	sc := f.sc
	sc.resolveCall = func(c *ast.CallExpr) string { return f.result(c, 0) }
	return sc.value(x, 0)
}
func (f sqlFrame) result(c *ast.CallExpr, slot int) string {
	if f.depth >= 5 {
		return ""
	}
	if id, ok := c.Fun.(*ast.Ident); ok && slot == 0 {
		_, expr := (redisScope{m: f.methods[f.id]}).resolve(id)
		if fn, ok := expr.(*ast.FuncLit); ok && fn.Type.Results != nil && len(fn.Body.List) > 0 {
			body := fn.Body.List
			if ret, ok := body[len(body)-1].(*ast.ReturnStmt); ok && len(ret.Results) > 0 {
				local := f.clone()
				local.depth++
				i := 0
				for _, param := range fn.Type.Params.List {
					for _, name := range param.Names {
						if i < len(c.Args) {
							local.sc.locals[name.Name] = f.value(c.Args[i])
							local.sc.lists[name.Name] = f.list(c.Args[i])
						}
						i++
					}
				}
				local.apply(body[:len(body)-1], ret.Pos())
				return local.value(ret.Results[0])
			}
		}
	}
	if len(c.Args) == 2 && shortName(c.Fun) == "Join" {
		if items := f.list(c.Args[0]); len(items) > 0 {
			return strings.Join(items, lit(c.Args[1]))
		}
	}
	if shortName(c.Fun) == "Repeat" && len(c.Args) > 0 && strings.Contains(lit(c.Args[0]), "?") {
		return "?"
	}
	if shortName(c.Fun) == "Replace" && len(c.Args) == 4 && f.methods[f.id].src.text(c.Args[3]) == "1" {
		return strings.Replace(f.value(c.Args[0]), lit(c.Args[1]), lit(c.Args[2]), 1)
	}
	if shortName(c.Fun) == "In" && len(c.Args) > 0 && slot == 0 {
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && strings.HasSuffix(f.methods[f.id].src.imports[ident(sel.X)], "/sqlx") {
			return f.value(c.Args[0])
		}
	}
	sub, ok := f.child(c)
	if !ok {
		return ""
	}
	fn := f.methods[sub.id]
	typ := fn.decl.Type.Results
	if typ == nil {
		return ""
	}
	k := slot
	for _, v := range typ.List {
		if k < max(1, len(v.Names)) {
			if ident(v.Type) != "string" {
				return ""
			}
			break
		}
		k -= max(1, len(v.Names))
	}
	body := fn.decl.Body.List
	if len(body) == 0 {
		return ""
	}
	f.bind(c, sub)
	ret, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || slot >= len(ret.Results) {
		return ""
	}
	for _, stmt := range body[:len(body)-1] {
		if v, ok := stmt.(*ast.IfStmt); ok && v.Pos() == sub.choice {
			if sub.omit {
				continue
			}
			if len(v.Body.List) > 0 {
				if early, ok := v.Body.List[len(v.Body.List)-1].(*ast.ReturnStmt); ok && len(early.Results) > slot {
					sub.apply(v.Body.List, early.Pos())
					return sub.value(early.Results[slot])
				}
			}
		}
		sub.apply([]ast.Stmt{stmt}, ret.Pos())
	}
	return sub.value(ret.Results[slot])
}
func (f sqlFrame) list(x ast.Expr) []string {
	if name := ident(x); name != "" {
		if items, ok := f.sc.lists[name]; ok {
			return items
		}
		x = f.sc.u.globals[name].expr
	}
	if obj, ok := bare(x).(*ast.CompositeLit); ok {
		var cols []string
		for _, v := range obj.Elts {
			if t := f.sc.value(v, 0); t != "" {
				cols = append(cols, t)
			}
		}
		return cols
	}
	return nil
}
func (f sqlFrame) assign(lhs ast.Expr, rhs ast.Expr, slot int, add bool) {
	key := ident(lhs)
	if key == "" || key == "_" {
		return
	}
	var val string
	if c, ok := rhs.(*ast.CallExpr); ok && shortName(c.Fun) == "append" && len(c.Args) > 1 {
		items := slices.Clone(f.list(c.Args[0]))
		for _, v := range c.Args[1:] {
			if c.Ellipsis.IsValid() {
				items = append(items, f.list(v)...)
				if len(items) > 256 {
					items = items[:256]
				}
				continue
			}
			if item := f.value(v); item != "" && len(items) < 256 {
				items = append(items, item)
			}
		}
		f.sc.lists[key] = items
		return
	}
	if obj, ok := bare(rhs).(*ast.CompositeLit); ok {
		if _, ok := obj.Type.(*ast.ArrayType); ok {
			f.sc.lists[key] = f.list(obj)
		}
	}
	if slot > 0 {
		if c, ok := rhs.(*ast.CallExpr); ok {
			val = f.result(c, slot)
		}
	} else {
		val = f.value(rhs)
	}
	if add {
		if val == "" {
			val = sqlUnknown
		}
		val = f.sc.locals[key] + val
	}
	if len(val) > 1<<18 {
		val = sqlUnknown
	}
	f.sc.locals[key] = val
}
func (f sqlFrame) step(stmt ast.Stmt) {
	switch a := stmt.(type) {
	case *ast.AssignStmt:
		for i, l := range a.Lhs {
			if len(a.Lhs) == len(a.Rhs) {
				f.assign(l, a.Rhs[i], 0, a.Tok == token.ADD_ASSIGN)
			} else if len(a.Rhs) == 1 {
				f.assign(l, a.Rhs[0], i, false)
			}
		}
	case *ast.DeclStmt:
		if g, ok := a.Decl.(*ast.GenDecl); ok {
			for _, v := range g.Specs {
				if x, ok := v.(*ast.ValueSpec); ok {
					for i, n := range x.Names {
						if i < len(x.Values) {
							f.assign(n, x.Values[i], 0, false)
						}
					}
				}
			}
		}
	case *ast.ExprStmt:
		// A local closure may append a supplied predicate to a captured list.
		if c, ok := a.X.(*ast.CallExpr); ok && len(c.Args) > 0 {
			if id, ok := c.Fun.(*ast.Ident); ok {
				_, expr := (redisScope{m: f.methods[f.id]}).resolve(id)
				if fn, ok := expr.(*ast.FuncLit); ok && len(fn.Type.Params.List) > 0 && len(fn.Type.Params.List[0].Names) > 0 {
					local := f.clone()
					local.sc.locals[fn.Type.Params.List[0].Names[0].Name] = f.value(c.Args[0])
					local.sc.lists = f.sc.lists
					for _, stmt := range fn.Body.List {
						if _, ok := stmt.(*ast.AssignStmt); ok {
							local.step(stmt)
						}
					}
				}
			}
		}
	}
}
func (f sqlFrame) apply(stmts []ast.Stmt, until token.Pos) {
	for _, stmt := range stmts {
		if stmt.Pos() >= until {
			break
		}
		switch v := stmt.(type) {
		case *ast.IfStmt:
			// Collect possible additive predicates, never combine two exclusive arms.
			if v.Else == nil {
				before := maps.Clone(f.sc.locals)
				priorLists := maps.Clone(f.sc.lists)
				f.apply(v.Body.List, until)
				for k, old := range priorLists {
					if values := f.sc.lists[k]; len(values) > len(old) {
						for i := len(old); i < len(values); i++ {
							values[i] = "[" + values[i] + "]"
						}
					}
				}
				for k, prev := range before {
					now := f.sc.locals[k]
					if prev != "" && strings.HasPrefix(now, prev) && len(now) > len(prev) {
						more := now[len(prev):]
						if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(more)), "AND ") || strings.HasPrefix(strings.ToUpper(strings.TrimSpace(more)), "OR ") {
							f.sc.locals[k] = prev + " [" + strings.TrimSpace(more) + "]"
						}
					}
				}
			}
		case *ast.RangeStmt:
			obj, ok := v.X.(*ast.CompositeLit)
			if !ok {
				continue
			}
			arr, ok := obj.Type.(*ast.ArrayType)
			if !ok {
				continue
			}
			st, ok := arr.Elt.(*ast.StructType)
			if !ok {
				continue
			}
			var fields []string
			for _, field := range st.Fields.List {
				for _, n := range field.Names {
					fields = append(fields, n.Name)
				}
			}
			for i, item := range obj.Elts {
				row, ok := item.(*ast.CompositeLit)
				if !ok || i > 128 {
					break
				}
				for j, e := range row.Elts {
					if j < len(fields) {
						f.sc.locals[ident(v.Value)+"."+fields[j]] = lit(e)
					}
				}
				f.apply(v.Body.List, until)
			}
		default:
			f.step(stmt)
		}
	}
}
func (s *sqlTrace) recoverSQL(tail []arc, slot int) *DatabaseQuery {
	end := tail[len(tail)-1]
	call := s.call(end)
	if call == nil || slot >= len(call.Args) {
		return nil
	}
	f := s.frame(s.ids[end.from])
	arg := call.Args[slot]
	if len(tail) > 1 {
		parent := tail[len(tail)-2]
		up := s.frame(s.ids[parent.from])
		if len(tail) > 2 {
			upstream := tail[len(tail)-3]
			if c := s.call(upstream); c != nil {
				s.frame(s.ids[upstream.from]).bind(c, up)
			}
		}
		if c := s.call(parent); c != nil {
			up.bind(c, f)
			if q := up.aliasedJoin(c, f); q != nil {
				if len(tail) > 2 {
					f.predicates(q, tail[len(tail)-3], parent.from.src.unit)
				}
				return q
			}
		}
	}
	if q := f.optionsQuery(arg, tail); q != nil {
		return q
	}
	return f.variants(arg, call, tail)
}
