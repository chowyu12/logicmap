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
	const usage = "logicmap analyze [-json] [-func Name] [Go 文件或目录，默认当前目录]"
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(w, usage)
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
	if flags.NArg() > 1 {
		return fmt.Errorf("用法: %s", usage)
	}
	path := "."
	if flags.NArg() == 1 {
		path = flags.Arg(0)
	}
	report, err := analysis.Scan(path, *name)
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
