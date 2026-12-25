package main

import (
	"fmt"
	"github.com/chowyu12/logicmap/internal/analysis"
	"io"
	"strings"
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
