package analysis

import (
	"fmt"
	"go/ast"
	"go/token"
	"path"
	"slices"
	"strings"
)

// Project paths to resolved RPCs and typed client boundaries. Build this independently of
// implementation expansion so a long first branch cannot hide later services.
type serviceWalk struct {
	*flowBuilder
	relevant    []bool
	budget      int
	versionNote string
}

func (b *flowBuilder) serviceProjection(incoming [][]int) *BusinessFlow {
	relevant := make([]bool, len(b.methods))
	queue := []int{}
	mark := func(i int) {
		if !relevant[i] {
			queue = append(queue, i)
			relevant[i] = true
		}
	}
	for site, r := range b.resources {
		if r.HTTP != nil && r.HTTP.Handler != "" {
			mark(site.id)
		}
	}
	for i, m := range b.methods {
		if b.resolver.unresolved[m] {
			mark(i)
		}
	}
	for _, e := range b.graph.Edges {
		if e.RPC != "" {
			mark(e.From)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, p := range incoming[queue[i]] {
			mark(p)
		}
	}
	if !relevant[0] {
		return nil
	}
	copy := *b
	copy.BusinessFlow = BusinessFlow{Overview: true, Partial: b.graph.Truncated}
	copy.active = make([]bool, len(b.methods))
	copy.serviceLane = copy.serviceName(0, "")
	w := serviceWalk{flowBuilder: &copy, relevant: relevant, budget: 4096}
	m := b.methods[0]
	title := m.loc.Name
	end := "返回调用方"
	if api := b.graph.API; api != nil {
		title = api.Method + " " + api.Path
		end = "返回 HTTP 响应"
	}
	done := w.add(0, m.decl, "结束", end, 0)
	start := w.method(0, done)
	w.Entry = w.add(0, m.decl, "入口", title, start)
	w.compact()
	w.markTransfers()
	// Never report a complete summary if graph edges were skipped by projection.
	type site struct {
		from, line int
		rpc        string
	}
	seen := map[site]bool{}
	for i := range w.Nodes {
		n := &w.Nodes[i]
		if n.RPC != "" {
			seen[site{n.Function, n.Line, n.RPC}] = true
		}
	}
	for _, e := range b.graph.Edges {
		if e.RPC != "" && !seen[site{e.From, e.Line, e.RPC}] {
			w.Partial = true
		}
	}
	// Keep the call in its own lane when it has been projected. Retain
	// unmatched and budget-limited access evidence on the RPC receiver.
	projected := map[site]bool{}
	for _, n := range w.Nodes {
		if n.Kind == "HTTP" {
			projected[site{n.Function, n.Line, n.Resource.summary()}] = true
		}
	}
	for i := range w.Nodes {
		n := &w.Nodes[i]
		n.Accesses = slices.DeleteFunc(n.Accesses, func(a FlowNode) bool {
			return a.Resource != nil && projected[site{a.Function, a.Line, a.Text}]
		})
	}
	w.mergeAlternatives()
	w.foldServiceGuards()
	return &w.BusinessFlow
}
func (w *serviceWalk) add(i int, at ast.Node, kind, text string, next int) int {
	f := w.methods[i].src
	id := len(w.Nodes) + 1
	w.Nodes = append(w.Nodes, FlowNode{ID: id, Function: i, Line: f.line(at), EndLine: statementEnd(f, at), ServiceLane: w.serviceLane, Kind: kind, Text: text, Lane: kind})
	w.link(id, next, "")
	return id
}

func (w *serviceWalk) method(i, next int) int {
	if !w.relevant[i] {
		return next
	}
	if w.active[i] || w.budget <= 0 || len(w.Nodes) > 600 {
		w.Partial = true
		return next
	}
	w.budget--
	w.stack = append(w.stack, i)
	defer func() { w.stack = w.stack[:len(w.stack)-1] }()
	w.active[i] = true
	defer func() { w.active[i] = false }()
	body := w.methods[i].decl.Body
	if body == nil {
		return next
	}
	list := body.List
	if i == 0 && len(list) > 0 {
		if r, ok := list[len(list)-1].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
			if fn, ok := r.Results[0].(*ast.FuncLit); ok {
				list = append(append([]ast.Stmt{}, list[:len(list)-1]...), fn.Body.List...)
			}
		}
	}
	return w.block(i, list, next, next)
}

func (w *serviceWalk) invoke(i int, c *ast.CallExpr, next int) int {
	if r := w.resources[dbSite{i, c.Lparen}]; r != nil && r.HTTP != nil && r.HTTP.Handler != "" {
		return w.httpCall(i, c, r, next)
	}
	if client := w.resolver.boundaries[c]; client != nil {
		mod, _, _ := strings.Cut(client.Module, "@")
		id := w.add(i, c, "仅客户端", path.Base(mod)+" · "+client.Method, next)
		w.Nodes[id-1].Boundary = client
		return id
	}
	var choices []int
	for _, edge := range w.calls[i][c.Lparen] {
		start := next
		previous := w.versionNote
		if edge.VersionNote != "" {
			w.versionNote = edge.VersionNote
		}
		if edge.RPC == "" {
			start = w.method(edge.To, next)
			if start != next && start > 0 && w.Nodes[start-1].Kind == "判断" {
				w.Nodes[start-1].serviceCall = w.methods[i].src.text(c)
			}
		} else {
			note := w.versionNote
			w.versionNote = ""
			caller := w.serviceLane
			target := w.serviceName(edge.To, edge.RPC)
			w.serviceLane = target
			m := w.methods[edge.To]
			// Nested RPCs need their own continuation before returning to the parent.
			tail := 0
			if next != 0 {
				tail = w.add(edge.To, m.decl, "返回结果", "返回 "+caller, next)
			}
			body := w.method(edge.To, tail)
			if body == tail {
				body = next
			}
			method := edge.RPC[strings.LastIndex(edge.RPC, ".")+1:]
			recv := w.add(edge.To, m.decl, "下游处理", method, body)
			w.Nodes[recv-1].Deployment = edge.Deployment
			w.Nodes[recv-1].Accesses = w.serviceAccess(edge.To)
			w.serviceLane = caller
			start = w.add(i, c, "gRPC", "调用 "+target, recv)
			n := &w.Nodes[start-1]
			n.RPC = edge.RPC
			n.Registry = w.infraClient(method)
			n.Callee = target
			n.Candidate = edge.Candidate || note != ""
			n.VersionNote = note
		}
		w.versionNote = previous
		if start != next {
			choices = append(choices, start)
		}
	}
	if len(choices) == 0 {
		return next
	}
	if len(choices) == 1 {
		return choices[0]
	}
	choice := w.add(i, c, "候选", "可能的服务实现", 0)
	for _, v := range choices {
		w.link(choice, v, "候选")
	}
	return choice
}

// Expression evaluation is postorder (arguments before the outer call).
// A closure is a conditional callback unless an explicit launch was recognized.
func (w *serviceWalk) expr(i int, n ast.Node, next int) int {
	if n == nil {
		return next
	}
	var stack []ast.Node
	var events []ast.Node
	ast.Inspect(n, func(x ast.Node) bool {
		if x == nil {
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if _, ok := top.(*ast.CallExpr); ok {
				events = append(events, top)
			}
			return true
		}
		if fn, ok := x.(*ast.FuncLit); ok {
			events = append(events, fn)
			return false
		}
		stack = append(stack, x)
		return true
	})
	for j := len(events) - 1; j >= 0; j-- {
		switch v := events[j].(type) {
		case *ast.CallExpr:
			next = w.invoke(i, v, next)
		case *ast.FuncLit:
			body := w.block(i, v.Body.List, next, next)
			if body != next {
				head := w.add(i, v, "回调", "回调是否执行", 0)
				w.link(head, body, "执行")
				w.link(head, next, "跳过")
				next = head
			}
		}
	}
	return next
}

// Local preparation between launches does not split a wait group.
func (w *serviceWalk) hasService(i int, node ast.Node) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if r := w.resources[dbSite{i, call.Lparen}]; r != nil && r.HTTP != nil && r.HTTP.Handler != "" {
				found = true
				return false
			}
			if w.resolver.boundaries[call] != nil {
				found = true
				return false
			}
			for _, edge := range w.calls[i][call.Lparen] {
				if edge.RPC != "" || w.relevant[edge.To] {
					found = true
					break
				}
			}
		}
		return !found
	})
	return found
}

func isErrorCheck(e ast.Expr) bool {
	test, ok := e.(*ast.BinaryExpr)
	return ok && test.Op == token.NEQ && ident(test.Y) == "nil" && strings.HasSuffix(strings.ToLower(ident(test.X)), "err")
}
func (w *serviceWalk) statement(i int, s ast.Stmt, next, ret int, before, after []ast.Stmt) int {
	if s == nil {
		return next
	}
	switch x := s.(type) {
	case *ast.BlockStmt:
		return w.block(i, x.List, next, ret)
	case *ast.ReturnStmt:
		return w.expr(i, x, ret)
	case *ast.IfStmt:
		yes := w.statement(i, x.Body, next, ret, nil, nil)
		no := w.statement(i, x.Else, next, ret, nil, nil)
		// Suppress ordinary early error exits, but keep branches that decide which
		// service runs. A return with no RPC is not another parallel task.
		if yes == ret && x.Else == nil && (next == ret || isErrorCheck(x.Cond)) {
			yes = next
		}
		if yes != no {
			frame := flowFrame{flowBuilder: w.flowBuilder, id: i, logicReader: logicReader{f: w.methods[i].src}, names: map[string]string{}}
			head := w.add(i, x.Cond, "判断", frame.decision(x.Cond), 0)
			frame.prior = before
			result, guard := frame.serviceExit(x)
			if yes == ret && x.Else == nil {
				w.Nodes[head-1].guardResult = guard
			}
			result, other := frame.serviceOutcomes(x, after, result)
			w.branch(head, yes, "是", result)
			w.branch(head, no, "否", other)
			next = head
		}
		next = w.expr(i, x.Cond, next)
		return w.expr(i, x.Init, next)
	case *ast.SwitchStmt:
		head := w.add(i, x, "判断", "按条件选择调用", 0)
		hasDefault := false
		changed := false
		for _, v := range x.Body.List {
			arm := v.(*ast.CaseClause)
			branch := w.block(i, arm.Body, next, ret)
			label := "其他"
			if len(arm.List) > 0 {
				label = w.methods[i].src.text(arm.List[0])
			} else {
				hasDefault = true
			}
			w.link(head, branch, label)
			changed = changed || branch != next
		}
		if changed {
			if !hasDefault {
				w.link(head, next, "其他")
			}
			next = head
		}
		return w.expr(i, x.Init, w.expr(i, x.Tag, next))
	case *ast.RangeStmt:
		return w.expr(i, x.X, w.loop(i, x, x.Body, next, ret))
	case *ast.ForStmt:
		return w.expr(i, x.Init, w.expr(i, x.Cond, w.loop(i, x, x.Body, next, ret)))
	case *ast.ExprStmt:
		if call, ok := x.X.(*ast.CallExpr); ok {
			if fn, _ := infraTask(w.methods[i], call); fn != nil {
				return w.detached(i, call, next)
			}
		}
		if call, ok := x.X.(*ast.CallExpr); ok && receiver(call) != "" && shortName(call.Fun) == "Go" && len(call.Args) == 1 {
			if _, ok := call.Args[0].(*ast.FuncLit); ok {
				return w.detached(i, call, next)
			}
		}
	case *ast.GoStmt:
		return w.detached(i, x.Call, next)
	case *ast.DeferStmt:
		if w.hasService(i, x) {
			w.Partial = true
		}
		return next
	}
	return w.expr(i, s, next)
}
func (w *serviceWalk) detached(i int, call *ast.CallExpr, next int) int {
	task := w.launch(i, call, 0)
	if task == 0 {
		return next
	}
	fork := w.add(i, call, "异步", "启动任务，未确认等待点", 0)
	w.link(fork, task, "异步")
	w.link(fork, next, "继续")
	return fork
}
func (w *serviceWalk) loop(i int, at ast.Stmt, body *ast.BlockStmt, next, ret int) int {
	if !w.hasService(i, body) {
		return next
	}
	head := w.add(i, at, "循环", "逐项调用，还有下一项吗", 0)
	start := w.block(i, body.List, head, ret)
	if start == head {
		return next
	}
	w.link(head, start, "是")
	w.link(head, next, "否")
	return head
}

func waitCall(s ast.Stmt) *ast.CallExpr {
	var exp ast.Expr
	switch x := s.(type) {
	case *ast.AssignStmt:
		if len(x.Rhs) == 1 {
			exp = x.Rhs[0]
		}
	case *ast.ExprStmt:
		exp = x.X
	case *ast.IfStmt:
		if x.Init != nil {
			return waitCall(x.Init)
		}
	case *ast.ReturnStmt:
		if len(x.Results) == 1 {
			exp = x.Results[0]
		}
	}
	c, _ := exp.(*ast.CallExpr)
	if c != nil && shortName(c.Fun) == "Wait" && len(c.Args) == 0 {
		return c
	}
	return nil
}
func receiver(c *ast.CallExpr) string {
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
		return ident(sel.X)
	}
	return ""
}

// Match only launches on the same group, or a goroutine whose body defers
// Done on that group. A range represents one task template per element.
func taskCall(m *method, s ast.Stmt, group string) (*ast.CallExpr, bool) {
	repeated := false
	if loop, ok := s.(*ast.RangeStmt); ok {
		list := loop.Body.List
		if len(list) == 0 {
			return nil, false
		}
		for _, pre := range list[:len(list)-1] {
			a, ok := pre.(*ast.AssignStmt)
			if !ok || a.Tok != token.DEFINE || len(a.Lhs) != 1 || len(a.Rhs) != 1 || ident(a.Lhs[0]) == "" || ident(a.Lhs[0]) != ident(a.Rhs[0]) {
				return nil, false
			}
		}
		repeated = true
		s = list[len(list)-1]
	}
	switch x := s.(type) {
	case *ast.ExprStmt:
		if c, ok := x.X.(*ast.CallExpr); ok {
			if fn, key := infraTask(m, c); fn != nil && key == group {
				return c, repeated
			}
		}
		if c, ok := x.X.(*ast.CallExpr); ok && receiver(c) == group && shortName(c.Fun) == "Go" && len(c.Args) == 1 {
			if _, ok := c.Args[0].(*ast.FuncLit); ok {
				return c, repeated
			}
		}
	case *ast.GoStmt:
		if fn, ok := x.Call.Fun.(*ast.FuncLit); ok {
			for _, v := range fn.Body.List {
				if d, ok := v.(*ast.DeferStmt); ok && receiver(d.Call) == group && shortName(d.Call.Fun) == "Done" {
					return x.Call, repeated
				}
			}
		}
	}
	return nil, false
}
func (w *serviceWalk) launch(i int, c *ast.CallExpr, join int) int {
	if fn, _ := infraTask(w.methods[i], c); fn != nil {
		return w.block(i, fn.Body.List, join, join)
	}
	if fn, ok := c.Fun.(*ast.FuncLit); ok {
		return w.block(i, fn.Body.List, join, join)
	}
	if shortName(c.Fun) == "Go" && len(c.Args) == 1 {
		if fn, ok := c.Args[0].(*ast.FuncLit); ok {
			return w.block(i, fn.Body.List, join, join)
		}
	}
	return w.invoke(i, c, join)
}
func groupAdd(s ast.Stmt, group string) bool {
	x, ok := s.(*ast.ExprStmt)
	if !ok {
		return false
	}
	c, ok := x.X.(*ast.CallExpr)
	return ok && receiver(c) == group && shortName(c.Fun) == "Add" && len(c.Args) == 1
}
func (w *serviceWalk) block(i int, list []ast.Stmt, next, ret int) int {
	for j := len(list) - 1; j >= 0; j-- {
		if len(w.Nodes) > 1200 {
			w.Partial = true
			return next
		}
		next = w.statement(i, list[j], next, ret, list[:j], list[j+1:])
		wait := waitCall(list[j])
		if wait == nil || receiver(wait) == "" {
			continue
		}
		group := receiver(wait)
		var tasks []*ast.CallExpr
		guards := map[*ast.CallExpr]ast.Expr{}
		batch := false
		k := j - 1
		for ; k >= 0; k-- {
			if groupAdd(list[k], group) {
				continue
			}
			stmt := list[k]
			if a, ok := stmt.(*ast.AssignStmt); ok && !w.hasService(i, a) {
				safe := true
				for _, v := range a.Lhs {
					if ident(v) == group {
						safe = false
					}
				}
				if safe && waitCall(stmt) == nil {
					continue
				}
			}
			var guard ast.Expr
			if branch, ok := stmt.(*ast.IfStmt); ok && branch.Init == nil && branch.Else == nil && len(branch.Body.List) == 2 && groupAdd(branch.Body.List[0], group) {
				stmt = branch.Body.List[1]
				guard = branch.Cond
			}
			call, repeated := taskCall(w.methods[i], stmt, group)
			if call == nil {
				break
			}
			guards[call] = guard
			tasks = append(tasks, call)
			batch = batch || repeated
		}
		if len(tasks) == 0 {
			continue
		}
		join := w.add(i, wait, "汇合", "等待全部任务完成", next)
		var starts []int
		var titles []string
		resolved, clients, alternatives := 0, 0, 0
		for k := len(tasks) - 1; k >= 0; k-- {
			before := len(w.Edges)
			if id := w.launch(i, tasks[k], join); id != join {
				names, hasRPC, alternate := w.taskTargets(id, before)
				if alternate {
					alternatives++
				} else if hasRPC {
					resolved++
				} else if len(names) > 0 {
					clients++
				} else {
					continue
				}
				title := fmt.Sprintf("L%d · %s", w.methods[i].src.line(tasks[k]), strings.Join(names, "、"))
				if guard := guards[tasks[k]]; guard != nil {
					frame := flowFrame{flowBuilder: w.flowBuilder, id: i, logicReader: logicReader{f: w.methods[i].src}, names: map[string]string{}}
					condition := frame.decision(guard)
					title += " · 条件：" + condition
					choice := w.add(i, guard, "判断", condition, 0)
					w.link(choice, id, "是")
					w.link(choice, join, "否")
					id = choice
				}
				starts = append(starts, id)
				titles = append(titles, title)
			}
		}
		if len(starts) > 0 {
			text := fmt.Sprintf("并发 %d 项 · 实现 %d", len(tasks), resolved)
			if alternatives > 0 {
				text += fmt.Sprintf(" · 版本候选 %d", alternatives)
			}
			if clients > 0 {
				text += fmt.Sprintf(" · 仅客户端 %d", clients)
			}
			if len(tasks) > len(starts) {
				text += fmt.Sprintf(" · 未识别跨服务调用 %d", len(tasks)-len(starts))
			}
			if batch {
				text = "按列表并发调用"
			}
			fork := w.add(i, tasks[len(tasks)-1], "并发", text, 0)
			for index, start := range starts {
				label := "并发"
				if len(starts) > 1 {
					label = fmt.Sprintf("并发 %d", index+1)
				}
				w.link(fork, start, label)
				w.Edges[len(w.Edges)-1].Task = titles[index]
			}
			next = fork
		}
		j = k + 1
	}
	return next
}

// Inspect only reachable steps created by this task, stopping at the shared
// continuation. The builder creates steps backwards and can leave dead nodes.
func (w *serviceWalk) taskTargets(start, firstEdge int) ([]string, bool, bool) {
	adj := map[int][]int{}
	for _, e := range w.Edges[firstEdge:] {
		adj[e.From] = append(adj[e.From], e.To)
	}
	seen := map[int]bool{}
	var names []string
	hasRPC, alternate := false, false
	var walk func(int)
	walk = func(id int) {
		if seen[id] {
			return
		}
		seen[id] = true
		n := w.Nodes[id-1]
		if n.RPC != "" {
			hasRPC = true
			text := n.Callee + " · " + n.RPC[strings.LastIndex(n.RPC, ".")+1:]
			if n.VersionNote != "" {
				alternate = true
				text += "（版本候选）"
			}
			names = append(names, text)
		}
		if n.Kind == "HTTP" && n.Callee != "" {
			hasRPC = true
			names = append(names, n.Callee+" · "+n.Text)
		}
		if n.Boundary != nil {
			names = append(names, n.Text+"（仅客户端）")
		}
		for _, to := range adj[id] {
			walk(to)
		}
	}
	walk(start)
	return names, hasRPC, alternate
}
