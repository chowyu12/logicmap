package analysis

import (
	"go/ast"
	"go/token"
	"strings"
)

func callsEnqueue(body []ast.Stmt) bool {
	for _, s := range body {
		if e, ok := s.(*ast.ExprStmt); ok {
			if c, ok := e.X.(*ast.CallExpr); ok && strings.HasPrefix(strings.ToLower(shortName(c.Fun)), "enqueue") {
				return true
			}
		}
	}
	return false
}

// Only follow a local assignment in the current block. A conditional
// metadata update can preserve a response builder but not an empty list.
func (b *flowFrame) localResult(v ast.Expr, stmts []ast.Stmt) ast.Expr {
	name := ident(v)
	if name == "" {
		return v
	}
	metadata := false
	for i := len(stmts) - 1; i >= 0; i-- {
		switch s := stmts[i].(type) {
		case *ast.ExprStmt:
			if c, ok := s.X.(*ast.CallExpr); ok && b.logCall(c) {
				continue
			}
		case *ast.IfStmt:
			if s.Init == nil && s.Else == nil && len(s.Body.List) == 1 {
				if a, ok := s.Body.List[0].(*ast.AssignStmt); ok && len(a.Lhs) == 1 {
					if sel, ok := a.Lhs[0].(*ast.SelectorExpr); ok && ident(sel.X) == name {
						metadata = true
						continue
					}
				}
			}
		case *ast.AssignStmt:
			if len(s.Lhs) == 1 && len(s.Rhs) == 1 && ident(s.Lhs[0]) == name {
				if !metadata || returnedValue(s.Rhs[0]) == "返回已有记录" {
					return s.Rhs[0]
				}
			}
		}
		break
	}
	return v
}

func emptyList(v ast.Expr) bool {
	if c, ok := v.(*ast.CallExpr); ok && ident(c.Fun) == "make" && len(c.Args) >= 2 {
		a, ok := c.Args[0].(*ast.ArrayType)
		size, lit := c.Args[1].(*ast.BasicLit)
		return ok && a.Len == nil && lit && size.Value == "0"
	}
	if c, ok := v.(*ast.CompositeLit); ok && len(c.Elts) == 0 {
		a, ok := c.Type.(*ast.ArrayType)
		return ok && a.Len == nil
	}
	return false
}

func returnedValue(v ast.Expr) string {
	if u, ok := v.(*ast.UnaryExpr); ok && u.Op == token.AND {
		v = u.X
	}
	if emptyList(v) {
		return "返回空列表"
	}
	if c, ok := v.(*ast.CompositeLit); ok {
		for _, item := range c.Elts {
			if kv, ok := item.(*ast.KeyValueExpr); ok && emptyList(kv.Value) {
				field := decisionWords(ident(kv.Key))
				if len([]rune(field)) <= 3 && field != "" {
					return "返回空" + field
				}
				return "返回空列表"
			}
		}
	}
	if c, ok := v.(*ast.CallExpr); ok {
		name := strings.ToLower(shortName(c.Fun))
		if strings.HasPrefix(name, "mock") {
			return "返回模拟数据"
		}
		if len(c.Args) > 0 && (strings.HasPrefix(name, "build") || strings.HasPrefix(name, "format")) && words(ident(c.Args[0])) == "行" {
			return "返回已有记录"
		}
	}
	switch ident(v) {
	case "true":
		return "返回真"
	case "false":
		return "返回假"
	}
	return "返回结果"
}

func (b *flowFrame) exitLabel(body []ast.Stmt) string {
	if len(body) == 0 {
		return ""
	}
	r, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok {
		return ""
	}
	if len(r.Results) == 0 {
		return "跳过处理"
	}
	v := r.Results[0]
	if ident(v) != "" {
		scope := append(b.prior[:len(b.prior):len(b.prior)], body[:len(body)-1]...)
		v = b.localResult(v, scope)
	}
	return returnedValue(v)
}

// Require a terminal guard with no work other than diagnostics. In particular,
// successful empty responses, fallback calls and feature switches are decisions.
func (b *flowFrame) serviceExit(x *ast.IfStmt) (string, string) {
	body := x.Body.List
	result := b.exitLabel(body)
	if result == "" {
		return "", ""
	}
	r := body[len(body)-1].(*ast.ReturnStmt)
	for _, s := range body[:len(body)-1] {
		e, ok := s.(*ast.ExprStmt)
		if !ok {
			return result, ""
		}
		c, ok := e.X.(*ast.CallExpr)
		if !ok || !b.logCall(c) {
			return result, ""
		}
	}
	if len(r.Results) == 0 {
		if c, ok := x.Cond.(*ast.BinaryExpr); ok && c.Op == token.EQL && (ident(c.Y) == "nil" || b.raw(c.Y) == `""`) {
			return result, "跳过处理"
		}
		return result, ""
	}
	for _, v := range r.Results[:len(r.Results)-1] {
		if ident(v) != "nil" {
			return result, ""
		}
	}
	last := r.Results[len(r.Results)-1]

	if c, ok := last.(*ast.CallExpr); ok {
		name := strings.ToLower(shortName(c.Fun))
		for _, item := range []struct{ key, text string }{
			{"needlogin", "要求登录"},
			{"unauthenticated", "要求登录"},
			{"badrequest", "请求参数错误"},
			{"invalidparameter", "请求参数错误"},
			{"invalidargument", "请求参数错误"},
			{"internalservererror", "服务内部错误"},
		} {
			if strings.HasSuffix(name, item.key) {
				return item.text, item.text
			}
		}
		if (receiver(c) == "errors" && shortName(c.Fun) == "New") || (receiver(c) == "fmt" && shortName(c.Fun) == "Errorf") {
			if cond, ok := x.Cond.(*ast.BinaryExpr); ok && cond.Op == token.EQL && (ident(cond.Y) == "nil" || b.raw(cond.Y) == `""`) {
				return "返回错误", "返回错误"
			}
			return "返回错误", ""
		}
	}
	return result, ""
}

// Only inspect the immediate continuation. A shared helper does not imply
// the same returned value for all its callers.
func (b *flowFrame) serviceOutcomes(x *ast.IfStmt, after []ast.Stmt, yes string) (string, string) {
	var no string
	if alt, ok := x.Else.(*ast.BlockStmt); ok {
		no = b.exitLabel(alt.List)
	} else if x.Else == nil && len(after) > 0 {
		switch s := after[0].(type) {
		case *ast.ReturnStmt:
			no = b.exitLabel(after[:1])
		case *ast.AssignStmt:
			if len(s.Rhs) == 1 {
				if c, ok := s.Rhs[0].(*ast.CallExpr); ok && strings.HasPrefix(strings.ToLower(shortName(c.Fun)), "find") {
					no = "查询记录"
				}
			}
		case *ast.ExprStmt:
			if c, ok := s.X.(*ast.CallExpr); ok && strings.HasPrefix(strings.ToLower(shortName(c.Fun)), "push") && strings.HasPrefix(strings.ToLower(b.methods[b.id].decl.Name.Name), "enqueue") {
				no = "尝试入队"
				if yes == "跳过处理" {
					yes = "跳过入队"
				}
			}
		}
	}
	if callsEnqueue(x.Body.List) {
		switch {
		case strings.HasPrefix(yes, "返回空"):
			yes = "尝试入队，返空"
		case yes == "" && no == "返回已有记录":
			yes = "尝试入队，返原值"
		case yes == "":
			yes = "尝试入队"
		}
	}
	return yes, no
}

func (w *serviceWalk) branch(from, to int, label, result string) {
	if to == 0 {
		return
	}
	w.link(from, to, label)
	w.Edges[len(w.Edges)-1].Outcome = result
}

// Attach checks to their unique continuation, never to a shared join that
// another branch can reach without executing the checks.
func (w *serviceWalk) foldServiceGuards() {
	in := make([]int, len(w.Nodes)+1)
	pass := make([]int, len(in))
	for _, e := range w.Edges {
		in[e.To]++
		if e.Label == "否" {
			pass[e.From] = e.To
		}
	}
	for i, next := range pass {
		if next == 0 || in[next] != 1 || w.Nodes[i-1].guardResult == "" || w.Nodes[i-1].ServiceLane != w.Nodes[next-1].ServiceLane {
			pass[i] = 0
		}
	}
	for i := range w.Edges {
		e := &w.Edges[i]
		if pass[e.From] != 0 {
			continue
		}
		var guards []FlowNode
		for pass[e.To] != 0 {
			d := w.Nodes[e.To-1]
			d.ID = 0
			d.Text += " → " + d.guardResult
			e.To = pass[e.To]
			guards = append(guards, d)
		}
		if len(guards) > 0 {
			w.Nodes[e.To-1].Guards = guards
		}
	}
	w.compact()
	w.markTransfers()
	for i, e := range w.Edges {
		if w.Nodes[e.From-1].Kind != "判断" || (e.Label != "是" && e.Label != "否") {
			continue
		}
		n := w.Nodes[e.To-1]
		result := e.Outcome
		if result == "" {
			switch n.Kind {
			case "gRPC":
				result = "调用下游"
			case "判断":
				switch n.Text {
				case "未查到记录":
					result = "检查查询结果"
				case "首条记录已过期":
					result = "检查有效期"
				default:
					result = "继续判断"
				}
			case "返回结果", "结束":
				result = "返回结果"
			default:
				result = "继续处理"
			}
		}
		w.Edges[i].Outcome = result
	}
}
