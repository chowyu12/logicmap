package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"

	"github.com/chowyu12/logicmap/internal/analysis"
)

//go:embed caller-flow.js
var callerJS string

//go:embed caller-flow.css
var callerCSS string

func writeCallerHTML(w io.Writer, report analysis.CallerReport) error {
	// Marshal escapes HTML delimiters, including closing script tags in source text.
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1"><title>反向依赖分析 · LogicMap</title>
<style>body{margin:0 auto;padding:24px;max-width:1440px}%s</style>
<main id="caller-flow"></main><script id="report" type="application/json">%s</script>
<script type="module">%s
mountCallerFlow(document.getElementById("caller-flow"), JSON.parse(document.getElementById("report").textContent));
</script></html>`, callerCSS, data, callerJS)
	return err
}
