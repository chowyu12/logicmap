package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/chowyu12/logicmap/internal/analysis"
)

func trace(args []string, w io.Writer) error {
	flags := flag.NewFlagSet("trace", flag.ContinueOnError)
	var o analysis.TraceOptions
	flags.StringVar(&o.ShardValues, "shard-values", "", "进入分表分支的数字串，逗号分隔")
	flags.StringVar(&o.ShardConfig, "shard-config", "", "本地分表映射文件")
	flags.StringVar(&o.ShardProfile, "shard-profile", "", "只读获取 Apollo 分表映射的本机配置名（config:环境 仅看本地配置，auto 自动发现，auto:环境 指定环境，direct:名称 直连）")

	var format flowFormat
	format.bind(flags)
	flags.StringVar(&o.LiveProfile, "live", "", "实时追踪配置名称")
	flags.StringVar(&o.HTTPConfig, "http-config", "", "HTTP 路由与部署快照文件")
	flags.BoolVar(&o.FetchDeps, "fetch-deps", false, "按需下载当前调用链缺少的 go.mod 版本并重新分析")
	flow := flags.Bool("flow", false, "导出中文业务流程图（Mermaid，搭配 -json 输出结构化图）")
	flags.BoolVar(&o.Logic, "logic", false, "整理实现逻辑")
	flags.BoolVar(&o.CacheSource, "cache-source", false, "在 JSON 附加命中缓存的函数源码")
	flags.StringVar(&o.Func, "func", "", "入口函数或方法")
	flags.StringVar(&o.File, "file", "", "入口文件相对根目录的路径")
	flags.IntVar(&o.Root, "root", -1, "根目录编号，从 0 开始")
	flags.IntVar(&o.Line, "line", 0, "入口声明行号")
	flags.IntVar(&o.Depth, "depth", 16, "最大调用深度")
	rpc := flags.String("rpc", "", "按 RPC 名称片段展示从入口到实现的路径，* 表示全部")
	jsonMode := flags.Bool("json", false, "输出调用图")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if *jsonMode && *rpc != "" {
		return fmt.Errorf("-rpc 用于文本路径，-json 输出完整调用图，请分别使用")
	}
	if format.http && (o.LiveProfile != "" || o.HTTPConfig != "" || *flow) {
		return fmt.Errorf("-http 仅用于本地地址列表，不能与 -flow、-live 或 -http-config 同用")
	}
	if format.services && (format.full || format.core || format.db) {
		return fmt.Errorf("-flow-services 不能与 -flow-core、-flow-full 或 -db 同用")
	}
	if format.db && (*flow || format.core || format.full || format.html) {
		return fmt.Errorf("-db 与流程图选项请分别使用")
	}
	if format.core && (format.full || format.html) {
		return fmt.Errorf("-flow-core 不能与 -flow-full 或 -flow-html 同用")
	}
	if format.html && (format.full || *jsonMode) {
		return fmt.Errorf("-flow-html 不能与 -json 或 -flow-full 同用")
	}
	*flow = *flow || format.http || format.full || format.core || format.html || format.db || format.services
	if *flow && *rpc != "" {
		return fmt.Errorf("-flow 不能与 -rpc 同用")
	}
	o.HTTPAddressesOnly = o.LiveProfile == "" && o.HTTPConfig == ""
	o.Logic = o.Logic || *flow
	g, err := analysis.Trace(flags.Args(), o)
	if err != nil {
		return err
	}
	return format.output(w, g, *flow, *jsonMode, *rpc)
}
func writeGraph(w io.Writer, g analysis.CallGraph, jsonMode bool, rpc string) error {
	if jsonMode {
		return json.NewEncoder(w).Encode(g)
	}
	printCacheRoots(w, g.Roots, g.Repositories, g.Nodes, map[int]bool{})
	for _, warning := range g.Warnings {
		fmt.Fprintln(w, "警告", warning)
	}
	if rpc != "" {
		return writePaths(w, g, rpc)
	}
	if len(g.Logic) > 0 {
		for _, id := range g.Overview {
			n := g.Nodes[id]
			fmt.Fprintf(w, "\n%s · [%d] %s:%d %s\n", n.Name, n.Root, n.Path, n.Line, g.Logic[id].Purpose)
			for _, s := range g.Logic[id].Steps {
				span := fmt.Sprintf("L%d", s.Line)
				if s.EndLine > s.Line {
					span += fmt.Sprintf("–%d", s.EndLine)
				}
				fmt.Fprintf(w, "%s%s %s  %s\n", strings.Repeat("  ", s.Depth), span, s.Kind, s.Text)
			}
		}
		if g.Truncated {
			fmt.Fprintln(w, "已达到深度或节点上限")
		}
		return nil
	}
	for i, n := range g.Nodes {
		fmt.Fprintf(w, "#%d [%d] %s:%d %s\n", i, n.Root, n.Path, n.Line, n.Name)
	}
	for _, e := range g.Edges {
		mark := ""
		if e.Candidate {
			mark = " 候选"
		}
		fmt.Fprintf(w, "#%d L%d → #%d [%s%s] %s\n", e.From, e.Line, e.To, e.Kind, mark, e.RPC)
		if e.Client != nil {
			fmt.Fprintf(w, "  客户端 %s:%d\n", e.Client.Path, e.Client.Line)
		}
		if e.Registration != nil {
			fmt.Fprintf(w, "  描述 %s:%d · 注册 %s:%d\n", e.Descriptor.Path, e.Descriptor.Line, e.Registration.Path, e.Registration.Line)
		}
	}
	for _, gap := range g.Gaps {
		fmt.Fprintf(w, "#%d L%d ? %s · %s\n", gap.From, gap.Line, gap.Name, gap.Reason)
	}
	if g.Truncated {
		fmt.Fprintln(w, "已达到深度或节点上限")
	}
	return nil
}

// Graph edges are emitted in breadth-first order, so the first incoming edge
// gives a shortest static prefix. Keep every matching final registration.
func writePaths(w io.Writer, g analysis.CallGraph, match string) error {
	parents := map[int]analysis.CallEdge{}
	found := false
	for _, edge := range g.Edges {
		if _, ok := parents[edge.To]; !ok && edge.To != 0 {
			parents[edge.To] = edge
		}
		if edge.Kind != "grpc" || match != "*" && !strings.Contains(edge.RPC, match) {
			continue
		}
		found = true
		chain := []analysis.CallEdge{edge}
		for id := edge.From; id != 0; {
			p := parents[id]
			chain = append(chain, p)
			id = p.From
		}
		slices.Reverse(chain)
		start := g.Nodes[0]
		fmt.Fprintf(w, "%s · [%d] %s:%d %s\n", edge.RPC, start.Root, start.Path, start.Line, start.Name)
		for _, e := range chain {
			dest := g.Nodes[e.To]
			kind := e.Kind
			if e.RPC != "" {
				kind += " " + e.RPC
			}
			if e.Candidate {
				kind += " 候选"
			}
			fmt.Fprintf(w, "  L%d → [%s] [%d] %s:%d %s\n", e.Line, kind, dest.Root, dest.Path, dest.Line, dest.Name)
			if e.Client != nil {
				fmt.Fprintf(w, "    客户端 [%d] %s:%d\n", e.Client.Root, e.Client.Path, e.Client.Line)
			}
			if e.Registration != nil {
				fmt.Fprintf(w, "    描述 [%d] %s:%d · 注册 [%d] %s:%d\n", e.Descriptor.Root, e.Descriptor.Path, e.Descriptor.Line, e.Registration.Root, e.Registration.Path, e.Registration.Line)
			}
		}
	}
	if g.Truncated {
		fmt.Fprintln(w, "已达到深度或节点上限")
	}
	if !found {
		return fmt.Errorf("未解析到匹配的 gRPC 路径，请去掉 -rpc 查看未解析项")
	}
	return nil
}

func printCacheRoots(w io.Writer, roots []string, repos []analysis.Repository, nodes []analysis.Location, seen map[int]bool) {
	for _, n := range nodes {
		if n.Repo < len(repos) && repos[n.Repo].Cached && !seen[n.Root] {
			fmt.Fprintf(w, "[%d] %s\n", n.Root, roots[n.Root])
			seen[n.Root] = true
		}
	}
}
