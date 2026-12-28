package analysis

import (
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// Bound expansion by emitted work, including duplicated call contexts.
const maxFlowNodes = 6000

func (b *flowBuilder) incomplete(reason string) {
	b.Partial = true
	if !slices.Contains(b.Reasons, reason) {
		b.Reasons = append(b.Reasons, reason)
	}
}

func (b *flowFrame) typeSwitch(s *ast.TypeSwitchStmt, next int) int {
	var expr ast.Expr
	switch a := s.Assign.(type) {
	case *ast.ExprStmt:
		expr = a.X
	case *ast.AssignStmt:
		expr = a.Rhs[0]
	}
	test, ok := expr.(*ast.TypeAssertExpr)
	if !ok {
		b.incomplete("类型判断未解析")
		return b.node(s, "待核实", "检查类型分支", next)
	}
	subject := b.phrase(test.X)
	if subject == "v" || subject == "val" {
		subject = "当前值"
	}
	head := b.node(s, "类型判断", "按"+subject+"的数据类型处理", 0)
	inner := *b
	inner.brk, inner.retryLoop = next, false
	fallback := false
	for _, item := range s.Body.List {
		cl := item.(*ast.CaseClause)
		var types []string
		for _, e := range cl.List {
			name := b.raw(e)
			switch name {
			case "string":
				name = "字符串"
			case "[]byte":
				name = "字节数组"
			case "int":
				name = "整数"
			case "float64":
				name = "浮点数"
			case "bool":
				name = "布尔值"
			case "nil":
				name = "空值"
			}
			types = append(types, name)
		}
		if len(types) == 0 {
			fallback = true
			types = []string{"其他类型"}
		}
		b.link(head, inner.block(cl.Body, next), strings.Join(types, "或"))
	}
	if !fallback {
		b.link(head, next, "其他类型")
	}
	return b.statement(s.Init, b.callsIn(test.X, head))
}

func (b *flowFrame) selectFlow(s *ast.SelectStmt, next int) int {
	head := b.node(s, "通道选择", "根据就绪的通道选择分支", 0)
	inner := *b
	inner.brk, inner.retryLoop = next, false
	// Channel operands and send values are evaluated before selection.
	var operands []ast.Expr
	for _, item := range s.Body.List {
		cl := item.(*ast.CommClause)
		label := "无就绪通道"
		var recv ast.Expr
		switch c := cl.Comm.(type) {
		case *ast.ExprStmt:
			recv = c.X
		case *ast.AssignStmt:
			recv = c.Rhs[0]
		case *ast.SendStmt:
			label = "发送至" + b.phrase(c.Chan)
			operands = append(operands, c.Chan, c.Value)
		}
		if recv != nil {
			op, ok := ast.Unparen(recv).(*ast.UnaryExpr)
			if !ok || op.Op != token.ARROW {
				b.incomplete("通道分支未解析")
				b.link(head, inner.block(cl.Body, next), "待核实")
				continue
			}
			ch := op.X
			operands = append(operands, ch)
			label = "接收自" + b.phrase(ch)
			if shortNameFromCall(ch) == "Done" {
				label = "收到结束信号"
			}
		}
		b.link(head, inner.block(cl.Body, next), label)
	}
	for i := len(operands) - 1; i >= 0; i-- {
		head = b.callsIn(operands[i], head)
	}
	return head
}

// A closure owns its returns, loop targets and deferred calls.
func (b *flowFrame) closure(fn *ast.FuncLit, exit int) int {
	inner := *b
	inner.ret, inner.brk, inner.cont, inner.retryLoop = exit, 0, 0, false
	return inner.scope(fn.Body.List, exit)
}

// Split at registrations, so early returns before a defer bypass it and later
// returns share a single LIFO exit path. Nested conditional defers stay marked.
func (b *flowFrame) scope(list []ast.Stmt, next int) int {
	for i, stmt := range list {
		d, ok := stmt.(*ast.DeferStmt)
		if !ok {
			continue
		}
		if len(b.Nodes) >= maxFlowNodes {
			b.incomplete("流程节点达到上限")
			return next
		}
		inner := *b
		exit := b.ret
		if exit == 0 {
			exit = next
		}
		inner.ret = b.deferred(d, exit)
		tail := inner.scope(list[i+1:], inner.ret)
		return b.block(list[:i], b.callsInArgs(d.Call, tail))
	}
	return b.block(list, next)
}

func (b *flowFrame) deferred(d *ast.DeferStmt, next int) int {
	c := d.Call
	if fn, ok := c.Fun.(*ast.FuncLit); ok {
		entry := b.closure(fn, next)
		if entry == next {
			return next
		}
		return b.node(d, "清理", "退出时执行延迟处理", entry)
	}
	if entry := b.inline(c, next); entry != next {
		return entry
	}
	name := shortName(c.Fun)
	switch name {
	case "Done":
		return b.node(d, "清理", "通知任务完成", next)
	case "cancel":
		return b.node(d, "清理", "取消上下文并释放资源", next)
	case "Close", "close":
		return b.node(d, "清理", "关闭资源或通道", next)
	case "Recover":
		return b.node(d, "清理", "捕获异常", next)
	case "Rollback", "Commit":
		return b.node(d, "处理", b.phrase(c), next)
	case "Unlock":
		return b.node(d, "处理", "释放锁", next)
	}
	if b.logCall(c) {
		return b.node(d, "日志", "退出时记录日志", next)
	}
	b.incomplete("延迟调用未解析")
	return b.node(d, "待核实", "退出时执行 "+name, next)
}

// Keep preparation between launches on the caller's branch. All workers
// converge on one Wait, including the false arm of a conditional launch.
func (b *flowFrame) parallel(list []ast.Stmt, next int) (int, int) {
	last := len(list) - 1
	if _, ok := list[last].(*ast.ExprStmt); !ok {
		return next, 0
	}
	wait := waitCall(list[last])
	if wait == nil || receiver(wait) == "" {
		return next, 0
	}
	group := receiver(wait)
	type task struct {
		call  *ast.CallExpr
		guard ast.Expr
		pos   int
	}
	var tasks []task
	start := last
	for i := last - 1; i >= 0; i-- {
		st := list[i]
		if groupAdd(st, group) {
			if i == start-1 {
				start = i
			}
			continue
		}
		if a, ok := st.(*ast.AssignStmt); ok && a.Tok == token.DEFINE && !slices.ContainsFunc(a.Lhs, func(e ast.Expr) bool { return ident(e) == group }) && waitCall(st) == nil {
			continue
		}
		var guard ast.Expr
		if v, ok := st.(*ast.IfStmt); ok && v.Init == nil && v.Else == nil && len(v.Body.List) == 2 && groupAdd(v.Body.List[0], group) {
			guard = v.Cond
			st = v.Body.List[1]
		}
		goStmt, ok := st.(*ast.GoStmt)
		if !ok || len(goStmt.Call.Args) != 0 {
			break
		}
		c, _ := taskCall(b.methods[b.id], goStmt, group)
		if c == nil {
			break
		}
		tasks = append(tasks, task{c, guard, i})
		start = i
	}
	if len(tasks) == 0 {
		return next, 0
	}
	join := b.node(wait, "汇合", "等待全部并发任务完成", next)
	slices.Reverse(tasks)
	fork := b.node(tasks[0].call, "并发", fmt.Sprintf("并发执行 %d 项任务", len(tasks)), 0)
	head := fork
	for k, t := range tasks {
		entry := b.closure(t.call.Fun.(*ast.FuncLit), join)
		if t.guard != nil {
			check := b.node(t.guard, "判断", b.phrase(t.guard), 0)
			b.link(check, entry, "是")
			b.link(check, join, "否")
			entry = b.callsIn(t.guard, check)
		}
		b.link(fork, entry, fmt.Sprintf("任务 %d", k+1))
		end := last
		if k+1 < len(tasks) {
			end = tasks[k+1].pos
		}
		var prep []ast.Stmt
		for _, stmt := range list[t.pos+1 : end] {
			if !groupAdd(stmt, group) {
				prep = append(prep, stmt)
			}
		}
		if len(prep) > 0 {
			branch := join
			if k+1 < len(tasks) {
				branch = b.node(tasks[k+1].call, "并发", "启动其余并发任务", 0)
			}
			b.link(fork, b.block(prep, branch), "继续准备")
			fork = branch
		}
	}
	return head, last - start + 1
}

func (b *flowFrame) async(s *ast.GoStmt, next int) int {
	end := b.node(s, "异步结束", "后台任务结束", 0)
	entry := end
	if fn, ok := s.Call.Fun.(*ast.FuncLit); ok {
		for _, stmt := range fn.Body.List {
			if d, ok := stmt.(*ast.DeferStmt); ok && shortName(d.Call.Fun) == "Done" && receiver(d.Call) != "" {
				b.incomplete("并发任务等待点未匹配")
				break
			}
		}
		entry = b.closure(fn, end)
	} else {
		entry = b.inline(s.Call, end)
		if entry == end {
			b.incomplete("后台任务未解析")
			entry = b.node(s, "待核实", "后台执行 "+shortName(s.Call.Fun), end)
		}
	}
	fork := b.node(s, "并发", "启动后台任务，当前流程继续", 0)
	b.link(fork, entry, "后台任务")
	b.link(fork, next, "继续")
	return b.callsInArgs(s.Call, fork)
}

// Wrappers that end in return fn(...) run the literal at that site, after
// setup and before registered cleanup. Do not also run it at argument binding.
type flowCallback struct {
	caller  *flowFrame
	literal *ast.FuncLit
	site    *ast.CallExpr
}

func (b *flowFrame) tailCallback(c *ast.CallExpr) *flowCallback {
	edges := b.calls[b.id][c.Lparen]
	if len(c.Args) == 0 || len(edges) != 1 || edges[0].RPC != "" || b.active[edges[0].To] {
		return nil
	}
	m := b.methods[edges[0].To]
	if m.decl.Body == nil || len(m.decl.Body.List) == 0 {
		return nil
	}
	list := m.decl.Body.List
	ret, ok := list[len(list)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil
	}
	call, ok := ret.Results[0].(*ast.CallExpr)
	if !ok || ident(call.Fun) == "" {
		return nil
	}
	for i, arg := range c.Args {
		if fn, ok := arg.(*ast.FuncLit); ok && sqlParameter(m, i) == ident(call.Fun) {
			return &flowCallback{b, fn, call}
		}
	}
	return nil
}
