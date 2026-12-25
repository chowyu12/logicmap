package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/chowyu12/logicmap/internal/analysis"
)

const apiUsage = `logicmap api list [-json] [-repo N] [目录 ...]
logicmap api search 关键词 [目录 ...]
logicmap api show METHOD /path [目录 ...]
logicmap api trace METHOD /path [-rpc 关键字 | -json] [-depth 16] [-repo N] [目录 ...]`

func apiCommand(args []string, w io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	op := args[0]
	n, ok := map[string]int{"list": 0, "search": 1, "show": 2, "trace": 2}[op]
	if !ok {
		if op == "-h" || op == "--help" || op == "help" {
			fmt.Fprintln(w, apiUsage)
			return nil
		}
		return fmt.Errorf("用法: %s", apiUsage)
	}
	flags := flag.NewFlagSet("api "+op, flag.ContinueOnError)
	repo := flags.Int("repo", -1, "限定接口所在仓库编号")
	jsonMode := flags.Bool("json", false, "输出 JSON")
	var rpc string
	depth := 16
	if op == "trace" {
		flags.IntVar(&depth, "depth", 16, "最大调用深度")
		flags.StringVar(&rpc, "rpc", "", "筛选 RPC，* 为全部")
	}

	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	pos := flags.Args()
	if len(pos) < n {
		return fmt.Errorf("用法: %s", apiUsage)
	}
	if err := flags.Parse(pos[n:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	paths := flags.Args()
	if op == "trace" {
		if *jsonMode && rpc != "" {
			return fmt.Errorf("-rpc 和 -json 请分别使用")
		}
		g, err := analysis.Trace(paths, analysis.TraceOptions{HTTPMethod: pos[0], URL: pos[1], Repo: *repo, Root: -1, Depth: depth})
		if err != nil {
			return err
		}
		if !*jsonMode {
			printAPI(w, *g.API, true)
		}
		return writeGraph(w, g, *jsonMode, rpc)
	}
	ws, err := analysis.Index(paths)
	if err != nil {
		return err
	}
	if !*jsonMode {
		for _, msg := range ws.Warnings {
			fmt.Fprintln(os.Stderr, msg)
		}
	}
	if op == "show" {
		a, err := ws.FindAPI(pos[0], pos[1], *repo)
		if err != nil {
			return err
		}
		if *jsonMode {
			return json.NewEncoder(w).Encode(a)
		}
		printAPI(w, a, true)
		return nil
	}
	results := []analysis.API{}
	for _, a := range ws.APIs {
		if *repo >= 0 && a.Repo != *repo {
			continue
		}
		if op == "search" && !strings.Contains(strings.ToLower(strings.Join([]string{a.Method, a.Path, a.Group, a.Description, a.Handler, a.Request, a.Response}, " ")), strings.ToLower(pos[0])) {
			continue
		}
		results = append(results, a)
	}
	if *jsonMode {
		return json.NewEncoder(w).Encode(results)
	}
	for _, a := range results {
		printAPI(w, a, false)
	}
	fmt.Fprintf(w, "%d 个 HTTP 接口\n", len(results))
	return nil
}
func printAPI(w io.Writer, a analysis.API, detail bool) {
	fmt.Fprintf(w, "#%d  %s %s  %s", a.Repo, a.Method, a.Path, a.Handler)
	if a.Issue != "" {
		fmt.Fprintf(w, " · %s", a.Issue)
	}
	fmt.Fprintln(w)
	if !detail {
		return
	}
	if a.Description != "" {
		fmt.Fprintln(w, a.Description)
	}
	for _, loc := range []struct {
		label string
		l     *analysis.Location
	}{{"定义", a.Definition}, {"注册", a.Registration}, {"入口", a.Entry}} {
		if loc.l != nil {
			fmt.Fprintf(w, "  %s [%d] %s:%d\n", loc.label, loc.l.Root, loc.l.Path, loc.l.Line)
		}
	}
	fields := func(label, name string, items []analysis.APIField) {
		if name == "" {
			return
		}
		fmt.Fprintf(w, "  %s %s\n", label, name)
		for _, field := range items {
			fmt.Fprintf(w, "    %s  %s  %s\n", field.Name, field.Type, field.Comment)
		}
	}
	fields("请求", a.Request, a.RequestFields)
	fields("响应", a.Response, a.ResponseFields)
}
