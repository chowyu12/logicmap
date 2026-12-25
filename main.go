package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"github.com/chowyu12/logicmap/internal/analysis"
	"io"
	"os"
)

func run(args []string, w io.Writer) error {
	if len(args) == 0 {
		return apiCommand(nil, w)
	}
	if args[0] == "api" {
		return apiCommand(args[1:], w)
	}
	if args[0] == "trace" {
		return trace(args[1:], w)
	}
	const usage = apiUsage + "\nlogicmap trace -func Name [-fetch-deps] [-db | -logic | -flow | -flow-services | -flow-core | -flow-full | -flow-html] [-rpc 关键字 | -json] [-depth 16] [目录 ...]\nlogicmap workspace [-json] [目录 ...]\nlogicmap analyze [-json] [-func Name] [文件或目录 ...]"
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(w, usage)
		return nil
	}
	if args[0] == "workspace" {
		flags := flag.NewFlagSet("workspace", flag.ContinueOnError)
		jsonMode := flags.Bool("json", false, "输出仓库、模块、符号及依赖索引")
		if err := flags.Parse(args[1:]); err != nil {
			if err == flag.ErrHelp {
				return nil
			}
			return err
		}
		ws, err := analysis.Index(flags.Args())
		if err != nil {
			return err
		}
		if *jsonMode {
			return json.NewEncoder(w).Encode(ws)
		}
		for _, msg := range ws.Warnings {
			fmt.Fprintln(os.Stderr, msg)
		}
		fmt.Fprintf(w, "%d 个目录 · %d 个仓库或普通目录 · %d 个 Go 文件\n", len(ws.Roots), len(ws.Repositories), len(ws.Files))
		for id, r := range ws.Repositories {
			fmt.Fprintf(w, "#%d [%d] %s/%s  (%d 模块)\n", id, r.Root, ws.Roots[r.Root], r.Path, len(r.Modules))
		}
		for _, link := range ws.Links {
			mark := ""
			if link.Ambiguous {
				mark = " · 多个候选"
			}
			fmt.Fprintf(w, "#%d → #%d  %d 个导入路径%s\n", link.From, link.To, len(link.Imports), mark)
		}
		return nil
	}
	if args[0] != "analyze" {
		return fmt.Errorf("用法: %s", usage)
	}
	flags := flag.NewFlagSet("analyze", flag.ContinueOnError)
	output := flags.Bool("json", false, "输出包含源码的 JSON 报告")
	name := flags.String("func", "", "按函数名筛选")
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	report, err := analysis.ScanMany(flags.Args(), *name)
	if err != nil {
		return err
	}
	if *output {
		return json.NewEncoder(w).Encode(report)
	}
	for _, msg := range report.Warnings {
		fmt.Fprintln(os.Stderr, msg)
	}
	for _, file := range report.Files {
		for _, f := range file.Functions {
			fmt.Fprintf(w, "%s:%d  %s  (%d 节点)\n", file.Path, f.Line, f.Name, len(f.Nodes))
			if *name != "" {
				fmt.Fprintf(w, "  入口 #%d\n", f.Entry)
				for i, n := range f.Nodes {
					fmt.Fprintf(w, "  #%d L%d [%s] %s\n", i, n.Line, n.Kind, n.Text)
				}
				for _, e := range f.Edges {
					fmt.Fprintf(w, "  #%d → #%d %s\n", e.From, e.To, e.Label)
				}
			}
		}
	}
	return nil
}
func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
