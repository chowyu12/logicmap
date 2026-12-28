package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/chowyu12/logicmap/internal/analysis"
)

func queryLines(n analysis.FlowNode) []string {
	var lines []string
	if n.Database != nil {
		lines = append(lines, n.Database.FlowLines...)
	}
	for _, access := range n.Accesses {
		if access.Database != nil {
			lines = append(lines, access.Database.FlowLines...)
		}
	}
	return lines
}

// Mermaid accepts decimal entities. Keep source strings inside labels.
func flowEscape(s string) string {
	var out strings.Builder
	for _, c := range strings.Join(strings.Fields(s), " ") {
		if strings.ContainsRune("\"&<>#|`[]{}()\\%", c) {
			fmt.Fprintf(&out, "#%d;", c)
		} else {
			out.WriteRune(c)
		}
	}
	return out.String()
}
func writeFlow(w io.Writer, g analysis.CallGraph) error {
	if g.Flow == nil {
		return fmt.Errorf("没有可用的业务流程图")
	}
	var out strings.Builder
	out.WriteString("flowchart TD\n")
	if g.Flow.Partial {
		fmt.Fprintln(&out, "  %% 部分流程未解析", strings.Join(g.Flow.Reasons, "、"))
	}
	lanes := map[string][]analysis.FlowNode{}
	var order []string
	for _, node := range g.Flow.Nodes {
		if _, seen := lanes[node.ServiceLane]; !seen {
			order = append(order, node.ServiceLane)
		}
		lanes[node.ServiceLane] = append(lanes[node.ServiceLane], node)
	}
	for i, name := range order {
		if name != "" {
			fmt.Fprintf(&out, "  subgraph svc%d[\"%s\"]\n    direction TB\n", i, flowEscape(name))
		}
		for _, n := range lanes[name] {
			left, right := "[", "]"
			switch n.Kind {
			case "判断", "类型判断", "通道选择", "循环", "候选":
				left, right = "{", "}"
			case "入口", "结束":
				left, right = "([", "])"
			case "数据库查询", "数据库写入", "Redis", "对象存储":
				left, right = "[(", ")]"
			case "gRPC":
				left, right = "[[", "]]"
			}
			label := n.Kind + " · " + n.Text
			if n.HTTP != nil && n.HTTP.Route != nil {
				label += " · " + n.HTTP.Route.Status + " " + n.HTTP.Route.Host
			}
			for _, access := range n.Accesses {
				label += " · " + access.Text
			}
			if n.Callee != "" && n.Kind == "HTTP" {
				label = n.ServiceLane + " → " + n.Callee + " · " + label
			} else if n.Callee != "" {
				label = n.ServiceLane + " → " + n.Callee + " · " + n.RPC + " · " + label
			}
			if n.RPC != "" && len(n.Sources) > 1 {
				label += fmt.Sprintf(" · %d 处来源", len(n.Sources))
			}
			if len(n.Steps) > 0 {
				label = fmt.Sprintf("阶段 %d · %s", n.ID, label)
			}
			if len(n.Guards) > 0 {
				label += fmt.Sprintf(" · 前置检查 %d 项", len(n.Guards))
			}
			if len(n.Details) > 0 {
				label += fmt.Sprintf(" · 折叠 %d 步", len(n.Details))
			}
			if n.VersionNote != "" {
				label += "（版本候选）"
			} else if n.Candidate {
				label += "（候选）"
			}
			label = flowEscape(label)
			for _, line := range queryLines(n) {
				label += "<br/>" + flowEscape(line)
			}
			fmt.Fprintf(&out, "  n%d%s\"%s\"%s\n", n.ID, left, label, right)
		}
		if name != "" {
			out.WriteString("  end\n")
		}
	}
	for _, e := range g.Flow.Edges {
		label := e.Label
		if e.Outcome != "" {
			label += " · " + e.Outcome
		}
		if e.Task != "" {
			label += " · " + e.Task
		}
		arrow := "-->"
		if e.Transfer != "" {
			text := "gRPC 调用"
			if g.Flow.Nodes[e.From-1].Kind == "HTTP" {
				text = "HTTP 调用"
			}
			if e.Transfer == "return" {
				text = "返回结果"
				arrow = "-.->"
			}
			if label != "" {
				label += " · "
			}
			label += text
		}
		if label != "" {
			label = "|\"" + flowEscape(label) + "\"|"
		}
		fmt.Fprintf(&out, "  n%d %s%s n%d\n", e.From, arrow, label, e.To)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

type flowFormat struct{ http, full, core, html, db, services bool }

func (f *flowFormat) bind(flags *flag.FlagSet) {
	flags.BoolVar(&f.http, "http", false, "仅列出 HTTP 请求方法和地址，合并重复项")
	flags.BoolVar(&f.db, "db", false, "输出数据库及外部资源访问报告，可与 -json 同用")
	flags.BoolVar(&f.services, "flow-services", false, "服务总览，显示串行、并发与返回路径")
	flags.BoolVar(&f.core, "flow-core", false, "展开业务阶段，保留核心步骤")
	flags.BoolVar(&f.full, "flow-full", false, "展开全部流程，含校验、日志和错误分支")
	flags.BoolVar(&f.html, "flow-html", false, "导出可点击的离线 HTML 流程")
}

//go:embed workflow-layout.js
var workflowLayoutJS string

//go:embed workflow-export.js
var workflowExportJS string

// Native disclosures and fragment links work without JavaScript or a CDN.
func writeFlowHTML(w io.Writer, f, core *analysis.BusinessFlow, live *analysis.LiveSummary, framework []analysis.InfraBinding) error {
	paths := map[int][]analysis.FlowLink{}
	for _, e := range core.Edges {
		paths[e.From] = append(paths[e.From], e)
	}
	links := make(map[int][]analysis.FlowLink)
	for _, e := range f.Edges {
		links[e.From] = append(links[e.From], e)
	}
	t := template.Must(template.New("flow").Funcs(template.FuncMap{
		"queryLines": queryLines,
		"bindings":   func() []analysis.InfraBinding { return framework },
		"live":       func() *analysis.LiveSummary { return live },
		"viewer":     func() template.JS { return template.JS(workflowLayoutJS + "\n" + workflowExportJS) },
		"step":       func(id int) analysis.FlowNode { return core.Nodes[id-1] },
		"paths":      func(id int) []analysis.FlowLink { return paths[id] },
		"links":      func(id int) []analysis.FlowLink { return links[id] },
		"kind":       func(id int) string { return f.Nodes[id-1].Kind },
		"title":      func(id int) string { return f.Nodes[id-1].Text },
	}).Parse(`<!doctype html><html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>LogicMap · {{title .Entry}}</title>
<style>body{background:#f4f7fc;color:#203751;font:15px/1.6 system-ui;max-width:920px;margin:3em auto;padding:0 16px}article{background:white;border:1px solid #d9e3f2;border-left:5px solid #6288cf;border-radius:14px;padding:16px 22px;margin:16px 0;scroll-margin:16px;overflow-wrap:anywhere}article[data-role="数据访问"]{border-left:5px solid #159572}article[data-role="服务调用"]{border-left:5px solid #8859c8}article[data-role="业务判断"]{border-left:5px solid #cf8012}article:target{outline:2px solid #406afa}small,summary{color:#4c669b}summary{cursor:pointer}a{display:block;color:#2357c8;background:#f2f6ff;border-radius:6px;padding:7px 10px;margin-top:8px;text-decoration:none}a:hover{background:#e5edff}h3{margin:5px 0}details{padding:8px 0}li{margin:4px 0}#viewport{overflow:auto;max-height:72vh;margin-top:16px;border:1px solid #d9e3f2;border-radius:14px;background:#fff}#diagram{position:relative;margin:auto}#diagram b{position:absolute;top:0;height:100%;text-align:center;overflow:hidden;white-space:nowrap;text-overflow:ellipsis;background:#f2f6ff;padding-top:10px;box-sizing:border-box;color:#39557c}#diagram b:nth-of-type(2){background:#f8f5fe}#diagram b:nth-of-type(3){background:#ecf9f6}#diagram a{position:absolute;width:246px;box-sizing:border-box;margin:0;background:white;border:1px solid #bbcdf1;border-left:4px solid #3968bf;color:#193652;overflow-wrap:anywhere;padding:9px 13px;font-size:14px;z-index:2}.queryFacts{font:12px/1.55 system-ui;text-align:left;color:#254766;margin-top:6px;border-top:1px solid #d9e3f2;padding-top:6px;overflow-wrap:anywhere}#diagram small{display:block}#diagram a:hover{outline:2px solid #406afa}#diagram a[data-role="数据访问"]{border-color:#159572}#diagram a[data-role="业务判断"]{border-color:#c48114}#routes{position:absolute;z-index:1;pointer-events:none}</style>
<h2>{{title .Entry}}</h2>{{if .Overview}}服务总览 · 紫色实线表示调用，绿色虚线表示返回 · 网关记录按路径汇总，处理函数由源码推断{{else}}业务流程 · {{len .Nodes}} 个阶段 · 点击阶段展开判断和处理步骤{{end}}{{if .Partial}} · 部分流程未解析{{range .Reasons}} · {{.}}{{end}}{{end}}
{{with bindings}}<details><summary>框架依赖 · {{len .}} 处调用</summary>{{range .}}<p><b>{{.Kind}} · {{.Instance}}{{if .Candidate}}（候选）{{end}}</b> · {{.Field}}.{{.Operation}}<br>{{.Module}} · {{.Use.Path}} L{{.Use.Line}}<br>注入位置 · {{.Init.Path}} L{{.Init.Line}}</p>{{end}}</details>{{end}}
{{with live}}<details><summary>HTTP 路由 · {{len .Requests}} 个调用位置 · {{.Paths}} 条网关查询路径</summary>
{{if .GatewayWarning}}<p>{{.GatewayWarning}}</p>{{end}}
{{range .Requests}}<p><b>{{.Method}} {{.Host}}{{.Path}}</b> · {{.Status}} {{.Service}} {{.Gateway}}{{if .Hits}} 近 {{.Hours}} 小时 {{.Hits}} 次{{end}}<br>{{.Module}} {{.Config}} · {{.Site.Path}} L{{.Site.Line}}</p>{{with .Implementation}}<p>{{.Note}}</p>{{with .Route.Upstream}}<p>{{.Address}} → {{.Namespace}}/{{.Service}} · {{.Workload}} · {{.Module}}@{{.Revision}} {{.Issue}}</p>{{end}}
{{range .Queries}}<details><summary>{{if .Operation}}{{.Operation}}{{else}}查询{{end}} {{range .Tables}}{{.}} {{end}}</summary>{{range .Path}}{{.}} → {{end}} 数据库{{range .Rules}}<br>{{.}}{{end}}{{range .Filters}}<br>{{.}}{{end}}</details>{{end}}{{end}}{{else}}当前调用链未识别到 HTTP 发送点{{end}}</details>
{{if .Mappings}}<details><summary>服务映射 · {{len .Mappings}} · {{.Environment}} · {{.ObservedAt}}</summary>{{range $name,$m:=.Mappings}}<p><b>{{$name}}</b> · {{if $m.Namespace}}{{$m.Namespace}}/{{end}}{{$m.Workload}} {{$m.Revision}} {{if $m.Local}}（工作区源码）{{end}}<br>{{index live.Releases $name}} · {{$m.Source}} {{range $m.Keys}} · {{.}}{{end}}{{if $m.Issue}} · 待核实 {{$m.Issue}}{{end}}</p>{{end}}</details>{{end}}{{end}}
<nav>{{range .Nodes}}{{if .Callee}}<a href="#s{{.ID}}">{{.ServiceLane}} → {{.Callee}} · {{if .RPC}}{{.RPC}}{{else}}{{.Text}}{{end}}</a> {{end}}{{end}}</nav><section id="viewport"><div id="diagram" data-overview="{{.Overview}}"><svg id="routes" width="0" height="0"><defs><marker id="arrow" markerWidth="7" markerHeight="7" refX="6" refY="3" orient="auto"><path d="M0 0L6 3L0 6Z" fill="#8294ad"/></marker></defs></svg></div></section>
{{range .Nodes}}<article id="s{{.ID}}" data-text="{{.Text}}{{if .HTTP}} · 数据访问 {{len .Accesses}} 项{{else}}{{range .Accesses}} · {{.Text}}{{end}}{{end}}" data-service="{{.ServiceLane}}" data-role="{{.Lane}}" data-kind="{{.Kind}}" data-external="{{if or .Resource .Database}}true{{else}}false{{end}}" data-candidate="{{.Candidate}}"><small>阶段 {{.ID}} · {{.Lane}} · {{.Kind}} · L{{.Line}}{{if gt .EndLine .Line}}–{{.EndLine}}{{end}}{{if .Candidate}} · 候选{{end}}</small><h3>{{if .Callee}}{{.ServiceLane}} → {{.Callee}} · {{if .RPC}}{{.RPC}}{{else}}{{.Text}}{{end}} · {{end}}{{.Text}}</h3>
{{with queryLines .}}<div class="queryFacts">{{range .}}<div>{{.}}</div>{{end}}</div>{{end}}
{{with .Guards}}<details class="guards"><summary>前置检查 · {{len .}}</summary>{{range .}}<p>{{.Text}} · L{{.Line}}</p>{{end}}</details>{{end}}
{{with .Sources}}<details><summary>已合并 {{len .}} 处相同路径</summary>{{range .}}<p>{{.Path}} · L{{.Line}}</p>{{end}}</details>{{end}}
{{with .Registry}}<p>gRPC 注册名 · {{.}}</p>{{end}}{{with .Deployment}}<p>{{.}}</p>{{end}}{{with .HTTP}}<p>{{.Note}}</p><details><summary>HTTP 实现依据</summary><ol>{{range .Steps}}<li>{{.Name}} · {{.Path}} L{{.Line}}</li>{{end}}</ol></details>{{end}}
{{range .Accesses}}<details open><summary>{{.Text}} · L{{.Line}}</summary>
 {{with .Database}}{{range .Sections}}<details><summary>{{.Title}} · {{len .Lines}}</summary><ul>{{range .Lines}}<li>{{.}}</li>{{end}}</ul></details>{{end}}{{end}}
 {{with .Resource}}<ol>{{range .Path}}<li>{{.}}</li>{{end}}</ol>{{.Site.Path}} · L{{.Site.Line}}{{end}}</details>{{end}}
{{if .VersionNote}}<small>{{.VersionNote}}</small>{{end}}
{{with .Boundary}}<small>仅定位到客户端调用，未核实传输协议和下游实现。接收者 {{.Receiver}} · 声明依赖 {{.Module}}</small>{{end}}
{{with .Resource}}<details><summary>{{.System}} · {{.Operation}} · 调用路径</summary><ol>{{range .Path}}<li>{{.}}</li>{{end}}</ol>{{.Site.Path}} · L{{.Site.Line}}</details>{{end}}
{{with .Database}}{{range .Sections}}<details {{if eq (len .Lines) 1}}open{{end}}><summary>{{.Title}} · {{len .Lines}}</summary><ul>{{range .Lines}}<li>{{.}}</li>{{end}}</ul></details>{{end}}{{end}}
{{if .Steps}}<details><summary>展开判断与处理 · {{len .Steps}} 步</summary>
{{range .Steps}}{{with step .}}<p><small>步骤 {{.ID}} · {{.Kind}} · L{{.Line}}{{if gt .EndLine .Line}}–{{.EndLine}}{{end}}</small><br>{{.Text}}</p>
{{range paths .ID}}{{if .Label}}<small>{{.Label}} → 步骤 {{.To}} · {{(step .To).Text}}</small><br>{{end}}{{end}}
{{if .Details}}<details><summary>展开细节 · {{len .Details}} 步</summary><ul>{{range .Details}}<li><small>{{.Kind}} · L{{.Line}}{{if gt .EndLine .Line}}–{{.EndLine}}{{end}}</small> {{.Text}}</li>{{end}}</ul></details>{{end}}
{{end}}{{end}}</details>{{end}}
{{range links .ID}}<a data-transfer="{{.Transfer}}" data-label="{{.Label}}" data-outcome="{{.Outcome}}" href="#s{{.To}}">{{if .Label}}{{.Label}} {{end}}{{if .Outcome}}{{.Outcome}} {{end}}{{if .Task}}{{.Task}}{{else if eq .Transfer "call"}}{{if eq (kind .From) "HTTP"}}HTTP{{else}}gRPC{{end}} 调用{{else if eq .Transfer "return"}}返回结果{{else if not .Label}}继续{{end}} → {{.To}} · {{title .To}}</a>{{end}}</article>{{end}}<script type="module">{{viewer}}</script></html>`))
	return t.Execute(w, f)
}

func (f flowFormat) output(w io.Writer, g analysis.CallGraph, flow, jsonMode bool, rpc string) error {
	if f.http {
		if f.services || f.db || f.html || f.full || f.core || g.Live != nil {
			return fmt.Errorf("-http 请单独使用，可搭配 -json")
		}
		if jsonMode {
			if g.HTTPAddresses == nil {
				g.HTTPAddresses = []analysis.HTTPAddress{}
			}
			return json.NewEncoder(w).Encode(g.HTTPAddresses)
		}
		if len(g.HTTPAddresses) == 0 {
			fmt.Fprintln(w, "未识别到外部 HTTP 地址")
		}
		for _, a := range g.HTTPAddresses {
			fmt.Fprintln(w, a.Method, a.Address)
		}
		return nil
	}

	for _, d := range g.Downloads {
		status := "已下载"
		if d.Error != "" {
			status = d.Error
		}
		fmt.Fprintln(os.Stderr, d.Module, status)
	}
	if !jsonMode && (!flow || f.db) && len(g.Framework) > 0 {
		fmt.Fprintf(w, "框架依赖 · %d 处调用\n", len(g.Framework))
		for _, d := range g.Framework {
			label := d.Instance
			if d.Candidate {
				label += "（候选）"
			}
			fmt.Fprintf(w, "  %s · %s → %s.%s · %s\n    调用 %s:%d · 注入 %s:%d\n", d.Kind, label, d.Field, d.Operation, d.Module, d.Use.Path, d.Use.Line, d.Init.Path, d.Init.Line)
		}
	}
	if g.Live != nil && !jsonMode && (!flow || f.db) {
		l := g.Live
		fmt.Fprintf(w, "实时追踪 · %s · %s · 主网关近 %d 小时 · %d 条路径 · %d 条聚合记录\n", l.Environment, l.ObservedAt, l.Hours, l.Paths, l.Routes)
		if l.GatewayWarning != "" {
			fmt.Fprintln(w, l.GatewayWarning)
		}
		if len(l.Requests) == 0 {
			fmt.Fprintln(w, "  当前调用链未识别到 HTTP 发送点")
		}
		for _, r := range l.Requests {
			fmt.Fprintf(w, "  HTTP %s %s%s · %s %s", r.Method, r.Host, r.Path, r.Status, r.Service)
			if r.Hits > 0 {
				fmt.Fprintf(w, " · %s 近 %d 小时 %d 次", r.Gateway, r.Hours, r.Hits)
			}
			fmt.Fprintf(w, " · %s %s · %s L%d\n", r.Module, r.Config, r.Site.Path, r.Site.Line)
			if impl := r.Implementation; impl != nil {
				u := impl.Route.Upstream
				fmt.Fprintf(w, "    %s → %s/%s · %s · %s@%s · %s\n", u.Address, u.Namespace, u.Service, u.Workload, u.Module, u.Revision, impl.Handler)
				if impl.Route.Guard != "" {
					fmt.Fprintln(w, "    分支条件 ·", impl.Route.Guard)
				}
				if impl.Handler == "" {
					fmt.Fprintln(w, "    ", impl.Note)
				}
				for _, q := range impl.Queries {
					op := q.Operation
					if op == "" {
						op = "查询"
					}
					fmt.Fprintf(w, "    %s → %s %s\n", strings.Join(q.Path, " → "), op, strings.Join(q.Tables, "、"))
					for _, rule := range q.Rules {
						if strings.HasPrefix(rule, "调用条件") {
							fmt.Fprintln(w, "      ", rule)
						}
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(l.Mappings)) {
			m := l.Mappings[name]
			label := "依赖源码"
			if m.Local {
				label = "工作区源码"
			} else if l.Versions[name] != "" {
				label = "部署源码"
			}
			workload := m.Workload
			if m.Namespace != "" {
				workload = m.Namespace + "/" + workload
			}
			fmt.Fprintf(w, "  %s · %s · Kubernetes %s %s · %s · %s %s\n", name, label, workload, m.Revision, l.Releases[name], m.Source, strings.Join(m.Keys, ", "))
			if m.Issue != "" {
				fmt.Fprintln(w, "    待核实 ·", m.Issue)
			}
		}
		for _, m := range slices.Sorted(maps.Keys(l.Versions)) {
			if l.Mappings[m] != nil {
				continue
			}
			fmt.Fprintf(w, "  Kubernetes · %s@%s · %s\n", m, l.Versions[m], l.Releases[m])
		}
	}
	if f.db {
		reports := []analysis.FlowNode{}
		type location struct {
			fn, line int
			text     string
		}
		displayed := map[location]bool{}
		for _, n := range g.Flow.Nodes {
			if n.Database != nil || n.Resource != nil {
				reports = append(reports, n)
				displayed[location{n.Function, n.Line, n.Text}] = true
			}
		}
		// An expanded flow can exhaust its step budget before late parallel arms.
		if g.ServiceFlow != nil {
			for _, node := range g.ServiceFlow.Nodes {
				if node.Kind == "HTTP" && node.Resource != nil && !displayed[location{node.Function, node.Line, "请求外部 HTTP 服务 · " + node.Text}] {
					reports = append(reports, node)
				}
				for _, a := range node.Accesses {
					if !displayed[location{a.Function, a.Line, a.Text}] {
						reports = append(reports, a)
					}
				}
			}
		}
		if jsonMode {
			return json.NewEncoder(w).Encode(reports)
		}
		fmt.Fprintln(w, g.Flow.Nodes[0].Text, "· 数据库与外部资源 · 静态分析")
		for _, edge := range g.Edges {
			if edge.Deployment != "" {
				fmt.Fprintln(w, "  版本依据 ·", edge.RPC, edge.Deployment)
			}
		}
		if len(reports) == 0 {
			fmt.Fprintln(w, "未识别到可解析的查询，动态 SQL 或未解析的调用仍可能访问数据库。")
		}
		for i, n := range reports {
			tag := ""
			if n.Candidate {
				tag = "（候选）"
			}
			fmt.Fprintf(w, "\n%d. %s%s\n", i+1, n.Text, tag)
			if n.Service != "" {
				fmt.Fprintln(w, "  所属服务 ·", n.Service)
			}
			if r := n.Resource; r != nil {
				if r.HTTP != nil {
					fmt.Fprintln(w, "  HTTP 实现 ·", r.HTTP.Service, r.HTTP.Handler, r.HTTP.Note)
				}
				fmt.Fprintf(w, "  %s · %s:%d\n  %s\n", r.Operation, r.Site.Path, r.Site.Line, strings.Join(r.Path, " → "))
				continue
			}
			for _, s := range n.Database.Sections() {
				fmt.Fprintf(w, "\n%s · %d\n", s.Title, len(s.Lines))
				for _, v := range s.Lines {
					fmt.Fprintln(w, "  -", v)
				}
			}
		}
		if g.Flow.Partial {
			fmt.Fprintln(w, "部分流程未解析，请核实。", strings.Join(g.Flow.Reasons, "、"))
		}
		return nil
	}
	if f.services {
		if g.ServiceFlow == nil {
			return fmt.Errorf("未解析到 gRPC 服务调用")
		}
		g.Flow, g.CoreFlow = g.ServiceFlow, g.ServiceFlow
		g.ServiceFlow = nil
	} else if g.Flow != nil && !f.full {
		core := g.Flow.CoreFlow()
		if f.core {
			g.Flow = core
		} else if flow {
			g.CoreFlow = core
			g.Flow = core.StageFlow(g.API)
		} else if jsonMode {
			g.CoreFlow = core
			g.StageFlow = core.StageFlow(g.API)
		}
	}
	if f.html {
		return writeFlowHTML(w, g.Flow, g.CoreFlow, g.Live, g.Framework)
	}
	if flow && !jsonMode {
		return writeFlow(w, g)
	}
	if g.API != nil && !jsonMode {
		printAPI(w, *g.API, true)
	}
	return writeGraph(w, g, jsonMode, rpc)
}
