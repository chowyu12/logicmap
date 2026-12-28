package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"

	"github.com/chowyu12/logicmap/internal/analysis"
)

//go:embed apollo-flow.js
var apolloJS string

//go:embed apollo-flow.css
var apolloCSS string

func writeApolloHTML(w io.Writer, report analysis.CallerReport) error {
	// Marshal escapes HTML delimiters, including closing script tags in source text.
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>Apollo 配置影响分析 · LogicMap</title>
<style>body{margin:0 auto;padding:24px;max-width:1440px}%s</style>
<main id="apollo"></main><script id="report" type="application/json">%s</script>
<script type="module">%s
mountApollo(document.getElementById("apollo"), JSON.parse(document.getElementById("report").textContent));
</script></html>`, apolloCSS, data, apolloJS)
	return err
}
