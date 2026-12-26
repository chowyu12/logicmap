package analysis

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// UpstreamEvidence keeps the network identity separate from the repository.
// An address alone, or a Service name alone, does not identify a checkout.
type UpstreamEvidence struct {
	Address, Backend, Namespace, Service, Workload, Module, Revision, Issue string
}
type serviceCandidate struct {
	ClusterIP               string `json:"cluster_ip"`
	Name, Namespace, Module string
	Ports                   []struct {
		Port     uint16
		Protocol string
	}
	Selector map[string]string
	Workload workload
}

func (d discoveryRules) bindUpstream(addr netip.AddrPort, rows []serviceCandidate) UpstreamEvidence {
	u := UpstreamEvidence{Address: addr.String()}
	var matches []serviceCandidate
	for _, row := range rows {
		ip, err := netip.ParseAddr(row.ClusterIP)
		if err != nil || ip != addr.Addr() {
			continue
		}
		for _, port := range row.Ports {
			if port.Port == addr.Port() && port.Protocol == "TCP" {
				matches = append(matches, row)
				break
			}
		}
	}
	if len(matches) != 1 {
		u.Issue = "未找到唯一的 Kubernetes Service 和工作负载"
		return u
	}
	row := matches[0]
	if !serviceToken.MatchString(row.Name) || !serviceToken.MatchString(row.Namespace) {
		u.Issue = "Service 标识无效"
		return u
	}
	u.Service = row.Name
	u.Namespace = row.Namespace
	w := row.Workload
	if w.Namespace != row.Namespace || !serviceToken.MatchString(w.Name) || len(row.Selector) == 0 {
		u.Issue = "缺少同命名空间工作负载"
		return u
	}
	for k, v := range row.Selector {
		if label, ok := w.Labels[k]; !ok || label != v {
			u.Issue = "Service 选择器与工作负载不符"
			return u
		}
	}
	u.Workload = w.Name
	if len(w.Images) != 1 {
		u.Issue = "未确认唯一业务镜像"
		return u
	}
	idx := strings.LastIndex(w.Images[0], ":")
	if idx <= strings.LastIndex(w.Images[0], "/") {
		u.Issue = "镜像缺少版本"
		return u
	}
	s := liveService{Image: w.Images[0][:idx], Workload: w.Name, TagPattern: d.TagPattern}
	rev, err := s.revision([]workload{w})
	if err != nil {
		u.Issue = err.Error()
		return u
	}
	u.Revision = rev
	if !strings.HasPrefix(row.Module, strings.TrimSuffix(d.ModulePrefix, "/")+"/") || module.CheckPath(row.Module) != nil {
		u.Issue = "缺少范围内的仓库模块"
		return u
	}
	u.Module = row.Module
	return u
}

func (run *liveRun) resolveUpstream(address, backend string) *UpstreamEvidence {
	if run.profile.Upstreams == nil || run.profile.Discovery == nil || address == "" {
		return nil
	}
	addr, err := netip.ParseAddrPort(address)
	if err != nil || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return &UpstreamEvidence{Issue: "上游地址不唯一或格式无效"}
	}
	if run.upstreams == nil {
		run.upstreams = map[string]UpstreamEvidence{}
	}
	u, ok := run.upstreams[address]
	if !ok {
		if len(run.upstreams) >= 12 {
			return &UpstreamEvidence{Issue: "超过上游查询上限"}
		}
		var rows []serviceCandidate
		if err := run.profile.Upstreams.read(context.Background(), &rows, "{{address}}", addr.String(), "{{ip}}", addr.Addr().String(), "{{port}}", fmt.Sprint(addr.Port())); err != nil {
			u = UpstreamEvidence{Address: address, Issue: "读取 Kubernetes 映射失败"}
		} else {
			u = run.profile.Discovery.bindUpstream(addr, rows)
		}
		run.upstreams[address] = u
	}
	if backend != "" && !logPath.MatchString(backend) {
		u.Issue = "无法确认转发路径"
	} else {
		u.Backend = backend
	}
	return &u
}

// Use an isolated index for the exact deployed HTTP module. Directly required
// RPC modules already pinned by the outer trace use their deployment version.
func (h *httpIndex) upstreamRoute(method, route string, u *UpstreamEvidence) HTTPResolution {
	fail := func(reason string) HTTPResolution { return HTTPResolution{Note: reason} }
	if u.Issue != "" {
		return fail(u.Issue)
	}
	if u.Backend != "" {
		route = u.Backend
	}
	key := strings.Join([]string{u.Module, u.Revision, u.Service, method, route}, " ")
	if prev := h.resolved[key]; prev != nil {
		return *prev
	}
	v, err := cachedDeployment(u.Module, u.Revision)
	if err != nil && h.r.config.live.profile.Discovery.FetchMissing {
		v, err = resolveRevision(context.Background(), u.Module, u.Revision)
	}
	if err != nil {
		return fail("未取得已部署提交的源码")
	}
	dir, err := moduleDir(u.Module + "@" + v)
	if err != nil {
		return fail("部署版本无效")
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return fail("缺少模块清单")
	}
	spec, err := modfile.ParseLax("go.mod", data, nil)
	if err != nil {
		return fail("模块清单无法解析")
	}
	paths := []string{dir}
	for _, req := range spec.Require {
		if req.Indirect {
			continue
		}
		if version := h.r.config.routes.Deployments[req.Mod.Path]; version != "" {
			if root, e := moduleDir(req.Mod.Path + "@" + version); e == nil {
				paths = append(paths, root)
			}
		}
	}
	o := TraceOptions{SKU: h.r.config.SKU, upstream: true, HTTPMethod: method, URL: route, Logic: true, Root: -1, Depth: h.r.config.Depth, routes: h.r.config.routes}
	r := newResolver(o)
	ws, err := indexScope(paths, r.collect, &o)
	if err != nil {
		return fail("部署源码索引失败")
	}
	api, err := ws.FindAPI(method, route, 0)
	if err != nil || api.Registration == nil || api.Entry == nil {
		return fail("部署模块内没有唯一匹配的 HTTP 注册和处理函数")
	}
	r.discover()
	idx := httpIndex{r: r, ws: ws}
	result := idx.goRoute(api)
	if result.Handler != "" {
		result.Service = u.Service
	}
	h.resolved[key] = result
	return *result
}
