package analysis

import (
	"slices"
	"strings"
)

// CoreFlow contracts technical steps onto their nearest visible stage. The
// full graph remains untouched, including both arms of every error check.
func (f *BusinessFlow) CoreFlow() *BusinessFlow {
	n := len(f.Nodes)
	out := make([][]FlowLink, n+1)
	in := make([][]int, n+1)
	for _, e := range f.Edges {
		out[e.From] = append(out[e.From], e)
		in[e.To] = append(in[e.To], e.From)
	}
	skip := make([]int, n+1)
	conditional := map[int]string{}
	rpcNames := map[string]bool{}
	for _, v := range f.Nodes {
		if v.Kind == "gRPC" {
			_, name, _ := strings.Cut(v.Text, " · ")
			rpcNames[name] = true
		}
	}
	// Only fold a failure arm when it terminates or rejoins the caller.
	// A retry, fallback RPC or business operation must stay visible.
	for _, v := range f.Nodes {
		id := v.ID
		// The callee body follows immediately. Keep this wrapper in Details
		// instead of restating the technical function name as a business action.
		if v.Kind == "业务处理" && !v.Candidate && len(out[id]) == 1 && v.resume == 0 && f.Nodes[out[id][0].To-1].Function != v.Function {
			skip[id] = out[id][0].To
			continue
		}
		if v.Candidate {
			continue
		}
		if v.resume != 0 {
			skip[id] = v.resume
			continue
		}
		if len(out[id]) == 1 && (routine(v) || v.Kind == "业务处理" && rpcNames[v.Text]) {
			skip[id] = out[id][0].To
		}
		if v.Kind != "判断" || len(out[id]) != 2 || out[id][0].Label != "是" || out[id][1].Label != "否" {
			continue
		}
		failed, ok := out[id][0].To, out[id][1].To
		guard := v.Guard
		if guard == "" {
			guard = v.Text
		}
		switch guard {
		case "failure", "上一步是否出错":
		case "success", "上一步是否成功", "校验请求", "校验参数", "参数有效":
			failed, ok = ok, failed
		default:
			// Only explicit invalid-input exits count as parameter guards.
			// Domain rejections such as insufficient stock remain results.
			failure := f.Nodes[failed-1]
			if failure.Kind != "异常" || !strings.HasPrefix(failure.Text, "参数无效") {
				continue
			}
		}
		if v.optional != "" && f.optionalJoin(v, failed, ok, out, in) {
			skip[id] = ok
			conditional[ok] = v.optional
			continue
		}
		validation := len(in[id]) == 1 && strings.HasPrefix(f.Nodes[in[id][0]-1].Text, "校验")
		if f.failureOnly(failed, ok, out, in, (v.Guard != "" || strings.HasPrefix(guard, "上一步")) && !validation) {
			skip[id] = ok
		}
	}
	// Follow success continuations, retaining a loop head even if its whole
	// body consists of administrative steps.
	resolve := func(i int) int {
		for k := 0; skip[i] != 0; k++ {
			if k >= n {
				skip[i] = 0
				break
			}
			i = skip[i]
		}
		return i
	}
	titles := map[int]string{}
	// Group a short linear run of actions. Keep every action in the
	// caption and never cross a join, a decision or a function boundary.
	for _, v := range f.Nodes {
		if v.Kind != "处理" || v.Candidate || skip[v.ID] != 0 || conditional[v.ID] != "" {
			continue
		}
		text := v.Text
		current := v.ID
		for k := 0; k < 2 && len(out[current]) == 1; k++ {
			id := out[current][0].To
			next := f.Nodes[id-1]
			if conditional[id] != "" || len(in[id]) != 1 || len(out[id]) != 1 || skip[id] != 0 || next.Kind != "处理" || next.Function != v.Function || next.Candidate || id <= current || len([]rune(text+next.Text)) > 48 {
				break
			}
			text += " → " + next.Text
			skip[id] = out[id][0].To
			current = id
		}
		titles[v.ID] = text
	}
	core := &BusinessFlow{Entry: 1, Partial: f.Partial, Reasons: f.Reasons}
	ids := make([]int, n+1)
	queue := []int{f.Entry}
	ids[f.Entry] = 1
	for i := 0; i < len(queue); i++ {
		id := queue[i]
		v := f.Nodes[id-1]
		if text := conditional[id]; text != "" {
			v.Text = text
			v.optional = text
		} else if text := titles[id]; text != "" {
			v.Text = text
		}
		v.SourceID = id
		v.ID = i + 1
		core.Nodes = append(core.Nodes, v)
		for _, e := range out[id] {
			// An explicit failure result must not follow the caller's
			// success continuation when that guard is contracted.
			if v.Kind == "异常" && skip[e.To] != 0 && f.Nodes[e.To-1].Kind == "判断" {
				continue
			}
			target := resolve(e.To)
			if ids[target] == 0 {
				queue = append(queue, target)
				ids[target] = len(queue)
			}
			core.Edges = append(core.Edges, FlowLink{From: i + 1, To: ids[target], Label: e.Label})
		}
	}
	// Assign hidden regions once, stopping at visible joins. Details retain
	// their original IDs so a single click can locate the exact full path.
	owner := slices.Clone(ids)
	for i, id := range queue {
		pending := []int{id}
		for j := 0; j < len(pending); j++ {
			for _, e := range out[pending[j]] {
				if owner[e.To] != 0 {
					continue
				}
				owner[e.To] = i + 1
				pending = append(pending, e.To)
				core.Nodes[i].Details = append(core.Nodes[i].Details, f.Nodes[e.To-1])
			}
		}
	}
	core.markTransfers()
	return core
}

func routine(v FlowNode) bool {
	switch v.Kind {
	case "日志", "跳转", "清理", "字段读取":
		return true
	case "返回":
		return v.Text == "响应，错误" || v.Text == "响应，转换服务错误"
	case "处理", "业务处理":
		switch v.Text {
		case "解析请求参数", "处理字符串字段", "校验请求", "校验参数", "校验输入", "设置Content-Type", "转换服务错误", "格式化整数", "去除首尾字符空白", "初始化容器":
			return true
		}
		for _, prefix := range []string{"select ", "delete from ", "insert into ", "update "} {
			if strings.HasPrefix(strings.ToLower(v.Text), prefix) {
				return true
			}
		}
		return strings.HasPrefix(v.Text, "去除首尾字符") || strings.HasPrefix(v.Text, "读取 HTTP 头中的") || strings.HasPrefix(v.Text, "按年-月-日解析请求")
	}
	return false
}

func (f *BusinessFlow) failureOnly(start, ok int, out [][]FlowLink, in [][]int, errorCheck bool) bool {
	if start == ok {
		return false
	}
	// Multiple error classifications may share one return. A second visit
	// to a completed branch is safe, a back edge to an active one is a retry.
	const (
		visiting = 1
		done     = 2
	)
	seen := map[int]int{}
	var visit func(int) bool
	visit = func(id int) bool {
		if id == ok {
			return true
		}
		if seen[id] != 0 {
			return seen[id] == done
		}
		seen[id] = visiting
		v := f.Nodes[id-1]
		if flowBoundary(v) {
			return false
		}
		if v.resume != 0 {
			if !visit(v.resume) {
				return false
			}
			seen[id] = done
			return true
		}
		switch v.Kind {
		case "异常", "日志":
		case "结束":
			// A root function may return a business value on failure, for
			// example a cached response. Only discard a technical exit.
			if errorCheck && v.Text != "结束当前处理" && v.Text != "结束请求处理" && v.Text != "错误" && v.Text != "e" && v.Text != "返回空值" && v.Text != "转换服务错误" {
				return false
			}
		case "判断":
			// In err != nil && err != ErrNoRows the not-found branch can
			// share the normal continuation. Keep a distinct not-found result.
			shared := slices.ContainsFunc(out[id], func(e FlowLink) bool { return e.To == ok })
			if !strings.Contains(v.Text, "错误类型") && !(shared && (strings.Contains(v.Text, "未找到记录") || strings.Contains(v.Text, "未查到记录"))) {
				return false
			}
		case "返回":
			if !strings.Contains(v.Text, "错误") && v.Text != "e" {
				return false
			}
		case "处理":
			if !v.errorWrap && !strings.HasPrefix(v.Text, "写入响应") && v.Text != "转换服务错误" && v.Text != "错误信息" {
				return false
			}
		default:
			return false
		}
		for _, e := range out[id] {
			target := f.Nodes[e.To-1]
			if v.Kind == "异常" && len(in[e.To]) > 1 {
				continue
			}
			if (v.Kind == "异常" || v.Kind == "返回") && target.Function != v.Function {
				continue
			}
			if len(in[e.To]) > 1 && (target.Function != v.Function || target.Kind == "结束") {
				continue
			}
			if !visit(e.To) {
				return false
			}
		}
		seen[id] = done
		return true
	}
	return visit(start)
}

// Optional enrichment can be shown as one conditional step only when the
// log-only arm rejoins it immediately. Never contract a distinct return.
func (f *BusinessFlow) optionalJoin(v FlowNode, failed, ok int, out [][]FlowLink, in [][]int) bool {
	safe := func(id int) bool {
		n := f.Nodes[id-1]
		return n.Function == v.Function && !flowBoundary(n) && n.ServiceLane == v.ServiceLane
	}
	if !safe(ok) || !safe(failed) {
		return false
	}
	target := f.Nodes[ok-1]
	logJoins := func(id, join int) bool {
		return safe(id) && f.Nodes[id-1].Kind == "日志" && len(out[id]) == 1 && out[id][0].To == join
	}
	if target.Kind == "处理" && len(in[ok]) == 1 && len(out[ok]) == 1 {
		return logJoins(failed, out[ok][0].To)
	}
	// err != nil && !errors.Is(err, ErrNotFound), else if item != nil.
	if target.Kind != "判断" || !strings.HasSuffix(target.Text, "不等于空") || len(in[ok]) != 2 || len(out[ok]) != 2 || out[ok][1].Label != "否" {
		return false
	}
	check := f.Nodes[failed-1]
	return check.Kind == "判断" && check.Text == "是否未查到记录" && len(out[failed]) == 2 && out[failed][0].To == ok && out[failed][0].Label == "是" && logJoins(out[failed][1].To, out[ok][1].To)
}
