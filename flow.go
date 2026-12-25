package main

import (
	"flag"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/chowyu12/logicmap/internal/analysis"
)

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
		out.WriteString("  %% 仅展示部分流程，请检查截断或复杂跳转\n")
	}
	for _, n := range g.Flow.Nodes {
		left, right := "[", "]"
		switch n.Kind {
		case "判断", "循环", "候选":
			left, right = "{", "}"
		case "入口", "结束":
			left, right = "([", "])"
		case "gRPC":
			left, right = "[[", "]]"
		}
		label := n.Kind + " · " + n.Text
		if len(n.Details) > 0 {
			label += fmt.Sprintf(" · 折叠 %d 步", len(n.Details))
		}
		if n.Candidate {
			label += "（候选）"
		}
		fmt.Fprintf(&out, "  n%d%s\"%s\"%s\n", n.ID, left, flowEscape(label), right)
	}
	for _, e := range g.Flow.Edges {
		label := ""
		if e.Label != "" {
			label = "|\"" + flowEscape(e.Label) + "\"|"
		}
		fmt.Fprintf(&out, "  n%d -->%s n%d\n", e.From, label, e.To)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

type flowFormat struct{ full, html bool }

func (f *flowFormat) bind(flags *flag.FlagSet) {
	flags.BoolVar(&f.full, "flow-full", false, "展开全部流程，含校验、日志和错误分支")
	flags.BoolVar(&f.html, "flow-html", false, "导出可点击的离线 HTML 流程")
}

// Native disclosures and fragment links work without JavaScript or a CDN.
func writeFlowHTML(w io.Writer, f *analysis.BusinessFlow) error {
	links := make(map[int][]analysis.FlowLink)
	for _, e := range f.Edges {
		links[e.From] = append(links[e.From], e)
	}
	t := template.Must(template.New("flow").Funcs(template.FuncMap{
		"links": func(id int) []analysis.FlowLink { return links[id] },
		"title": func(id int) string { return f.Nodes[id-1].Text },
	}).Parse(`<!doctype html><html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>LogicMap · {{title .Entry}}</title>
<style>body{background:#f4f7fc;color:#203751;font:15px/1.6 system-ui;max-width:680px;margin:3em auto;padding:0 16px}article{background:white;border:1px solid #d9e3f2;border-radius:14px;padding:16px 22px;margin:16px 0;scroll-margin:16px;overflow-wrap:anywhere}article:target{outline:2px solid #406afa}small,summary{color:#4c669b}summary{cursor:pointer}a{display:block;color:#2357c8;background:#f2f6ff;border-radius:6px;padding:7px 10px;margin-top:8px;text-decoration:none}a:hover{background:#e5edff}h3{margin:5px 0}details{padding:8px 0}li{margin:4px 0}</style>
<h2>{{title .Entry}}</h2>核心流程 · {{len .Nodes}} 步 · 点击分支跳转，点击细节展开{{if .Partial}} · 部分流程未解析{{end}}
{{range .Nodes}}<article id="s{{.ID}}"><small>步骤 {{.ID}} · {{.Kind}} · L{{.Line}}{{if .Candidate}} · 候选{{end}}</small><h3>{{.Text}}</h3>
{{if .Details}}<details><summary>展开细节 · {{len .Details}} 步</summary><ul>{{range .Details}}<li><small>{{.Kind}} · L{{.Line}}</small> {{.Text}}</li>{{end}}</ul></details>{{end}}
{{range links .ID}}<a href="#s{{.To}}">{{if .Label}}{{.Label}}{{else}}继续{{end}} → {{.To}} · {{title .To}}</a>{{end}}</article>{{end}}</html>`))
	return t.Execute(w, f)
}

func (f flowFormat) output(w io.Writer, g analysis.CallGraph, flow, jsonMode bool, rpc string) error {
	if g.Flow != nil && !f.full {
		if flow {
			g.Flow = g.Flow.CoreFlow()
		} else if jsonMode {
			g.CoreFlow = g.Flow.CoreFlow()
		}
	}
	if f.html {
		return writeFlowHTML(w, g.Flow)
	}
	if flow && !jsonMode {
		return writeFlow(w, g)
	}
	if g.API != nil && !jsonMode {
		printAPI(w, *g.API, true)
	}
	return writeGraph(w, g, jsonMode, rpc)
}
