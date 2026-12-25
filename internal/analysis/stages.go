package analysis

import (
	"slices"
	"strings"
	"unicode"
)

// StageFlow partitions the core graph, keeping the core IDs for lossless
// expansion. A branch or a shared join is a boundary, not a source-order hint.
func (f *BusinessFlow) StageFlow(api *API) *BusinessFlow {
	count := len(f.Nodes)
	in, out := make([][]FlowLink, count+1), make([][]FlowLink, count+1)
	for _, e := range f.Edges {
		in[e.To] = append(in[e.To], e)
		out[e.From] = append(out[e.From], e)
	}
	stage := make([]int, count+1)
	result := &BusinessFlow{Entry: 1, Partial: f.Partial}
	// Only contract loops whose body has one entry and one continuation.
	// Early returns and service boundaries stay visible in the outer graph.
	loop := func(head int) []int {
		if len(out[head]) != 2 || out[head][1].Label != "否" {
			return nil
		}
		exit := out[head][1].To
		seen := map[int]bool{head: true}
		ids := []int{head}
		back := false
		for i := 0; i < len(ids); i++ {
			for _, e := range out[ids[i]] {
				if e.To == head {
					back = true
				}
				if e.To == exit || seen[e.To] {
					continue
				}
				v := f.Nodes[e.To-1]
				if v.Database != nil || stage[e.To] != 0 || v.Kind == "gRPC" || v.Kind == "候选" || v.Kind == "返回" || v.Kind == "待核实" || len(out[e.To]) == 0 {
					return nil
				}
				ids = append(ids, e.To)
				seen[e.To] = true
			}
		}
		if !back || exit == head {
			return nil
		}
		for _, id := range ids[1:] {
			for _, e := range in[id] {
				if !seen[e.From] {
					return nil
				}
			}
		}
		return ids
	}
	for _, first := range f.Nodes {
		if stage[first.ID] != 0 {
			continue
		}
		ids := []int{first.ID}
		if first.Kind == "循环" {
			if body := loop(first.ID); len(body) > 1 {
				ids = body
				exit := out[first.ID][1].To
				v := f.Nodes[exit-1]
				if v.Kind == "返回" && v.Text == "响应" && len(in[exit]) == 1 && v.Function == first.Function && stage[exit] == 0 {
					ids = append(ids, exit)
				}
			}
		} else if first.Kind == "业务处理" || first.Kind == "处理" || first.Kind == "返回" || first.Kind == "判定规则" {
			for len(ids) < 5 {
				tail := ids[len(ids)-1]
				if len(out[tail]) != 1 {
					break
				}
				id := out[tail][0].To
				if len(in[id]) != 1 || stage[id] != 0 || slices.Contains(ids, id) {
					break
				}
				v := f.Nodes[id-1]
				if first.Kind == "业务处理" && f.Nodes[tail-1].Kind == "业务处理" {
					_, action, _ := strings.Cut(v.Text, " · ")
					if v.Kind == "gRPC" && strings.EqualFold(action, first.Text) {
						ids = append(ids, id)
						break
					}
					if v.Kind == "业务处理" && strings.EqualFold(v.Text, first.Text) {
						ids = append(ids, id)
						continue
					}
				}
				if first.Kind == "返回" {
					if v.Kind != "结束" && !(v.Kind == "处理" && strings.HasPrefix(v.Text, "写入响应")) {
						break
					}
				} else if v.Kind != "处理" && v.Kind != "判断" && !(v.Kind == "结束" && strings.HasPrefix(first.Text, "写入响应")) {
					break
				}
				ids = append(ids, id)
			}
		}
		node := FlowNode{Database: first.Database, ID: len(result.Nodes) + 1, Function: first.Function, Line: first.Line, SourceID: first.SourceID, Steps: ids}
		var steps []FlowNode
		for _, id := range ids {
			stage[id] = node.ID
			v := f.Nodes[id-1]
			node.Candidate = node.Candidate || v.Candidate
			steps = append(steps, v)
		}
		node.Kind, node.Text = stageCaption(api, steps)
		node.Text = strings.TrimRight(node.Text, "。") + "。"
		result.Nodes = append(result.Nodes, node)
	}
	seenLinks := map[FlowLink]bool{}
	for _, e := range f.Edges {
		a, b := stage[e.From], stage[e.To]
		if a == b && len(result.Nodes[a-1].Steps) > 1 {
			continue
		}
		label := e.Label
		if result.Nodes[a-1].Kind == "批量处理" {
			label = ""
		}
		link := FlowLink{a, b, label}
		if !seenLinks[link] {
			seenLinks[link] = true
			result.Edges = append(result.Edges, link)
		}
	}
	return result
}

func purpose(api *API) string {
	if api == nil {
		return ""
	}
	title, _, _ := strings.Cut(strings.TrimSpace(api.Description), "\n")
	if strings.HasPrefix(title, "【") {
		if _, rest, ok := strings.Cut(title, "】"); ok {
			title = rest
		}
	}
	title, _, _ = strings.Cut(title, "。")
	if _, action, ok := strings.Cut(title, "；"); ok && action != "" {
		title = action
	}
	title, _, _ = strings.Cut(title, "，并返回")
	if !strings.ContainsFunc(title, func(r rune) bool { return unicode.Is(unicode.Han, r) }) || len([]rune(title)) > 60 {
		return ""
	}
	return strings.TrimSpace(title)
}

func listContract(api *API) (paged, count bool) {
	if api == nil {
		return
	}
	list := false
	for _, v := range api.ResponseFields {
		list = list || strings.HasPrefix(v.Type, "[]")
		if strings.EqualFold(v.Name, "total") && !strings.Contains(v.Comment, "金额") && !strings.Contains(v.Comment, "总额") {
			count = strings.Contains(v.Comment, "数") || strings.HasPrefix(v.Type, "int")
		}
	}
	for _, v := range api.RequestFields {
		switch strings.ToLower(v.Name) {
		case "page", "page_size", "offset", "pagesize", "page_no":
			paged = true
		}
	}
	return paged && list, count && list
}

func stageCaption(api *API, steps []FlowNode) (string, string) {
	first := steps[0]
	last := steps[len(steps)-1]
	name := purpose(api)
	paged, count := listContract(api)
	if last.Kind == "gRPC" {
		_, action, ok := strings.Cut(last.Text, " · ")
		if !ok {
			action = last.Text
		}
		if paged && strings.Contains(action, "列表") && strings.Contains(name, "查询") {
			return "gRPC", "调用下游服务，" + name
		}
		if strings.HasPrefix(action, "是否") {
			return "gRPC", "调用下游服务，判断" + action
		}
		return "gRPC", "调用下游服务执行“" + action + "”"
	}
	switch first.Kind {
	case "数据库查询":
		return first.Kind, first.Text
	case "入口":
		if api == nil {
			return "入口", "开始执行" + first.Text
		}
		if paged {
			return "接收请求", "接收列表查询请求，读取筛选条件和分页参数"
		}
		if name != "" {
			return "接收请求", "接收请求，准备" + name
		}
		return "接收请求", "接收 " + first.Text + " 请求"
	case "循环":
		if len(steps) == 1 {
			return "循环", "判断是否继续" + strings.TrimSuffix(first.Text, "，还有下一项吗")
		}
		action := ""
		for _, v := range steps[1:] {
			if strings.Contains(v.Text, "追加") {
				if strings.Contains(v.Text, "转换") {
					if last.Kind == "返回" {
						return "批量处理", "下游服务逐条转换查询结果，并返回明细列表"
					}
					if paged {
						return "批量处理", "将当前页的每条明细转换为接口所需的格式，组装返回列表"
					}
					return "批量处理", "逐条转换数据，组装列表"
				}
				action = v.Text
			}
			if v.Kind == "判断" && strings.ContainsAny(v.Text, "小大低高") {
				return "批量处理", "逐项检查" + v.Text + "是否成立，并按判断结果处理各项"
			}
		}
		if action == "" {
			action = steps[1].Text
		}
		return "批量处理", strings.TrimSuffix(first.Text, "，还有下一项吗") + "，逐项" + action
	case "返回", "结束":
		if first.Text == "结束请求处理" || first.Text == "结束当前处理" {
			return "结束", first.Text
		}
		if count && strings.Contains(first.Text, "总记录数") && strings.Contains(first.Text, "列表") {
			if paged {
				return "返回结果", "返回符合条件的总记录数和当前页的明细列表"
			}
			return "返回结果", "返回总记录数和明细列表"
		}
		if strings.HasPrefix(first.Text, "是") || strings.HasPrefix(first.Text, "不是") {
			return "返回结果", "返回判断结果“" + first.Text + "”"
		}
		return "返回结果", "返回" + strings.TrimPrefix(first.Text, "返回")
	case "异常":
		return "异常", "返回错误信息“" + first.Text + "”"
	case "统计":
		return "统计", first.Text
	case "候选", "待核实":
		return first.Kind, first.Text
	}
	var parts []string
	for _, v := range steps {
		text := strings.ReplaceAll(v.Text, " → ", "，再")
		switch v.Kind {
		case "判断":
			if strings.HasPrefix(text, "是否满足：") {
				text = "是否满足“" + strings.TrimPrefix(text, "是否满足：") + "”条件"
			}
			switch {
			case strings.HasPrefix(text, "校验"):
				text = "检查" + strings.TrimPrefix(text, "校验") + "是否通过校验"
			case strings.HasPrefix(text, "有"):
				text = "判断是否" + text
			case strings.HasPrefix(text, "锁定"):
				text = "判断能否" + text
			default:
				text = "判断" + text
			}
		case "结束":
			continue
		case "判定规则":
			if len(steps) > 1 {
				continue
			}
		case "业务处理":
			if len(steps) <= 2 && last.Kind != "判断" && name != "" && strings.Contains(text, "列表") && paged && strings.Contains(name, "查询") {
				return "查询数据", name
			}
			text = "执行“" + text + "”操作"
		case "处理":
			if text == "将响应设为总记录数" {
				text = "把符合条件的总记录数写入响应"
			}
			if strings.HasPrefix(text, "写入响应") {
				text = "将处理结果写入响应"
			}
			if first.Kind == "业务处理" && strings.EqualFold(v.Text, first.Text) {
				continue
			}
		}
		parts = append(parts, text)
	}
	kind := "业务处理"
	if last.Kind == "判断" {
		kind = "判断"
	}
	if len(parts) == 2 && parts[0] == "按分页参数和筛选条件查询记录" && parts[1] == "把符合条件的总记录数写入响应" {
		return "查询数据", "下游服务按条件查询当前页记录，并在响应中注明总记录数"
	}
	if strings.HasPrefix(first.Text, "按分页参数") {
		kind = "查询数据"
	}
	if strings.HasPrefix(first.Text, "写入响应") {
		kind = "返回结果"
	}
	return kind, strings.Join(parts, "，")
}
