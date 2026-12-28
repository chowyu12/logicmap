package analysis

import (
	"go/ast"
	"path"
	"slices"
	"strings"
)

// HTTPResolution is separate from gRPC registrations. A matching path
// identifies source candidates, not a deployed host.
type HTTPResolution struct {
	Route                  *RouteEvidence `json:",omitempty"`
	Service, Handler, Note string
	Steps                  []Location
	Queries                []DatabaseQuery
}
type httpIndex struct {
	config   *redisConfigs
	paths    []string
	ws       Workspace
	r        *resolver
	php      *phpIndex
	resolved map[string]*HTTPResolution
	missing  []string
}

func (h *httpIndex) lookup(verb, route, target string) *HTTPResolution {
	if route == "" {
		return nil
	}
	key := verb + " " + route + " " + target
	if result, ok := h.resolved[key]; ok {
		return result
	}
	if h.php == nil {
		h.php = indexPHP(h.paths, h.ws)
	}
	options := h.php.routes(route)
	if target != "" {
		options = slices.DeleteFunc(options, func(m phpMethod) bool { return m.c.service != target })
	}
	var apis []API
	for _, a := range h.ws.APIs {
		if a.Method == verb && a.Path == route && a.Registration != nil {
			if target == "" || h.apiService(a) == target {
				apis = append(apis, a)
			}
		}
	}
	result := &HTTPResolution{Note: "未找到可核实的 HTTP 注册或控制器"}
	switch {
	case len(options)+len(apis) > 1:
		result.Note = "路径有多个候选仓库，未合并数据库访问"
	case len(apis) == 1:
		result = h.goRoute(apis[0])
	case len(options) == 1:
		result = h.php.analyze(options[0], h)
	}
	h.resolved[key] = result
	return result
}

func (h *httpIndex) apiService(a API) string {
	repo := h.ws.Repositories[a.Repo]
	if repo.Path == "." {
		return path.Base(h.ws.Roots[repo.Root])
	}
	return path.Base(repo.Path)
}
func (h *httpIndex) goRoute(a API) *HTTPResolution {
	result := &HTTPResolution{Note: "按 HTTP 方法和路径匹配，部署地址待核实"}
	if a.Entry == nil {
		result.Note = a.Issue
		return result
	}
	r := *h.r
	r.entries = nil
	r.http = nil // bound nested traces; never follow network URLs
	o := TraceOptions{HTTPMethod: a.Method, URL: a.Path, Repo: a.Repo, Root: -1, Logic: true, Depth: h.r.config.Depth}
	g, err := traceIndexed(h.ws, &r, o, true)
	if err != nil {
		result.Note = err.Error()
		return result
	}
	for _, key := range g.MissingModules {
		if !slices.Contains(h.missing, key) {
			h.missing = append(h.missing, key)
		}
	}
	result.Handler = a.Entry.Name
	result.Service = h.apiService(a)
	result.Steps = []Location{*a.Registration, *a.Entry}
	seen := map[string]bool{}
	add := func(n FlowNode) {
		if n.Database == nil {
			return
		}
		q := *n.Database
		key := strings.Join(q.Path, "/") + n.Text
		if !seen[key] {
			result.Queries = append(result.Queries, q)
			seen[key] = true
		}
	}
	for _, n := range g.Flow.Nodes {
		add(n)
	}
	if g.ServiceFlow != nil {
		for _, n := range g.ServiceFlow.Nodes {
			for _, a := range n.Accesses {
				add(a)
			}
		}
	}
	if g.Truncated {
		result.Note += " · 下游调用图截断"
	}
	return result
}

func (b *flowBuilder) resolveHTTP() {
	h := b.resolver.http
	if h == nil {
		return
	}
	if h.r.config.HTTPAddressesOnly {
		b.addressList(h.config)
		return
	}
	if live := h.r.config.live; live != nil {
		live.summary.Requests = nil
		if live.profile.Discovery != nil {
			b.discoverApps(live, h.config)
		}
		paths, hosts, wanted := observedPaths(b, h.config, live.snapshot.docs)
		live.err = live.gateway(paths, hosts, wanted...)
		if live.err != nil {
			return
		}
	}
	for site, r := range b.resources {
		if r.System == "HTTP" {
			ev := h.route(b.methods[site.id].src, r)
			target := ""
			if ev != nil {
				target = ev.Service
			}
			match := HTTPResolution{Note: "运行时地址未确定"}
			if ev != nil && ev.Upstream != nil {
				match = h.upstreamRoute(r.Operation, ev.Path, ev.Upstream)
			} else if r.Key != "" && (ev == nil || ev.Status != "网关已观测（仅主机）") {
				match = *h.lookup(r.Operation, r.Key, target)
			}
			match.Route = ev
			if ev != nil {
				if ev.Upstream == nil && ev.Status == "网关已观测（仅主机）" || ev.Status == "网关多目标" || ev.Status == "配置冲突" || ev.Status == "仅其他主机命中" {
					match = HTTPResolution{Route: ev, Note: "目标未核实，未关联数据库"}
				}
				if target != "" && match.Handler != "" {
					_, extra, _ := strings.Cut(match.Note, "待核实")
					match.Note = "已按基址、方法和路径匹配服务，处理函数由源码推断" + extra
				}
				match.Note += " · " + ev.summary()
			}
			if r.BaseKey != "" {
				match.Note += " · 基址配置项 " + r.BaseKey
			}
			if r.BaseField != "" {
				match.Note += " · 基址字段 " + r.BaseField + "，实际主机待确认"
			}
			r.HTTP = &match
			if live := h.r.config.live; live != nil {
				req := RequestEvidence{Module: h.config.scope(b.methods[site.id].src).module.Name, Method: r.Operation, Host: r.Host, Path: r.Key, Config: r.BaseKey, Site: r.Site, Status: "缺少网关主机依据"}
				switch {
				case r.Dynamic:
					req.Status = "运行时地址未确定"
				case ev != nil:
					if ev.Upstream != nil {
						req.Implementation = &match
					}
					req.Gateway = ev.Gateway
					req.Hours = ev.Hours
					if ev.Path != "" {
						req.Path = ev.Path
					}
					req.Status = ev.Status
					req.Host = ev.Host
					req.Hits = ev.Hits
					req.Service = ev.Service
				case r.Host != "":
					req.Status = "源码指定主机，未查内部网关"
				case r.BaseKey != "":
					req.Status = "未解析配置项"
				}
				live.summary.Requests = append(live.summary.Requests, req)
			}
		}
	}
	if live := h.r.config.live; live != nil {
		slices.SortFunc(live.summary.Requests, func(a, b RequestEvidence) int {
			if a.Module != b.Module {
				return strings.Compare(a.Module, b.Module)
			}
			if a.Site.Path != b.Site.Path {
				return strings.Compare(a.Site.Path, b.Site.Path)
			}
			return a.Site.Line - b.Site.Line
		})
	}
	for _, key := range h.missing {
		if !slices.Contains(b.graph.MissingModules, key) {
			b.graph.MissingModules = append(b.graph.MissingModules, key)
		}
	}
}

func (w *serviceWalk) httpCall(i int, c *ast.CallExpr, r *Resource, next int) int {
	match := r.HTTP
	lane := w.serviceLane
	w.serviceLane = match.Service
	title := match.Handler
	if j := strings.LastIndex(title, "\\"); j >= 0 {
		title = title[j+1:]
	}
	recv := w.add(i, c, "HTTP 实现", title, next)
	server := &w.Nodes[recv-1]
	server.HTTP = match
	server.Candidate = match.Route == nil || match.Route.Service == "" || match.Route.Disabled
	if match.Route != nil && match.Route.Disabled {
		server.Text += "（当前配置未启用）"
	}
	if len(match.Steps) > 0 {
		server.Line = match.Steps[0].Line
		server.EndLine = server.Line
	}
	frame := flowFrame{flowBuilder: w.flowBuilder, id: i}
	prefix := append(frame.callPath(), r.Operation+" "+r.Key)
	for _, db := range match.Queries {
		q := db
		q.Path = append(slices.Clone(prefix), db.Path...)
		line := 0
		if len(q.Evidence) > 0 {
			line = q.Evidence[0].Line
		}
		server.Accesses = append(server.Accesses, FlowNode{Kind: "数据库查询", Text: q.summary(), Service: match.Service, ServiceLane: match.Service, Database: &q, Candidate: true, Line: line})
	}
	w.serviceLane = lane
	start := w.add(i, c, "HTTP", r.Operation+" "+r.Key, recv)
	n := &w.Nodes[start-1]
	n.Callee = match.Service
	if match.Route != nil && match.Route.Disabled {
		n.Text += "（当前配置未启用）"
	}
	n.Candidate = server.Candidate
	resource := *r
	resource.Path = frame.callPath()
	n.Resource = &resource
	return start
}
