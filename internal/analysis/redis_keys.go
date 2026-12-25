package analysis

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// Keep resolution tied to the exact call expression, including the module
// version chosen by the workspace resolver. Never look up a helper by name alone.
type redisIndex struct {
	graph *flowBuilder
	ids   map[*method]int
	args  map[*method]map[token.Pos][]ast.Expr
}

func (idx *redisIndex) targets(m *method, pos token.Pos) []*method {
	i, ok := idx.ids[m]
	if !ok {
		return nil
	}
	var out []*method
	for _, e := range idx.graph.calls[i][pos] {
		out = append(out, idx.graph.methods[e.To])
	}
	return out
}
func (idx *redisIndex) arguments(a arc) []ast.Expr {
	if idx.args[a.from] == nil {
		calls := map[token.Pos][]ast.Expr{}
		ast.Inspect(a.from.decl.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				calls[c.Lparen] = c.Args
			}
			return true
		})
		idx.args[a.from] = calls
	}
	return idx.args[a.from][a.edge.pos]
}

type keyEval struct {
	http           bool
	configs        *redisConfigs
	refs           []ConfigRef
	field          string
	index          *redisIndex
	config, reason string
	helpers        []string
	conditional    bool
}

func (s redisScope) child(m *method, args []ast.Expr) redisScope {
	return redisScope{m: m, r: s.r, state: s.state, parent: &s, args: args, pending: s.pending}
}
func (s redisScope) helper(c *ast.CallExpr, d int) keyPattern {
	unknown := keyPattern{"", ""}
	if s.state == nil {
		return unknown
	}
	targets := s.state.index.targets(s.m, c.Lparen)
	if len(targets) != 1 {
		if len(targets) > 1 {
			s.state.reason = "封装函数存在多个实现"
		}
		return unknown
	}
	m := targets[0]
	if m.decl.Body == nil || m.decl.Type.Results == nil || m.decl.Type.Results.NumFields() != 1 || ident(m.decl.Type.Results.List[0].Type) != "string" {
		return unknown
	}
	for p := &s; p != nil; p = p.parent {
		if p.m == m {
			return unknown
		}
	}
	var results []ast.Expr
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if len(x.Results) == 1 {
				results = append(results, x.Results[0])
			} else {
				results = append(results, nil)
			}
		}
		return true
	})
	if len(results) != 1 {
		s.state.reason = "封装函数有多个返回分支"
		return unknown
	}
	s.state.helpers = append(s.state.helpers, m.loc.Name)
	return s.child(m, c.Args).key(results[0], d+1)
}

// Resolve a request field through Go arguments or a generated unary RPC.
// A getter alone does not establish a value; the caller must supply the field.
func (s redisScope) field(obj ast.Expr, name string, d int) keyPattern {
	for ; d < 20; d++ {
		if v, ok := bare(obj).(*ast.CompositeLit); ok {
			for _, item := range v.Elts {
				if kv, ok := item.(*ast.KeyValueExpr); ok && ident(kv.Key) == name {
					return s.key(kv.Value, d+1)
				}
			}
			break
		}
		next, val := s.resolve(obj)
		if val == nil {
			break
		}
		s, obj = next, val
	}
	return keyPattern{"", ""}
}

// Recognize only straight-line builder writes before String(). Branches,
// resets and unknown writes must not silently turn into a fixed key.
func (s redisScope) builder(id string, c *ast.CallExpr, d int) keyPattern {
	unknown := keyPattern{"", ""}
	if id == "" || s.m.decl == nil {
		return unknown
	}
	out := keyPattern{""}
	found := false
	for _, stmt := range s.m.decl.Body.List {
		if stmt.End() >= c.Pos() {
			break
		}
		var write *ast.CallExpr
		if es, ok := stmt.(*ast.ExprStmt); ok {
			write, _ = es.X.(*ast.CallExpr)
		}
		invalid := false
		ast.Inspect(stmt, func(n ast.Node) bool {
			if x, ok := n.(*ast.SelectorExpr); ok && ident(x.X) == id {
				if write == nil || x != write.Fun || x.Sel.Name != "WriteString" || len(write.Args) != 1 {
					invalid = true
				}
			}
			return true
		})
		if invalid {
			return unknown
		}
		if write != nil {
			if sel, ok := write.Fun.(*ast.SelectorExpr); ok && ident(sel.X) == id {
				out = out.join(s.key(write.Args[0], d+1))
				found = true
			}
		}
	}
	if found {
		return out
	}
	return unknown
}

// An empty initial value followed by one guarded assignment is a candidate.
// A map lookup with a fallback stays conditional even for a literal default.
func (s redisScope) guarded(id *ast.Ident) (ast.Expr, string) {
	if s.m.decl == nil {
		return nil, ""
	}
	var fallback ast.Expr
	var config, flag string
	initialized := false
	for _, st := range s.m.decl.Body.List {
		if st.End() >= id.Pos() {
			break
		}
		switch x := st.(type) {
		case *ast.AssignStmt:
			if len(x.Lhs) == 0 || ident(x.Lhs[0]) != id.Name || len(x.Rhs) != 1 {
				continue
			}
			initialized = false
			fallback = nil
			config = ""
			flag = ""
			if val, ok := x.Rhs[0].(*ast.BasicLit); ok && val.Kind == token.STRING && lit(val) == "" {
				initialized = true
			}
			if idx, ok := x.Rhs[0].(*ast.IndexExpr); ok && len(x.Lhs) == 2 {
				s.state.field = shortName(idx.X)
				config = lit(idx.Index)
				flag = ident(x.Lhs[1])
				initialized = config != ""
			}
		case *ast.IfStmt:
			if !initialized || x.Else != nil {
				continue
			}
			if flag != "" {
				cond, ok := x.Cond.(*ast.UnaryExpr)
				if !ok || cond.Op != token.NOT || ident(cond.X) != flag {
					continue
				}
			}
			for _, stmt := range x.Body.List {
				a, ok := stmt.(*ast.AssignStmt)
				if !ok || a.Tok != token.ASSIGN || len(a.Lhs) != 1 || len(a.Rhs) != 1 || ident(a.Lhs[0]) != id.Name {
					continue
				}
				if fallback != nil {
					return nil, ""
				}
				fallback = a.Rhs[0]
			}
		}
	}
	return fallback, config
}

func (s redisScope) number(e ast.Expr, d int) keyPattern {
	for ; d < 20; d++ {
		if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.INT {
			if v, err := strconv.ParseInt(l.Value, 0, 64); err == nil {
				return keyPattern{strconv.FormatInt(v, 10)}
			}
		}
		next, val := s.resolve(e)
		if val == nil {
			break
		}
		s, e = next, val
	}
	return keyPattern{"", ""}
}

// Expand batch containers at their append sites so loop-local definitions
// remain visible. Only key positions are inspected, never MSET values.
func batchKeys(m *method, e ast.Expr) []ast.Expr {
	elements := func(expr ast.Expr) []ast.Expr {
		if list, ok := expr.(*ast.CompositeLit); ok {
			if _, ok := list.Type.(*ast.ArrayType); ok {
				return list.Elts
			}
		}
		return nil
	}
	if items := elements(e); len(items) > 0 {
		return items
	}
	id, ok := e.(*ast.Ident)
	if !ok {
		return []ast.Expr{e}
	}
	var items []ast.Expr
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= id.Pos() {
			return false
		}
		if f, ok := n.(*ast.FuncLit); ok && f.End() < id.Pos() {
			return false
		}
		a, ok := n.(*ast.AssignStmt)
		if !ok || a.End() >= id.Pos() || len(a.Lhs) != 1 || len(a.Rhs) != 1 || ident(a.Lhs[0]) != id.Name {
			return true
		}
		if call, ok := a.Rhs[0].(*ast.CallExpr); ok && ident(call.Fun) == "append" && len(call.Args) > 1 && ident(call.Args[0]) == id.Name {
			items = append(items, call.Args[1:]...)
		} else {
			items = append([]ast.Expr(nil), elements(a.Rhs[0])...)
		}
		return true
	})
	if len(items) > 0 {
		return items
	}
	return []ast.Expr{e}
}

func (st *keyEval) note() string {
	var parts []string
	if len(st.helpers) > 0 {
		parts = append(parts, "键生成函数 "+strings.Join(st.helpers, " → "))
	}
	for _, ref := range st.refs {
		label := ref.Item
		if ref.Namespace != "" {
			label = ref.Namespace + " / " + label
		}
		if ref.Environment != "" {
			label = ref.Environment + " / " + label
		}
		if ref.Source != "" {
			label += " · " + ref.Source
		}
		parts = append(parts, "配置 "+label+" · "+ref.Status)
	}
	if st.conditional {
		if st.config != "" {
			parts = append(parts, "仅匹配配置缺失时的默认值")
		} else {
			parts = append(parts, "条件赋值")
		}
	}
	if st.reason != "" {
		parts = append(parts, st.reason)
	}
	return strings.Join(parts, " · ")
}

// Detect a simple default for an empty parameter without overriding a
// non-empty argument supplied by a particular caller.
func (s redisScope) emptyDefault(id *ast.Ident) ast.Expr {
	if s.m.decl == nil {
		return nil
	}
	var fallback ast.Expr
	for _, st := range s.m.decl.Body.List {
		if st.End() >= id.Pos() {
			break
		}
		if a, ok := st.(*ast.AssignStmt); ok {
			for _, l := range a.Lhs {
				if ident(l) == id.Name {
					fallback = nil
				}
			}
		}
		branch, ok := st.(*ast.IfStmt)
		if !ok || branch.Else != nil || branch.Init != nil || len(branch.Body.List) != 1 {
			continue
		}
		test, ok := branch.Cond.(*ast.BinaryExpr)
		if !ok || test.Op != token.EQL || ident(test.X) != id.Name {
			continue
		}
		v, ok := test.Y.(*ast.BasicLit)
		if !ok || v.Kind != token.STRING || lit(v) != "" {
			continue
		}
		a, ok := branch.Body.List[0].(*ast.AssignStmt)
		if ok && a.Tok == token.ASSIGN && len(a.Lhs) == 1 && ident(a.Lhs[0]) == id.Name && len(a.Rhs) == 1 {
			fallback = a.Rhs[0]
		}
	}
	return fallback
}
