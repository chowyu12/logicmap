package analysis

import "strings"

// Contract short, single-entry detours and transport steps. Keep the original
// core membership so opening a stage restores the exact decision edges.
func (f *BusinessFlow) compactStages() {
	if len(f.Nodes) < 5 {
		return
	}
	out := make([][]FlowLink, len(f.Nodes)+1)
	in := make([]int, len(out))
	for _, e := range f.Edges {
		out[e.From] = append(out[e.From], e)
		in[e.To]++
	}
	groups := make([]int, len(out))
	var nodes []FlowNode
	for _, v := range f.Nodes {
		if groups[v.ID] != 0 {
			continue
		}
		id := len(nodes) + 1
		groups[v.ID] = id
		tail := v.ID
		absorb := func(x FlowNode) {
			groups[x.ID] = id
			v.Steps = append(v.Steps, x.Steps...)
			v.Candidate = v.Candidate || x.Candidate
		}
		// An optional assignment has only one local arm and rejoins the
		// unchanged path. No RPC, storage operation or return may be folded here.
		if v.Kind == "判断" && len(out[tail]) == 2 {
			for j, e := range out[tail] {
				x := f.Nodes[e.To-1]
				join := out[tail][1-j].To
				if x.ServiceLane != v.ServiceLane || e.Label != "是" || x.Kind != "业务处理" || in[x.ID] != 1 || groups[x.ID] != 0 || len(out[x.ID]) != 1 || out[x.ID][0].To != join || join == v.ID {
					continue
				}
				absorb(x)
				cond := strings.TrimSuffix(strings.TrimPrefix(v.Text, "判断"), "。")
				if _, tail, ok := strings.Cut(cond, "，判断"); ok {
					cond = tail
				}
				cond = conditionLabel(cond)
				v.Text = "若" + cond + "，则" + x.Text
				v.Kind = "条件处理"
				break
			}
		}
		for len(out[tail]) == 1 {
			next := out[tail][0].To
			x := f.Nodes[next-1]
			if x.ServiceLane != v.ServiceLane || groups[next] != 0 || in[next] != 1 || out[tail][0].Label != "" {
				break
			}
			switch {
			case v.Kind == "业务处理" && (x.Resource != nil || x.Database != nil):
				steps := v.Steps
				candidate := v.Candidate
				v = x
				v.Steps = steps
				v.Candidate = candidate
			case (v.Database != nil || v.Resource != nil) && x.Kind == "返回结果" && len(out[next]) == 1:
				// Client result forwarding stays in the resource's expandable steps.
				if !strings.Contains(x.Text, "最后插入编号") && !strings.Contains(x.Text, "文件") && x.Text != "返回错误。" && x.Text != "返回正文。" {
					goto done
				}
			case v.Kind == "返回结果" && x.Kind == "返回结果" && (v.Text == x.Text || strings.Contains(v.Text, "已写入数量") && strings.Contains(x.Text, "已写入数量")):
			case v.Kind == "业务处理" && x.Kind == "业务处理" && len([]rune(v.Text+x.Text)) < 55:
				v.Text = strings.TrimSuffix(v.Text, "。") + "，再" + x.Text

			default:
				goto done
			}
			absorb(x)
			tail = next
		}
	done:
		v.ID = id
		nodes = append(nodes, v)
	}
	seen := map[FlowLink]bool{}
	var links []FlowLink
	for _, e := range f.Edges {
		from, to := groups[e.From], groups[e.To]
		if from == to && e.From != e.To {
			continue
		}
		if nodes[from-1].Kind == "条件处理" {
			e.Label = ""
		}
		e.From, e.To = from, to
		if !seen[e] {
			links = append(links, e)
			seen[e] = true
		}
	}
	f.Entry = groups[f.Entry]
	f.Nodes = nodes
	f.Edges = links
}

// In long traces keep a decision and its short, local outcomes together.
// Both arms must have a single entry. Only contract when they share the same
// continuation or one is a terminal error. Storage and RPC are always anchors.
func (f *BusinessFlow) foldOutcomes() {
	if len(f.Nodes) < 12 {
		return
	}
	for pass := 0; pass < 3; pass++ {
		n := len(f.Nodes)
		out := make([][]FlowLink, n+1)
		in := make([]int, n+1)
		for _, e := range f.Edges {
			out[e.From] = append(out[e.From], e)
			in[e.To]++
		}
		owner := make([]int, n+1)
		for i := 1; i <= n; i++ {
			owner[i] = i
		}
		for i := range f.Nodes {
			a := &f.Nodes[i]
			if owner[a.ID] != a.ID {
				continue
			}
			absorb := func(v FlowNode) {
				owner[v.ID] = a.ID
				a.Steps = append(a.Steps, v.Steps...)
				a.Candidate = a.Candidate || v.Candidate
			}
			edges := out[a.ID]
			if len(edges) == 1 && edges[0].Label == "" {
				b := f.Nodes[edges[0].To-1]
				if b.ServiceLane != a.ServiceLane || b.ID <= a.ID || in[b.ID] != 1 || len(out[b.ID]) != 1 || b.Resource != nil || b.Database != nil {
					continue
				}
				if (a.Resource != nil || a.Database != nil) && (b.Kind == "返回结果" || b.Kind == "业务处理" && len([]rune(b.Text)) < 24) {
					if b.Kind == "业务处理" || strings.Contains(b.Text, "全部明细") {
						a.Text = strings.TrimSuffix(a.Text, "。") + "，" + b.Text
					}
					absorb(b)
				} else if (a.Kind == "业务处理" || a.Kind == "返回结果") && (b.Kind == "业务处理" || b.Kind == "条件处理" || b.Kind == "返回结果") && len([]rune(a.Text+b.Text)) <= 45 {
					a.Text = strings.TrimSuffix(a.Text, "。") + "，" + b.Text
					absorb(b)
				}
				continue
			}
			if a.Kind != "判断" || len(edges) != 2 || edges[0].Label != "是" || edges[1].Label != "否" {
				continue
			}
			x, y := f.Nodes[edges[0].To-1], f.Nodes[edges[1].To-1]
			if x.ID == y.ID || x.ID == a.ID || y.ID == a.ID {
				continue
			}
			local := func(v FlowNode) bool {
				return v.ServiceLane == a.ServiceLane && v.ID > a.ID && in[v.ID] == 1 && (v.Kind == "返回结果" || v.Kind == "业务处理" || v.Kind == "条件处理" || v.Kind == "异常")
			}
			cond := conditionLabel(a.Text)
			switch {
			case local(x) && x.Kind == "异常" && len(out[x.ID]) == 0:
				a.Text = conditionalCaption(cond, x.Text)
				absorb(x)
			case local(x) && len(out[x.ID]) == 1 && out[x.ID][0].To == y.ID:
				a.Text = conditionalCaption(cond, x.Text)
				absorb(x)
			case local(x) && local(y) && len(out[x.ID]) == 1 && len(out[y.ID]) == 1 && out[x.ID][0].To == out[y.ID][0].To:
				a.Text = "若" + cond + "，则" + strings.TrimSuffix(x.Text, "。") + "，否则" + y.Text
				absorb(x)
				absorb(y)
			default:
				continue
			}
			a.Kind = "条件处理"
		}
		ids := make([]int, n+1)
		var nodes []FlowNode
		for _, v := range f.Nodes {
			if owner[v.ID] == v.ID {
				ids[v.ID] = len(nodes) + 1
				v.ID = len(nodes) + 1
				nodes = append(nodes, v)
			}
		}
		if len(nodes) == n {
			return
		}
		seen := map[FlowLink]bool{}
		var links []FlowLink
		for _, e := range f.Edges {
			from, to := ids[owner[e.From]], ids[owner[e.To]]
			if from == to && e.From != e.To {
				continue
			}
			if nodes[from-1].Kind == "条件处理" {
				e.Label = ""
			}
			e.From, e.To = from, to
			if !seen[e] {
				links = append(links, e)
				seen[e] = true
			}
		}
		f.Entry = ids[owner[f.Entry]]
		f.Nodes = nodes
		f.Edges = links
	}
}

func conditionLabel(s string) string {
	s = strings.TrimSuffix(strings.TrimPrefix(s, "判断"), "。")
	if _, cond, ok := strings.Cut(s, "，判断"); ok {
		s = cond
	}
	// The compacted arms already state the effect of the guard.
	if predicate, _, ok := strings.Cut(s, "，"); ok && (strings.HasSuffix(predicate, "是否失败") || strings.HasSuffix(predicate, "是否成功")) {
		s = predicate
	}
	return strings.ReplaceAll(s, "是否", "")
}
func conditionalCaption(cond, action string) string {
	if strings.HasPrefix(action, "若") {
		return "若" + cond + "且" + strings.TrimPrefix(action, "若")
	}
	return "若" + cond + "，则" + action
}
