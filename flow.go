package main

import (
	"encoding/json"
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
		if len(n.Steps) > 0 {
			label = fmt.Sprintf("阶段 %d · %s", n.ID, label)
		}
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

type flowFormat struct{ full, core, html, db bool }

func (f *flowFormat) bind(flags *flag.FlagSet) {
	flags.BoolVar(&f.db, "db", false, "输出数据库查询报告，可与 -json 同用")
	flags.BoolVar(&f.core, "flow-core", false, "展开业务阶段，保留核心步骤")
	flags.BoolVar(&f.full, "flow-full", false, "展开全部流程，含校验、日志和错误分支")
	flags.BoolVar(&f.html, "flow-html", false, "导出可点击的离线 HTML 流程")
}

// Native disclosures and fragment links work without JavaScript or a CDN.
func writeFlowHTML(w io.Writer, f, core *analysis.BusinessFlow) error {
	paths := map[int][]analysis.FlowLink{}
	for _, e := range core.Edges {
		paths[e.From] = append(paths[e.From], e)
	}
	links := make(map[int][]analysis.FlowLink)
	for _, e := range f.Edges {
		links[e.From] = append(links[e.From], e)
	}
	t := template.Must(template.New("flow").Funcs(template.FuncMap{
		"step":  func(id int) analysis.FlowNode { return core.Nodes[id-1] },
		"paths": func(id int) []analysis.FlowLink { return paths[id] },
		"links": func(id int) []analysis.FlowLink { return links[id] },
		"title": func(id int) string { return f.Nodes[id-1].Text },
	}).Parse(`<!doctype html><html lang="zh"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>LogicMap · {{title .Entry}}</title>
<style>body{background:#f4f7fc;color:#203751;font:15px/1.6 system-ui;max-width:680px;margin:3em auto;padding:0 16px}article{background:white;border:1px solid #d9e3f2;border-radius:14px;padding:16px 22px;margin:16px 0;scroll-margin:16px;overflow-wrap:anywhere}article:target{outline:2px solid #406afa}small,summary{color:#4c669b}summary{cursor:pointer}a{display:block;color:#2357c8;background:#f2f6ff;border-radius:6px;padding:7px 10px;margin-top:8px;text-decoration:none}a:hover{background:#e5edff}h3{margin:5px 0}details{padding:8px 0}li{margin:4px 0}</style>
<h2>{{title .Entry}}</h2>业务流程 · {{len .Nodes}} 个阶段 · 点击阶段展开判断和处理步骤{{if .Partial}} · 部分流程未解析{{end}}
{{range .Nodes}}<article id="s{{.ID}}"><small>阶段 {{.ID}} · {{.Kind}} · L{{.Line}}{{if .Candidate}} · 候选{{end}}</small><h3>{{.Text}}</h3>
{{with .Database}}{{range .Sections}}<details {{if eq (len .Lines) 1}}open{{end}}><summary>{{.Title}} · {{len .Lines}}</summary><ul>{{range .Lines}}<li>{{.}}</li>{{end}}</ul></details>{{end}}{{end}}
<details><summary>展开判断与处理 · {{len .Steps}} 步</summary>
{{range .Steps}}{{with step .}}<p><small>步骤 {{.ID}} · {{.Kind}} · L{{.Line}}</small><br>{{.Text}}</p>
{{range paths .ID}}{{if .Label}}<small>{{.Label}} → 步骤 {{.To}} · {{(step .To).Text}}</small><br>{{end}}{{end}}
{{if .Details}}<details><summary>展开细节 · {{len .Details}} 步</summary><ul>{{range .Details}}<li><small>{{.Kind}} · L{{.Line}}</small> {{.Text}}</li>{{end}}</ul></details>{{end}}
{{end}}{{end}}</details>
{{range links .ID}}<a href="#s{{.To}}">{{if .Label}}{{.Label}}{{else}}继续{{end}} → {{.To}} · {{title .To}}</a>{{end}}</article>{{end}}</html>`))
	return t.Execute(w, f)
}

func (f flowFormat) output(w io.Writer, g analysis.CallGraph, flow, jsonMode bool, rpc string) error {
	if f.db {
		reports := []analysis.FlowNode{}
		for _, n := range g.Flow.Nodes {
			if n.Database != nil {
				reports = append(reports, n)
			}
		}
		if jsonMode {
			return json.NewEncoder(w).Encode(reports)
		}
		fmt.Fprintln(w, g.Flow.Nodes[0].Text, "· 数据库查询 · 静态分析")
		if len(reports) == 0 {
			fmt.Fprintln(w, "未识别到可解析的查询，动态 SQL 或未解析的调用仍可能访问数据库。")
		}
		for i, n := range reports {
			tag := ""
			if n.Candidate {
				tag = "（候选）"
			}
			fmt.Fprintf(w, "\n%d. %s%s\n", i+1, n.Text, tag)
			for _, s := range n.Database.Sections() {
				fmt.Fprintf(w, "\n%s · %d\n", s.Title, len(s.Lines))
				for _, v := range s.Lines {
					fmt.Fprintln(w, "  -", v)
				}
			}
		}
		if g.Flow.Partial {
			fmt.Fprintln(w, "部分流程未解析，请核实。")
		}
		return nil
	}
	if g.Flow != nil && !f.full {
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
		return writeFlowHTML(w, g.Flow, g.CoreFlow)
	}
	if flow && !jsonMode {
		return writeFlow(w, g)
	}
	if g.API != nil && !jsonMode {
		printAPI(w, *g.API, true)
	}
	return writeGraph(w, g, jsonMode, rpc)
}
