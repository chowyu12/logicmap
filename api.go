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

const apiUsage = `logicmap api trace METHOD /path -ai flow|gaps|ask|impact [-question 问题] [-ai-preview] [-ai-provider codex|openai] [-ai-model 模型] [目录 ...]
logicmap api callers -func Name -ai sql -ai-path N [-ai-preview] [目录 ...]
logicmap api list [-json] [-repo N] [目录 ...]
logicmap api search 关键词 [目录 ...]
logicmap api show METHOD /path [目录 ...]
logicmap api trace METHOD /path [-live 名称 | -http-config 文件] [-fetch-deps] [-logic | -http | -db | -flow | -flow-services | -flow-core | -flow-full | -flow-html] [-rpc 关键字 | -json] [-depth 32] [-repo N] [目录 ...]
logicmap api callers -apollo 配置项或前缀* [-namespace 命名空间] [-config-env 环境] [-json | -flow-html] [目录 ...]
logicmap api callers (-redis-key 键 | -redis-prefix 前缀 | -redis-config 配置项) [-config 文件或HTTPS地址] [-config-env 环境] [-access read|write] [-json | -flow-html] [目录 ...]
logicmap api callers (-table 表名 [-column 字段] [-access read|write] | -rpc Service.Method | -func Name [-root N -file path -line N] [-sql-table 表名]) [-json | -flow-html] [目录 ...]`

func apiCommand(args []string, w io.Writer) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	op := args[0]
	if op == "callers" {
		return callers(args[1:], w)
	}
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
	var format flowFormat
	var httpConfig, live, shardValues, shardProfile, shardConfig string
	var fetch, cacheSource, logic, flow bool
	depth := 32
	var ai aiOptions
	if op == "trace" {
		ai.bind(flags)
		flags.StringVar(&shardValues, "shard-values", "", "进入分表分支的数字串，逗号分隔")
		flags.StringVar(&shardConfig, "shard-config", "", "本地分表映射文件")
		flags.StringVar(&shardProfile, "shard-profile", "", "只读获取 Apollo 分表映射的本机配置名（config:环境 仅看本地配置，auto 自动发现，auto:环境 指定环境，direct:名称 直连）")
		format.bind(flags)
		flags.StringVar(&live, "live", "", "实时追踪配置名称")
		flags.StringVar(&httpConfig, "http-config", "", "HTTP 路由与部署快照文件")
		flags.BoolVar(&fetch, "fetch-deps", false, "按需下载当前调用链缺少的 go.mod 版本并重新分析")
		flags.BoolVar(&flow, "flow", false, "导出中文业务流程图（Mermaid，搭配 -json 输出结构化图）")
		flags.BoolVar(&logic, "logic", false, "整理实现逻辑")
		flags.BoolVar(&cacheSource, "cache-source", false, "在 JSON 附加命中缓存的函数源码")
		flags.IntVar(&depth, "depth", depth, "最大调用深度")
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
		if format.http && (live != "" || httpConfig != "" || flow) {
			return fmt.Errorf("-http 仅用于本地地址列表，不能与 -flow、-live 或 -http-config 同用")
		}
		if format.services && (format.full || format.core || format.db) {
			return fmt.Errorf("-flow-services 不能与 -flow-core、-flow-full 或 -db 同用")
		}
		if format.db && (flow || format.core || format.full || format.html) {
			return fmt.Errorf("-db 与流程图选项请分别使用")
		}
		if format.core && (format.full || format.html) {
			return fmt.Errorf("-flow-core 不能与 -flow-full 或 -flow-html 同用")
		}
		if format.html && (format.full || *jsonMode) {
			return fmt.Errorf("-flow-html 不能与 -json 或 -flow-full 同用")
		}
		flow = flow || format.http || format.full || format.core || format.html || format.db || format.services
		if flow && rpc != "" {
			return fmt.Errorf("-flow 不能与 -rpc 同用")
		}
		if *jsonMode && rpc != "" {
			return fmt.Errorf("-rpc 和 -json 请分别使用")
		}
		if ai.mode != "" {
			if !oneOf(ai.mode, "flow", "gaps", "ask", "impact") || live != "" || fetch || httpConfig != "" || shardConfig != "" || shardProfile != "" || shardValues != "" || flow || rpc != "" {
				return fmt.Errorf("AI 仅支持独立的本地源码分析")
			}
			logic = true
		}
		g, err := analysis.Trace(paths, analysis.TraceOptions{HTTPAddressesOnly: live == "" && httpConfig == "", ShardConfig: shardConfig, ShardValues: shardValues, ShardProfile: shardProfile, LiveProfile: live, HTTPConfig: httpConfig, FetchDeps: fetch, Logic: logic || flow, CacheSource: cacheSource, HTTPMethod: pos[0], URL: pos[1], Repo: *repo, Root: -1, Depth: depth})
		if err != nil {
			return err
		}
		if ai.mode != "" {
			c, err := analysis.TraceContext(paths, g, ai.mode, ai.question)
			if err != nil {
				return err
			}
			return ai.run(w, c, *jsonMode)
		}
		return format.output(w, g, flow, *jsonMode, rpc)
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

func callers(args []string, w io.Writer) error {
	flags := flag.NewFlagSet("api callers", flag.ContinueOnError)
	var ai aiOptions
	ai.bind(flags)
	var o analysis.TraceOptions
	flags.StringVar(&o.Func, "func", "", "函数名，可带接收者")
	flags.StringVar(&o.File, "file", "", "相对根目录的文件路径")
	flags.IntVar(&o.Line, "line", 0, "函数声明行")
	flags.IntVar(&o.Root, "root", -1, "根目录编号")
	sqlTable := flags.String("sql-table", "", "函数反查只显示指定 SQL 表组")
	flowHTML := flags.Bool("flow-html", false, "导出反向依赖交互流程图")
	var apollo analysis.ApolloTarget
	flags.StringVar(&apollo.Key, "apollo", "", "本地 Apollo 配置项或以 * 结尾的前缀")
	flags.StringVar(&apollo.Namespace, "namespace", "", "限定 Apollo 命名空间")
	var redis analysis.RedisTarget
	flags.StringVar(&redis.ConfigKey, "redis-config", "", "按配置项名反查 Redis 调用")
	flags.StringVar(&redis.Source, "config", "", "配置文件或 HTTPS 快照地址")
	flags.StringVar(&redis.Env, "config-env", "", "配置环境")
	flags.StringVar(&redis.Key, "redis-key", "", "精确匹配 Redis Key")
	flags.StringVar(&redis.Prefix, "redis-prefix", "", "按 Redis Key 前缀查询")
	var db analysis.DatabaseTarget
	flags.StringVar(&db.Table, "table", "", "数据库表名")
	flags.StringVar(&db.Column, "column", "", "字段名")
	flags.StringVar(&db.Access, "access", "", "read 或 write，默认全部")
	rpc := flags.String("rpc", "", "gRPC 服务名.方法名")
	jsonMode := flags.Bool("json", false, "输出 JSON")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if *sqlTable != "" && o.Func == "" {
		return fmt.Errorf("-sql-table 仅适用于 -func 反查")
	}
	if *flowHTML && *jsonMode {
		return fmt.Errorf("-flow-html 不能与 -json 同用")
	}
	var g analysis.CallerReport
	var err error
	nr := 0
	flags.Visit(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "redis-") {
			nr++
		}
	})
	if ai.mode != "" && (ai.mode != "sql" || o.Func == "" || *flowHTML || redis.Source != "" || nr > 0 || apollo.Key != "" || db.Table != "" || *rpc != "") {
		return fmt.Errorf("AI SQL 请指定 -func 和 -ai-path，仅读取本地源码")
	}
	if apollo.Key != "" || apollo.Namespace != "" {
		if nr != 0 || redis.Source != "" || db.Table != "" || db.Column != "" || db.Access != "" || *rpc != "" || o.Func != "" || o.File != "" || o.Line != 0 || o.Root != -1 {
			return fmt.Errorf("Apollo 反查只能指定一种目标，仅读取本地配置")
		}
		apollo.Env = redis.Env
		g, err = analysis.ApolloCallers(flags.Args(), apollo)
	} else if nr == 0 && (redis.Source != "" || redis.Env != "") {
		return fmt.Errorf("配置选项仅适用于 Redis 或 Apollo 反查")
	} else if nr > 0 {
		if nr > 1 || db.Table != "" || db.Column != "" || *rpc != "" || o.Func != "" || o.File != "" || o.Line != 0 || o.Root != -1 {
			return fmt.Errorf("Redis 反查只能指定一种查询目标")
		}
		redis.Access = db.Access
		g, err = analysis.RedisCallers(flags.Args(), redis)
	} else if db.Table != "" || db.Column != "" || db.Access != "" {
		if *rpc != "" || o.Func != "" || o.File != "" || o.Line != 0 || o.Root != -1 {
			return fmt.Errorf("表反查不能与函数或 gRPC 参数混用")
		}
		g, err = analysis.DatabaseCallers(flags.Args(), db)
	} else {
		g, err = analysis.Callers(flags.Args(), *rpc, o)
	}
	if err != nil {
		return err
	}
	if *sqlTable != "" {
		if !g.SelectTableGroup(*sqlTable) {
			return fmt.Errorf("未匹配到 SQL 表组 %q", *sqlTable)
		}
	}
	if ai.mode != "" {
		c, err := analysis.SQLContext(flags.Args(), g, ai.index)
		if err != nil {
			return err
		}
		return ai.run(w, c, *jsonMode)
	}
	if *flowHTML {
		return writeCallerHTML(w, g)
	}
	if *jsonMode {
		return json.NewEncoder(w).Encode(g)
	}
	target := g.RPC
	if g.Apollo != nil {
		target = "Apollo " + g.Apollo.Key
	}
	if g.Redis != nil {
		target = "Redis Key " + redis.Key
		if redis.ConfigKey != "" {
			target = "Redis 配置项 " + redis.ConfigKey
		}
		if redis.Prefix != "" {
			target = "Redis 前缀 " + redis.Prefix
		}
	}
	if g.Database != nil {
		target = db.Table
		if db.Column != "" {
			target += "." + db.Column
		}
	}
	if n := g.Function; n != nil {
		target = fmt.Sprintf("%s [%d] %s:%d", n.Name, n.Root, n.Path, n.Line)
	}
	fmt.Fprintf(w, "%s · 命中 %d / %d 个 HTTP API · %d 个入口未解析 · %d 处调用未解析\n", target, g.MatchedAPIs, g.TotalAPIs, g.MissingEntries, g.Gaps)
	if g.Apollo != nil {
		fmt.Fprintf(w, "按 HTTP 方法和路径去重 %d 条路由 · %d 条依赖路径 · 同一路由在不同仓库分别保留。前缀匹配不能确认具体配置值。\n", g.DistinctRoutes, len(g.Matches))
	}
	if g.UnknownKeys > 0 {
		fmt.Fprintf(w, "%d 处 Redis 键无法静态确定，仅按配置项可查看关联路径\n", g.UnknownKeys)
		for _, issue := range g.RedisIssues {
			fmt.Fprintf(w, "  %s · %s · %s · %s/%s:%d\n", issue.Operation, issue.Key, issue.Evidence, g.Roots[issue.Site.Root], issue.Site.Path, issue.Site.Line)
		}
	}
	for _, warning := range g.Warnings {
		fmt.Fprintln(w, warning)
	}
	seen := map[int]bool{}
	for _, p := range g.Matches {
		printCacheRoots(w, g.Roots, g.Repositories, p.Nodes, seen)
	}
	if len(g.TableGroups) > 0 {
		fmt.Fprintf(w, "按表分组 · %d 个不同 HTTP API · %d 条原始路径 · 同一关联查询可出现在多个组\n", g.DistinctRoutes, len(g.Matches))
		for _, group := range g.TableGroups {
			fmt.Fprintf(w, "\n## %s · %d 个 API · %d 条路径\n", group.Table, group.Routes, len(group.Paths))
			for _, index := range group.Paths {
				fmt.Fprintf(w, "\n路径 %d · -ai-path %d\n", index+1, index+1)
				printCallerPath(w, g, g.Matches[index])
			}
		}
	} else {
		for _, p := range g.Matches {
			printCallerPath(w, g, p)
		}
	}
	return nil
}

func printCallerPath(w io.Writer, g analysis.CallerReport, p analysis.CallerPath) {
	fmt.Fprintf(w, "\n%s %s [repo %d]\n", p.Method, p.Path, p.Repo)
	if a := p.Access; a != nil {
		mode := "读取"
		if a.Write {
			mode = "写入"
			if a.Read {
				mode = "读写"
			}
		}
		fmt.Fprintf(w, "  %s · %s · %s [%d] %s:%d\n", mode, a.Operation, strings.Join(a.Roles, "、"), a.Site.Root, a.Site.Path, a.Site.Line)
		if a.Candidate {
			fmt.Fprintln(w, "  字段归属为候选")
		}
	}
	if p.Apollo != nil && p.Candidate {
		fmt.Fprintln(w, "  候选路径，请核对")
	}
	for i, n := range p.Nodes {
		fmt.Fprintf(w, "  %s [%d] %s:%d\n", n.Name, n.Root, n.Path, n.Line)
		if a := p.Apollo; a != nil && a.Before == i {
			fmt.Fprintf(w, "    配置依赖 · %s / %s · %s\n    %s\n    使用位置 · [%d] %s:%d\n", a.Namespace, a.Key, a.Source, a.Read, a.Site.Root, a.Site.Path, a.Site.Line)
		}
		if i < len(p.Edges) {
			e := p.Edges[i]
			label := e.Kind
			if e.RPC != "" {
				label = "gRPC " + e.RPC
			}
			if e.Candidate {
				label += " (候选)"
			}
			if e.To < 0 {
				label += " (服务实现未解析)"
			}
			fmt.Fprintf(w, "    ↓ L%d %s\n", e.Line, label)
		}
	}
	if a := p.Apollo; a != nil {
		if q := a.Query; q != nil {
			op := q.Operation
			if op == "" {
				op = "SELECT"
			}
			fmt.Fprintf(w, "  数据库 · %s · %s · %s\n", op, q.Instance, strings.Join(q.Tables, "、"))
			for _, line := range q.FlowLines {
				fmt.Fprintln(w, "   ", line)
			}
			for _, ev := range q.Evidence {
				if ev.Name == "执行查询" || ev.Name == "执行 SQL" {
					fmt.Fprintf(w, "    SQL 位置 · [%d] %s:%d\n", ev.Root, ev.Path, ev.Line)
				}
			}
		}
	}
	if a := p.Redis; a != nil {
		mode := "读取"
		if a.Write {
			mode = "写入"
			if a.Read {
				mode = "读写"
			}
		}
		if p.Candidate {
			mode += "（候选）"
		}
		fmt.Fprintf(w, "    ↓ Redis %s · %s · %s [%d] %s:%d\n    过期策略 · %s", mode, a.Operation, a.Key, a.Site.Root, a.Site.Path, a.Site.Line, a.Expiry)
		if a.TTL != "" {
			fmt.Fprintf(w, "（%s）", a.TTL)
		}
		fmt.Fprintln(w)
		if a.Evidence != "" {
			fmt.Fprintln(w, "    键来源 ·", a.Evidence)
		}
		for _, n := range a.Clients {
			fmt.Fprintf(w, "    客户端实现参考 · %s [%d] %s:%d\n", n.Name, n.Root, n.Path, n.Line)
		}
	}
	if q := p.Query; q != nil {
		if p.Candidate {
			fmt.Fprintln(w, "  候选路径")
		}
		for _, line := range q.FlowLines {
			fmt.Fprintln(w, "  ", line)
		}
		for _, ev := range q.Evidence {
			fmt.Fprintf(w, "    %s · [%d] %s:%d\n", ev.Name, ev.Root, ev.Path, ev.Line)
		}
		if len(q.Branches) > 0 {
			fmt.Fprintln(w, "  ", q.SQLKind)
			for i, branch := range q.Branches {
				fmt.Fprintf(w, "  分支 %d · %s · %s\n%s\n", i+1, branch.Guard, strings.Join(branch.Tables, "、"), branch.SQL)
			}
		} else if q.SQL != "" {
			fmt.Fprintf(w, "  %s\n%s\n", q.SQLKind, q.SQL)
		}
	}
}
