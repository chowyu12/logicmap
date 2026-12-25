package analysis

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

type LogicStep struct {
	Line, Depth, EndLine int
	Kind, Text           string
}
type Implementation struct {
	Purpose   string
	Decisions []LogicStep `json:",omitempty"`
	Steps     []LogicStep
}
type logicReader struct {
	f        *source
	result   Implementation
	comments map[int]string
}

func (b *logicReader) add(n ast.Node, d int, k, text string) {
	b.result.Steps = append(b.result.Steps, LogicStep{Line: b.f.line(n), EndLine: statementEnd(b.f, n), Depth: d, Kind: k, Text: text})
}
func (b *logicReader) raw(n ast.Node) string { return strings.Join(strings.Fields(b.f.text(n)), " ") }
func (b *logicReader) expr(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		switch x.Name {
		case "true":
			return "是"
		case "false":
			return "否"
		case "nil":
			return "空"
		}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return b.expr(x.X)
		}
		if x.Op == token.NOT {
			return b.expr(x.X) + " 不成立"
		}
	case *ast.BinaryExpr:
		op := map[string]string{"==": "等于", "!=": "不等于", "||": "或", "&&": "且", "<": "小于", ">": "大于", "<=": "不超过", ">=": "至少"}[x.Op.String()]
		if x.Op == token.LOR {
			if l, ok := x.X.(*ast.BinaryExpr); ok && l.Op == token.EQL {
				if r, ok := x.Y.(*ast.BinaryExpr); ok && r.Op == token.EQL && b.raw(l.X) == b.raw(r.X) {
					return b.expr(l.X) + "为" + b.expr(l.Y) + "或" + b.expr(r.Y)
				}
			}
		}
		if x.Op == token.NEQ && b.raw(x.Y) == "nil" && strings.HasSuffix(strings.ToLower(ident(x.X)), "err") {
			return "发生错误（" + b.raw(x.X) + "）"
		}
		if op != "" {
			return b.expr(x.X) + " " + op + " " + b.expr(x.Y)
		}
	case *ast.SelectorExpr:
		if _, suffix, ok := strings.Cut(x.Sel.Name, "_"); ok {
			if strings.HasSuffix(suffix, "Yes") {
				return "是（" + x.Sel.Name + "）"
			}
			if strings.HasSuffix(suffix, "No") {
				return "否（" + x.Sel.Name + "）"
			}
		}
		if b.f.imports[ident(x.X)] == "time" {
			if day, ok := map[string]string{"Sunday": "周日", "Monday": "周一", "Tuesday": "周二", "Wednesday": "周三", "Thursday": "周四", "Friday": "周五", "Saturday": "周六", "DateOnly": "年-月-日"}[x.Sel.Name]; ok {
				return day
			}
		}
	case *ast.CompositeLit:
		var fields []string
		for _, el := range x.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				return b.raw(e)
			}
			fields = append(fields, b.raw(kv.Key)+" = "+b.expr(kv.Value))
		}
		if len(fields) > 0 {
			return strings.Join(fields, "，")
		}
	case *ast.CallExpr:
		if ident(x.Fun) == "int64" && len(x.Args) == 1 {
			return b.expr(x.Args[0]) + "（转为 int64）"
		}
		sel, ok := x.Fun.(*ast.SelectorExpr)
		if ok {
			if b.f.imports[ident(sel.X)] == "time" {
				if sel.Sel.Name == "Now" {
					return "当前时间"
				}
				if sel.Sel.Name == "Parse" && len(x.Args) == 2 {
					return "按 " + b.expr(x.Args[0]) + " 解析 " + b.expr(x.Args[1])
				}
			}
			switch sel.Sel.Name {
			case "Weekday":
				if len(x.Args) == 0 {
					return b.expr(sel.X) + " 的星期"
				}
			case "Day":
				if len(x.Args) == 0 {
					return b.expr(sel.X) + " 在当月的日号"
				}
			case "AddDate":
				if len(x.Args) == 3 && b.raw(x.Args[0]) == "0" && b.raw(x.Args[1]) == "0" && strings.HasPrefix(b.raw(x.Args[2]), "-") {
					return b.expr(sel.X) + " 往前 " + strings.TrimPrefix(b.raw(x.Args[2]), "-") + " 天"
				}
			case "Format":
				if len(x.Args) == 1 {
					return "把 " + b.expr(sel.X) + " 格式化为 " + b.expr(x.Args[0])
				}
			}
		}
		var args []string
		for _, a := range x.Args {
			args = append(args, b.expr(a))
		}
		return b.raw(x.Fun) + "(" + strings.Join(args, ", ") + ")"
	}
	return b.raw(e)
}
func (b *logicReader) block(list []ast.Stmt, depth int) {
	for i, st := range list {
		switch s := st.(type) {
		case *ast.IfStmt:
			cond := b.expr(s.Cond)
			if s.Init != nil {
				lookup := false
				if a, ok := s.Init.(*ast.AssignStmt); ok && len(a.Lhs) == 2 && len(a.Rhs) == 1 && ident(a.Lhs[0]) == "_" && ident(a.Lhs[1]) == b.raw(s.Cond) {
					if ix, ok := a.Rhs[0].(*ast.IndexExpr); ok {
						cond = b.expr(ix.Index) + " 在 " + b.expr(ix.X) + " 中存在"
						lookup = true
					}
				}
				if !lookup {
					b.block([]ast.Stmt{s.Init}, depth)
				}
			}
			if note := b.comments[b.f.line(s)]; note != "" {
				cond = strings.TrimPrefix(note, "判断是否是") + " · " + cond
			}
			b.add(s, depth, "如果", cond)
			b.block(s.Body.List, depth+1)
			if s.Else != nil {
				b.add(s.Else, depth, "否则", "进入另一分支")
				b.block([]ast.Stmt{s.Else}, depth+1)
			}
		case *ast.BlockStmt:
			b.block(s.List, depth)
		case *ast.ForStmt:
			rule := "持续循环"
			if s.Cond != nil {
				rule = "当 " + b.expr(s.Cond) + " 时重复"
			}
			if s.Init != nil {
				rule = b.raw(s.Init) + "，" + rule
			}
			if s.Post != nil {
				rule += "，每轮 " + b.raw(s.Post)
			}
			if summary := b.calendarCount(list[:i], s); summary != "" {
				b.result.Steps = b.result.Steps[:len(b.result.Steps)-2]
				b.add(s, depth, "统计", summary)
				continue
			}
			b.add(s, depth, "循环", rule)
			b.block(s.Body.List, depth+1)
		case *ast.RangeStmt:
			b.add(s, depth, "遍历", b.raw(s.X))
			b.block(s.Body.List, depth+1)
		case *ast.SwitchStmt:
			if s.Init != nil {
				b.block([]ast.Stmt{s.Init}, depth)
			}
			name := "按条件匹配"
			if s.Tag != nil {
				name = b.expr(s.Tag)
			}
			b.add(s, depth, "选择", name)
			for _, node := range s.Body.List {
				c := node.(*ast.CaseClause)
				var values []string
				for _, v := range c.List {
					values = append(values, b.expr(v))
				}
				if len(values) == 0 {
					values = append(values, "其他情况")
				}
				b.add(c, depth+1, "分支", strings.Join(values, " 或 "))
				b.block(c.Body, depth+2)
			}
		case *ast.IncDecStmt:
			op := " 加 1"
			if s.Tok == token.DEC {
				op = " 减 1"
			}
			b.add(s, depth, "计数", b.raw(s.X)+op)
		case *ast.AssignStmt:
			if len(s.Rhs) == 1 && (s.Tok == token.DEFINE || s.Tok == token.ASSIGN) {
				var names []string
				for _, v := range s.Lhs {
					names = append(names, b.raw(v))
				}
				b.add(s, depth, "计算", strings.Join(names, "、")+" ← "+b.expr(s.Rhs[0]))
			} else {
				b.add(s, depth, "赋值", b.raw(s))
			}
		case *ast.ReturnStmt:
			var values []string
			for _, v := range s.Results {
				if closure, ok := v.(*ast.FuncLit); ok {
					b.add(s, depth, "回调", "返回函数，以下步骤在回调执行时发生")
					b.block(closure.Body.List, depth+1)
					break
				}
				values = append(values, b.expr(v))
			}
			if len(s.Results) > 0 && len(values) == 0 {
				continue
			}
			start := s.Pos()
			label := "返回"
			if len(s.Results) == 2 && b.raw(s.Results[0]) == "nil" && b.raw(s.Results[1]) != "nil" {
				label = "提前返回"
				values = values[1:]
			} else if len(values) == 2 && b.raw(s.Results[1]) == "nil" {
				values = values[:1]
			}
			if len(values) == 0 {
				values = []string{"结束当前函数"}
			}
			if i > 0 && len(values) > 0 {
				if prev, ok := list[i-1].(*ast.AssignStmt); ok && len(prev.Lhs) == 1 && len(prev.Rhs) == 1 && ident(prev.Lhs[0]) != "" && ident(prev.Lhs[0]) == values[0] && (prev.Tok == token.DEFINE || prev.Tok == token.ASSIGN) {
					start = prev.Pos()
					values[0] = b.expr(prev.Rhs[0])
					b.result.Steps = b.result.Steps[:len(b.result.Steps)-1]
				}
			}
			if i > 0 && depth == 0 && i == len(list)-1 && label == "返回" {
				for _, prev := range list[:i] {
					if guard, ok := prev.(*ast.IfStmt); ok && len(guard.Body.List) > 0 {
						if _, ok := guard.Body.List[len(guard.Body.List)-1].(*ast.ReturnStmt); ok {
							label = "最终返回"
						}
					}
				}
			}
			b.add(s, depth, label, strings.Join(values, "，"))
			b.result.Steps[len(b.result.Steps)-1].Line = b.f.set.PositionFor(start, false).Line
		case *ast.ExprStmt:
			kind := "执行"
			if call, ok := s.X.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && strings.Contains(strings.ToLower(b.raw(sel.X)), "log") && isLog(sel.Sel.Name) {
					kind = "日志"
				}
			}
			b.add(s, depth, kind, b.expr(s.X))
		case *ast.BranchStmt:
			b.add(s, depth, "跳转", b.raw(s))
		default:
			b.add(s, depth, "语句", b.raw(s))
		}
	}
}

func readLogic(m *method) Implementation {
	b := logicReader{f: m.src, comments: map[int]string{}}
	b.result.Purpose = strings.TrimSpace(m.decl.Doc.Text())
	for _, c := range m.src.tree.Comments {
		if c.Pos() > m.decl.End() {
			break
		}
		if c.Pos() > m.decl.Pos() {
			b.comments[m.src.line(c)] = strings.TrimSpace(c.Text())
		}
	}
	b.block(m.decl.Body.List, 0)
	b.result.Decisions = decisions(b.result.Steps)
	return b.result
}

// Select the caller, service implementation and condition helpers using
// graph edges and source locations. Do not infer business roles from paths.
func (g *CallGraph) overview() {
	add := func(i int) {
		if !slices.Contains(g.Overview, i) {
			g.Overview = append(g.Overview, i)
		}
	}
	for _, e := range g.Edges {
		if e.Kind != "grpc" {
			continue
		}
		method := e.RPC[strings.LastIndex(e.RPC, ".")+1:]
		for _, a := range g.Edges {
			if a.To == e.From && a.From != e.From {
				add(a.From)
				break
			}
		}
		target := e.To
		for _, a := range g.Edges {
			if a.From == e.To && strings.EqualFold(g.Nodes[a.To].Name[strings.LastIndex(g.Nodes[a.To].Name, ".")+1:], method) {
				target = a.To
				break
			}
		}
		add(target)
	}
	if len(g.Overview) == 0 {
		add(0)
		if g.API != nil {
			for _, e := range g.Edges {
				if e.From == 0 && g.Nodes[e.To].Repo == g.Nodes[0].Repo {
					for _, s := range g.Logic[e.To].Steps {
						if s.Kind == "如果" || s.Kind == "遍历" || s.Kind == "循环" || s.Kind == "选择" {
							add(e.To)
							break
						}
					}
				}
			}
		}
	}
	for _, id := range g.Overview {
		for _, s := range g.Logic[id].Steps {
			if s.Kind != "如果" {
				continue
			}
			for _, e := range g.Edges {
				if e.From == id && e.Line == s.Line {
					if strings.HasSuffix(g.Nodes[e.To].Path, ".pb.go") {
						continue
					}
					for _, child := range g.Logic[e.To].Steps {
						if child.Kind == "如果" {
							add(e.To)
							break
						}
					}
				}
			}
		}
	}
}

// Recognize a zero-based loop counting dates accepted by a predicate.
// Require matching variables and bounds before collapsing the loop.
func (b *logicReader) calendarCount(prev []ast.Stmt, loop *ast.ForStmt) string {
	if len(prev) < 2 || len(loop.Body.List) != 1 {
		return ""
	}
	assign := func(s ast.Stmt) (string, ast.Expr) {
		a, ok := s.(*ast.AssignStmt)
		if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 || a.Tok != token.DEFINE {
			return "", nil
		}
		return ident(a.Lhs[0]), a.Rhs[0]
	}
	limit, date := assign(prev[len(prev)-2])
	total, zero := assign(prev[len(prev)-1])
	i, start := assign(loop.Init)
	if limit == "" || total == "" || i == "" || b.raw(zero) != "0" || b.raw(start) != "0" {
		return ""
	}
	day, ok := date.(*ast.CallExpr)
	if !ok || len(day.Args) != 0 {
		return ""
	}
	field, ok := day.Fun.(*ast.SelectorExpr)
	if !ok || field.Sel.Name != "Day" {
		return ""
	}
	test, ok := loop.Cond.(*ast.BinaryExpr)
	if !ok || test.Op != token.LSS || b.raw(test.X) != i || b.raw(test.Y) != limit {
		return ""
	}
	inc, ok := loop.Post.(*ast.IncDecStmt)
	if !ok || inc.Tok != token.INC || b.raw(inc.X) != i {
		return ""
	}
	guard, ok := loop.Body.List[0].(*ast.IfStmt)
	if !ok || guard.Else != nil || guard.Init != nil || len(guard.Body.List) != 1 {
		return ""
	}
	count, ok := guard.Body.List[0].(*ast.IncDecStmt)
	if !ok || count.Tok != token.INC || b.raw(count.X) != total {
		return ""
	}
	pred, ok := guard.Cond.(*ast.CallExpr)
	if !ok || len(pred.Args) != 1 {
		return ""
	}
	shift, ok := pred.Args[0].(*ast.CallExpr)
	if !ok || len(shift.Args) != 3 {
		return ""
	}
	add, ok := shift.Fun.(*ast.SelectorExpr)
	if !ok || add.Sel.Name != "AddDate" || b.raw(add.X) != b.raw(field.X) || b.raw(shift.Args[0]) != "0" || b.raw(shift.Args[1]) != "0" || b.raw(shift.Args[2]) != "-"+i {
		return ""
	}
	name := b.raw(pred.Fun)
	if v, ok := pred.Fun.(*ast.SelectorExpr); ok {
		name = v.Sel.Name
	}
	return "从当天往前逐日检查到月初（含首尾），每有一天满足 " + name + "，" + total + " 就加 1"
}

func isLog(name string) bool {
	switch strings.TrimSuffix(name, "f") {
	case "Info", "Debug", "Warn", "Trace", "Error":
		return true
	}
	return false
}

// Only a sequence of single-return guards followed by a default return
// supports first-match semantics. Keep other control flow in the outline.
func decisions(steps []LogicStep) []LogicStep {
	var rows []LogicStep
	for i := 0; i < len(steps); i++ {
		s := steps[i]
		if s.Depth != 0 {
			return nil
		}
		if len(rows) == 0 && (s.Kind == "计算" || s.Kind == "日志") {
			continue
		}
		if i == len(steps)-1 && s.Kind == "最终返回" && len(rows) > 0 {
			return append(rows, LogicStep{Line: s.Line, EndLine: s.EndLine, Kind: "其余情况", Text: s.Text})
		}
		if s.Kind != "如果" || i+1 >= len(steps) {
			return nil
		}
		i++
		ret := steps[i]
		if ret.Depth != 1 || ret.Kind != "返回" {
			return nil
		}
		rows = append(rows, LogicStep{Line: s.Line, EndLine: ret.EndLine, Kind: s.Text, Text: ret.Text})
	}
	return nil
}

// Select only the controlling expression, never both branches of a decision.
func statementEnd(f *source, n ast.Node) int {
	end := n.End()
	switch v := n.(type) {
	case *ast.IfStmt:
		end = v.Cond.End()
	case *ast.ForStmt:
		end = v.Body.Lbrace
	case *ast.RangeStmt:
		end = v.Body.Lbrace
	case *ast.SwitchStmt:
		end = v.Body.Lbrace
	case *ast.FuncDecl, *ast.BlockStmt:
		return f.line(n)
	}
	return max(f.line(n), f.set.PositionFor(end, false).Line)
}
