package analysis

import (
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// Flow nodes refer back to the original trace and source line. Zero is
// reserved internally for a missing continuation; exported IDs start at 1.
type BusinessFlow struct {
	Entry   int
	Nodes   []FlowNode
	Edges   []FlowLink
	Partial bool
}
type FlowNode struct {
	Database           *DatabaseQuery `json:",omitempty"`
	Steps              []int          `json:",omitempty"`
	SourceID           int            `json:",omitempty"`
	Details            []FlowNode     `json:",omitempty"`
	resume             int
	ID, Function, Line int
	Kind, Text         string
	Candidate          bool
}
type FlowLink struct {
	From, To int
	Label    string
}
type flowBuilder struct {
	stack   []int
	queries map[dbSite]*DatabaseQuery
	BusinessFlow
	graph          *CallGraph
	methods        []*method
	calls          []map[token.Pos][]CallEdge
	expand, active []bool
}
type flowFrame struct {
	*flowBuilder
	logicReader
	id, ret, brk, cont int
	names              map[string]string
}

func (b *flowFrame) node(n ast.Node, kind, text string, next int) int {
	id := len(b.Nodes) + 1
	if text == "" {
		text = "处理数据"
	}
	b.Nodes = append(b.Nodes, FlowNode{ID: id, Function: b.id, Line: b.f.line(n), Kind: kind, Text: text})
	b.link(id, next, "")
	return id
}
func (b *flowBuilder) link(from, to int, label string) {
	if to != 0 {
		b.Edges = append(b.Edges, FlowLink{from, to, label})
	}
}
func buildFlow(g *CallGraph, methods []*method) *BusinessFlow {
	n := len(methods)
	b := &flowBuilder{graph: g, methods: methods, expand: make([]bool, n), active: make([]bool, n), calls: make([]map[token.Pos][]CallEdge, n)}
	incoming := make([][]int, n)
	var queue []int
	mark := func(i int) {
		if !b.expand[i] {
			b.expand[i] = true
			queue = append(queue, i)
		}
	}
	mark(0)
	for _, i := range g.Overview {
		mark(i)
	}
	for _, e := range g.Edges {
		if b.calls[e.From] == nil {
			b.calls[e.From] = map[token.Pos][]CallEdge{}
		}
		b.calls[e.From][e.pos] = append(b.calls[e.From][e.pos], e)
		incoming[e.To] = append(incoming[e.To], e.From)
		if e.RPC != "" {
			mark(e.To)
		}
	}
	b.discoverQueries(mark)
	// Preserve the ordinary Go calls between an HTTP handler and each RPC.
	for i := 0; i < len(queue); i++ {
		for _, p := range incoming[queue[i]] {
			mark(p)
		}
	}
	// A server may delegate to a differently named business method.
	// Limit this heuristic to direct actions at HTTP and service boundaries;
	// utility packages often contain their own unrelated decision trees.
	boundaries := map[int]bool{0: true}
	for _, e := range g.Edges {
		if e.RPC != "" {
			boundaries[e.To] = true
		}
	}
	for _, e := range g.Edges {
		if !boundaries[e.From] || g.Nodes[e.From].Repo != g.Nodes[e.To].Repo {
			continue
		}
		name := methods[e.To].decl.Name.Name
		if strings.HasPrefix(name, "New") || strings.Contains(strings.ToLower(name), "error") {
			continue
		}
		for _, s := range g.Logic[e.To].Steps {
			if s.Kind == "如果" || s.Kind == "选择" || s.Kind == "循环" || s.Kind == "遍历" {
				mark(e.To)
				break
			}
		}
	}
	b.Partial = g.Truncated
	first := b.function(0, 0)
	title := g.Nodes[0].Name
	if g.API != nil {
		title = g.API.Method + " " + g.API.Path
	}
	root := &flowFrame{flowBuilder: b, logicReader: logicReader{f: methods[0].src}}
	b.Entry = root.node(methods[0].decl, "入口", title, first)
	b.compact()
	return &b.BusinessFlow
}

// Number reachable nodes in traversal order. Code following unconditional
// returns and unused continuations must not appear as detached fragments.
func (b *flowBuilder) compact() {
	adj := make([][]FlowLink, len(b.Nodes)+1)
	for _, e := range b.Edges {
		adj[e.From] = append(adj[e.From], e)
	}
	ids := map[int]int{b.Entry: 1}
	queue := []int{b.Entry}
	var nodes []FlowNode
	var edges []FlowLink
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		node := b.Nodes[id-1]
		node.ID = i + 1
		nodes = append(nodes, node)
		for _, e := range adj[id] {
			if ids[e.To] == 0 {
				queue = append(queue, e.To)
				ids[e.To] = len(queue)
			}
			e.From = i + 1
			e.To = ids[e.To]
			edges = append(edges, e)
		}
	}
	for i := range nodes {
		nodes[i].resume = ids[nodes[i].resume]
	}
	b.Nodes, b.Edges, b.Entry = nodes, edges, 1
}

func (b *flowBuilder) function(id, ret int) int {
	m := b.methods[id]
	b.stack = append(b.stack, id)
	defer func() { b.stack = b.stack[:len(b.stack)-1] }()
	b.active[id] = true
	defer func() { b.active[id] = false }()
	a := &flowFrame{flowBuilder: b, id: id, ret: ret, logicReader: logicReader{f: m.src, comments: map[int]string{}}, names: map[string]string{}}
	for _, c := range m.src.tree.Comments {
		if c.Pos() > m.decl.End() {
			break
		}
		if c.Pos() > m.decl.Pos() {
			a.comments[m.src.line(c)] = strings.TrimSpace(c.Text())
		}
	}
	list := m.decl.Body.List
	if id == 0 && len(list) > 0 {
		if r, ok := list[len(list)-1].(*ast.ReturnStmt); ok && len(r.Results) == 1 {
			if closure, ok := r.Results[0].(*ast.FuncLit); ok {
				list = append(slices.Clone(list[:len(list)-1]), closure.Body.List...)
			}
		}
	}
	for _, st := range list {
		if v, ok := st.(*ast.AssignStmt); ok && len(v.Lhs) > 0 && len(v.Rhs) == 1 {
			if c, ok := v.Rhs[0].(*ast.CallExpr); ok && shortName(c.Fun) == "Parse" && len(c.Args) == 2 {
				if s, ok := c.Fun.(*ast.SelectorExpr); ok && m.src.imports[ident(s.X)] == "time" {
					a.names[ident(v.Lhs[0])] = "请求日期"
				}
			}
		}
	}
	next := ret
	if id == 0 {
		next = a.node(m.decl.Body, "结束", "结束请求处理", 0)
	}
	return a.block(list, next)
}

func (b *flowFrame) condition(s *ast.IfStmt) (string, bool) {
	text := b.phrase(s.Cond)
	lookup := false
	if a, ok := s.Init.(*ast.AssignStmt); ok && len(a.Lhs) == 2 && len(a.Rhs) == 1 && ident(a.Lhs[0]) == "_" {
		if ix, ok := a.Rhs[0].(*ast.IndexExpr); ok {
			key := ident(a.Lhs[1])
			test := b.raw(s.Cond)
			if key == test || "!"+key == test {
				op := "包含"
				if test != key {
					op = "不包含"
				}
				text = b.phrase(ix.X) + "是否" + op + b.phrase(ix.Index)
				lookup = true
			}
		}
	}
	if note := b.comments[b.f.line(s)]; note != "" {
		if strings.HasPrefix(note, "判断是否") {
			return strings.TrimPrefix(note, "判断"), lookup
		}
		text = note + "（" + text + "）"
	}
	return text, lookup
}

func (b *flowFrame) block(list []ast.Stmt, next int) int {
	for i := len(list) - 1; i >= 0; i-- {
		s := list[i]
		if loop, ok := s.(*ast.ForStmt); ok {
			if summary := b.calendarCount(list[:i], loop); summary != "" {
				guard := loop.Body.List[0].(*ast.IfStmt)
				name := words(shortName(guard.Cond.(*ast.CallExpr).Fun))
				next = b.node(loop, "统计", "从当天回溯至月初（含首尾），统计满足「"+strings.TrimPrefix(name, "是否")+"」的天数", next)
				i -= 2
				continue
			}
		}
		if r, ok := s.(*ast.ReturnStmt); ok && i > 0 && len(r.Results) > 0 {
			if a, ok := list[i-1].(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && ident(a.Lhs[0]) != "" && b.raw(a.Lhs[0]) == b.raw(r.Results[0]) {
				if _, ok := bare(a.Rhs[0]).(*ast.CompositeLit); ok && (a.Tok == token.ASSIGN || a.Tok == token.DEFINE) {
					copy := *r
					copy.Results = slices.Clone(r.Results)
					copy.Results[0] = a.Rhs[0]
					s = &copy
					i--
				}
			}
		}
		next = b.statement(s, next)
	}
	return next
}

func (b *flowFrame) statement(st ast.Stmt, next int) int {
	if st == nil {
		return next
	}
	if len(b.Nodes) >= 1200 {
		b.Partial = true
		return next
	}
	switch s := st.(type) {
	case *ast.BlockStmt:
		return b.block(s.List, next)
	case *ast.IfStmt:
		text, lookup := b.condition(s)
		yes := b.block(s.Body.List, next)
		no := b.statement(s.Else, next)
		if yes == no {
			if a, ok := s.Init.(*ast.AssignStmt); ok && len(a.Rhs) == 1 {
				if _, ok := a.Rhs[0].(*ast.TypeAssertExpr); ok {
					return next
				}
			}
			if s.Init == nil {
				if _, call := s.Cond.(*ast.CallExpr); !call {
					return next
				}
			}
		}
		if a, ok := s.Init.(*ast.AssignStmt); ok && len(a.Rhs) == 1 && len(a.Lhs) == 2 && ident(a.Lhs[1]) == ident(s.Cond) {
			if _, ok := a.Rhs[0].(*ast.TypeAssertExpr); ok {
				text = "是否匹配指定的" + words(shortName(a.Rhs[0].(*ast.TypeAssertExpr).Type)) + "类型"
				lookup = true
			}
		}
		choice := b.test(s.Cond, text, yes, no)
		if !lookup {
			return b.statement(s.Init, choice)
		}
		return choice
	case *ast.ForStmt, *ast.RangeStmt:
		var body *ast.BlockStmt
		var init, post ast.Stmt
		var cond ast.Expr
		text := "继续循环"
		if v, ok := s.(*ast.ForStmt); ok {
			body, init, post, cond = v.Body, v.Init, v.Post, v.Cond
			if cond != nil {
				text = b.phrase(cond)
			}
		} else {
			v := s.(*ast.RangeStmt)
			body = v.Body
			text = "遍历" + b.phrase(v.X) + "，还有下一项吗"
		}
		head := b.node(st, "循环", text, 0)
		top := head
		if cond != nil {
			top = b.callsIn(cond, head)
		}
		inner := *b
		inner.brk = next
		inner.cont = b.statement(post, top)
		b.link(head, inner.block(body.List, inner.cont), "是")
		if _, ok := s.(*ast.RangeStmt); ok || cond != nil {
			b.link(head, next, "否")
		}
		return b.statement(init, top)
	case *ast.SwitchStmt:
		title := "按条件选择"
		if s.Tag != nil {
			title = "根据" + b.phrase(s.Tag) + "选择"
		}
		head := b.node(s, "判断", title, 0)
		inner := *b
		inner.brk = next
		fallback := false
		for _, cl := range s.Body.List {
			c := cl.(*ast.CaseClause)
			var labels []string
			for _, e := range c.List {
				labels = append(labels, b.phrase(e))
			}
			if len(labels) == 0 {
				labels = append(labels, "其他")
				fallback = true
			}
			b.link(head, inner.block(c.Body, next), strings.Join(labels, "或"))
		}
		if !fallback {
			b.link(head, next, "其他")
		}
		return b.statement(s.Init, head)
	case *ast.BranchStmt:
		if s.Label == nil {
			if s.Tok == token.BREAK && b.brk != 0 {
				return b.node(s, "跳转", "结束当前循环或分支", b.brk)
			}
			if s.Tok == token.CONTINUE && b.cont != 0 {
				return b.node(s, "跳转", "跳过当前项", b.cont)
			}
		}
		b.Partial = true
		return b.node(s, "待核实", "控制跳转："+b.raw(s), next)
	case *ast.ReturnStmt:
		parts := []string{}
		for _, v := range s.Results {
			if ident(v) != "nil" {
				parts = append(parts, b.phrase(v))
			}
		}
		title := strings.Join(parts, "，")
		if title == "" {
			title = "结束当前处理"
		}
		kind := "返回"
		if b.id == 0 {
			kind = "结束"
		}
		if len(s.Results) > 1 && ident(s.Results[0]) == "nil" && ident(s.Results[1]) != "nil" {
			kind = "异常"
		}
		if len(s.Results) == 1 && ident(s.Results[0]) == "nil" {
			title = "返回空值"
		}
		if len(s.Results) == 0 && b.id != 0 {
			return b.ret
		}
		out := b.node(s, kind, title, b.ret)
		return b.callsIn(s, out)
	case *ast.AssignStmt:
		if len(s.Rhs) == 1 && len(s.Lhs) == 2 {
			if ix, ok := s.Rhs[0].(*ast.IndexExpr); ok {
				return b.node(s, "处理", "按"+b.phrase(ix.Index)+"查找"+b.phrase(ix.X)+"，记录是否存在", next)
			}
		}
		if len(s.Rhs) == 1 {
			if c, ok := s.Rhs[0].(*ast.CallExpr); ok {
				if result := b.inline(c, next); result != next {
					return b.callsInArgs(c, result)
				}
				if b.logCall(c) {
					return b.callsInArgs(c, b.node(s, "日志", "记录日志 · "+shortName(c.Fun), next))
				}
				if quiet(c) {
					return b.callsInArgs(c, next)
				}
				if ident(c.Fun) == "make" {
					return next
				}
				return b.callsInArgs(c, b.node(s, "处理", b.phrase(c), next))
			}
			if len(s.Lhs) == 1 {
				if ix, ok := s.Lhs[0].(*ast.IndexExpr); ok {
					if lit, ok := s.Rhs[0].(*ast.CompositeLit); ok && len(lit.Elts) == 0 {
						return b.node(s, "处理", "将"+b.phrase(ix.Index)+"记入"+b.phrase(ix.X), next)
					}
				}
				if s.Tok != token.ASSIGN && s.Tok != token.DEFINE {
					return b.callsIn(s, b.node(s, "处理", b.raw(s), next))
				}
				if _, ok := s.Rhs[0].(*ast.Ident); ok && ident(s.Lhs[0]) == "_" {
					return next
				}
				return b.callsIn(s, b.node(s, "处理", "将"+b.phrase(s.Lhs[0])+"设为"+b.phrase(s.Rhs[0]), next))
			}
		}
	case *ast.ExprStmt:
		if c, ok := s.X.(*ast.CallExpr); ok {
			if result := b.inline(c, next); result != next {
				return b.callsInArgs(c, result)
			}
			if b.logCall(c) {
				return b.callsInArgs(c, b.node(s, "日志", "记录日志 · "+shortName(c.Fun), next))
			}
			if quiet(c) {
				return b.callsInArgs(c, next)
			}
			return b.callsInArgs(c, b.node(s, "处理", b.phrase(c), next))
		}
	case *ast.IncDecStmt:
		op := "加一"
		if s.Tok == token.DEC {
			op = "减一"
		}
		return b.node(s, "处理", b.phrase(s.X)+op, next)
	case *ast.DeclStmt:
		d, ok := s.Decl.(*ast.GenDecl)
		if ok {
			for _, sp := range d.Specs {
				if v, ok := sp.(*ast.ValueSpec); ok && len(v.Values) > 0 {
					return b.callsIn(s, b.node(s, "处理", "初始化"+words(v.Names[0].Name), next))
				}
			}
		}
		return next
	case *ast.GoStmt, *ast.DeferStmt, *ast.SelectStmt, *ast.TypeSwitchStmt, *ast.LabeledStmt:
		b.Partial = true
		return b.node(st, "待核实", "异步、延迟或复杂分支，需核对执行顺序", next)
	}
	return b.callsIn(st, b.node(st, "处理", b.raw(st), next))
}

func (b *flowFrame) logCall(c *ast.CallExpr) bool {
	name := shortName(c.Fun)
	return (isLog(name) || name == "Println" || name == "Printf" || name == "Print") && strings.Contains(strings.ToLower(b.raw(c.Fun)), "log")
}
func quiet(c *ast.CallExpr) bool {
	name := shortName(c.Fun)
	return strings.HasPrefix(name, "New") && len([]rune(name)) > 3 && []rune(name)[3] >= 'A' && []rune(name)[3] <= 'Z'
}
func (b *flowFrame) callsInArgs(c *ast.CallExpr, next int) int {
	for i := len(c.Args) - 1; i >= 0; i-- {
		next = b.callsIn(c.Args[i], next)
	}
	return b.callsIn(c.Fun, next)
}
func (b *flowFrame) callsIn(n ast.Node, next int) int {
	var calls []*ast.CallExpr
	ast.Inspect(n, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			calls = append(calls, v)
			return false
		}
		return true
	})
	for i := len(calls) - 1; i >= 0; i-- {
		next = b.callsInArgs(calls[i], b.inline(calls[i], next))
	}
	return next
}
func (b *flowFrame) inline(c *ast.CallExpr, next int) int {
	if q := b.queries[dbSite{b.id, c.Lparen}]; q != nil {
		id := b.node(c, "数据库查询", q.summary(), next)
		copyQuery := *q
		path := []string{}
		if b.graph.API != nil {
			path = append(path, b.graph.API.Method+" "+b.graph.API.Path)
		}
		for i, fn := range b.stack {
			if i > 0 {
				for _, e := range b.graph.Edges {
					if e.From == b.stack[i-1] && e.To == fn && e.RPC != "" {
						path = append(path, "gRPC · "+e.RPC)
						break
					}
				}
			}
			path = append(path, b.graph.Nodes[fn].Name)
		}
		copyQuery.Path = path
		b.Nodes[id-1].Database = &copyQuery
		for _, edge := range b.calls[b.id][c.Lparen] {
			copyQuery.Path = append(copyQuery.Path, b.graph.Nodes[edge.To].Name)
			if edge.Candidate {
				b.Nodes[id-1].Candidate = true
			}
		}
		return id
	}
	var starts []int
	for _, e := range b.calls[b.id][c.Lparen] {
		if !b.expand[e.To] || b.active[e.To] || len(b.Nodes) >= 1200 {
			if b.active[e.To] || len(b.Nodes) >= 1200 {
				b.Partial = true
			}
			continue
		}
		title := words(b.methods[e.To].decl.Name.Name)
		kind := "业务处理"
		if e.RPC != "" {
			title = e.RPC + " · " + title
			kind = "gRPC"
		}
		before := len(b.Nodes)
		entry := b.function(e.To, next)
		start := b.node(c, kind, title, entry)
		b.Nodes[start-1].Candidate = e.Candidate
		if kind == "业务处理" && validationCall(shortName(c.Fun)) && !slices.ContainsFunc(b.Nodes[before:start-1], func(n FlowNode) bool {
			return n.Database != nil || n.Kind == "gRPC" || n.Kind == "候选" || n.Kind == "待核实"
		}) {
			b.Nodes[start-1].resume = next
		}
		starts = append(starts, start)
	}
	if len(starts) == 0 {
		return next
	}
	if len(starts) == 1 {
		return starts[0]
	}
	choice := b.node(c, "候选", "运行时选择具体实现", 0)
	for _, id := range starts {
		b.link(choice, id, "候选")
	}
	return choice
}

func isBooleanTable(rows []LogicStep) bool {
	for _, r := range rows {
		if r.Text != "是" && r.Text != "否" {
			return false
		}
	}
	return true
}

// Preserve short-circuit evaluation and route each predicate result to
// the matching arm of the caller instead of duplicating its condition.
func (b *flowFrame) test(e ast.Expr, text string, yes, no int) int {
	if x, ok := e.(*ast.BinaryExpr); ok {
		switch x.Op {
		case token.LAND:
			return b.test(x.X, b.phrase(x.X), b.test(x.Y, b.phrase(x.Y), yes, no), no)
		case token.LOR:
			return b.test(x.X, b.phrase(x.X), yes, b.test(x.Y, b.phrase(x.Y), yes, no))
		}
	}
	if x, ok := e.(*ast.UnaryExpr); ok && x.Op == token.NOT {
		if _, ok := x.X.(*ast.CallExpr); ok {
			return b.test(x.X, b.phrase(x.X), no, yes)
		}
	}
	if c, ok := e.(*ast.CallExpr); ok {
		calls := b.calls[b.id][c.Lparen]
		if len(calls) == 1 && b.expand[calls[0].To] && !b.active[calls[0].To] && calls[0].RPC == "" {
			id := calls[0].To
			rows := b.graph.Logic[id].Decisions
			if len(rows) > 0 && isBooleanTable(rows) && !b.containsDispatch(id) {
				dest := func(v string) int {
					if v == "是" {
						return yes
					}
					return no
				}
				start := dest(rows[len(rows)-1].Text)
				for i := len(rows) - 2; i >= 0; i-- {
					row := rows[i]
					label := strings.SplitN(row.Kind, " · ", 2)[0]
					b.Nodes = append(b.Nodes, FlowNode{ID: len(b.Nodes) + 1, Function: id, Line: row.Line, Kind: "判断", Text: "是否满足：" + label})
					node := len(b.Nodes)
					b.link(node, dest(row.Text), "是")
					b.link(node, start, "否")
					start = node
				}
				choice := b.node(c, "判定规则", text, start)
				b.Nodes[choice-1].Candidate = calls[0].Candidate
				return b.callsInArgs(c, choice)
			}
		}
	}
	choice := b.node(e, "判断", text, 0)
	b.link(choice, yes, "是")
	b.link(choice, no, "否")
	return b.callsIn(e, choice)
}

func (b *flowBuilder) containsDispatch(id int) bool {
	for _, calls := range b.calls[id] {
		for _, e := range calls {
			if b.expand[e.To] {
				return true
			}
		}
	}
	return false
}

func validationCall(name string) bool {
	switch strings.ToLower(name) {
	case "validaterequest", "validateinput", "validateparams", "validateparameters", "checkparams", "bindrequest", "parserequest", "validatereq":
		return true
	}
	return false
}
