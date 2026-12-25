package analysis

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/module"
	"gopkg.in/yaml.v3"
)

// A snapshot describes one environment. It is data, never a source of
// commands, network requests or module downloads.
type routeSnapshot struct {
	Environment string
	ObservedAt  string `yaml:"observedAt"`
	Deployments map[string]string
	Routes      []gatewayRoute
	docs        []configDoc
}
type gatewayRoute struct {
	Upstream                    *UpstreamEvidence `json:"-"`
	Gateway                     string
	Hours                       int
	Method, Host, Path, Service string
	Hits                        int
}
type RouteEvidence struct {
	Guard                                                  string            `json:",omitempty"`
	Disabled                                               bool              `json:",omitempty"`
	Upstream                                               *UpstreamEvidence `json:",omitempty"`
	Gateway, Path                                          string
	Hours                                                  int
	Environment, ObservedAt, Source, Host, Service, Status string
	Hits                                                   int
}

func readRoutes(file string) (*routeSnapshot, error) {
	s := &routeSnapshot{}
	if file == "" {
		return s, nil
	}
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > configLimit {
		return nil, fmt.Errorf("路由快照不可用或超过 2 MiB")
	}
	data, err := os.ReadFile(file)
	if err != nil || yaml.Unmarshal(data, s) != nil || !profileName.MatchString(s.Environment) {
		return nil, fmt.Errorf("请提供包含 environment 的 JSON 或 YAML 路由快照")
	}
	for name, v := range s.Deployments {
		if module.Check(name, v) != nil {
			return nil, fmt.Errorf("部署快照中的模块或版本无效")
		}
	}
	for _, r := range s.Routes {
		if r.Host == "" || r.Method == "" || !strings.HasPrefix(r.Path, "/") || r.Service == "" || r.Hits < 0 || strings.ContainsAny(r.Host, "/@?#") {
			return nil, fmt.Errorf("网关路由需要 host、method、path 和 service")
		}
	}
	var raw struct{ Sources []map[string]any }
	if yaml.Unmarshal(data, &raw) != nil {
		return nil, fmt.Errorf("配置快照格式错误")
	}
	if len(raw.Sources) > 0 {
		s.docs, err = decodeConfig(bytes.NewReader(data), filepath.Base(file), ".yaml")
		if err != nil {
			return nil, err
		}
		if len(s.docs) != len(raw.Sources) {
			return nil, fmt.Errorf("配置来源缺少配置项")
		}
		for i, d := range s.docs {
			if release, ok := raw.Sources[i]["release"].(int); ok {
				s.docs[i].source += fmt.Sprintf(" · 发布 %d", release)
			}
			if d.module == "" || d.env != "" && !strings.EqualFold(d.env, s.Environment) {
				return nil, fmt.Errorf("配置来源须限定 module 并与快照环境一致")
			}
		}
	}
	return s, nil
}

// Match a gateway on the configured authority and exact effective path.
// Multiple upstreams are ambiguous even if one has more hits.
func (h *httpIndex) route(f *source, r *Resource) *RouteEvidence {
	if r.Dynamic || r.BaseKey == "" || h.config == nil {
		return nil
	}
	s := h.r.config.routes
	ev := &RouteEvidence{Environment: s.Environment, ObservedAt: s.ObservedAt}
	var value string
	choose := func(docs []configDoc) bool {
		found := false
		for _, d := range docs {
			if d.module != "" && d.module != h.config.scope(f).module.Name {
				continue
			}
			v, ok := d.values[r.BaseKey]
			if !ok {
				continue
			}
			if found && value != v {
				ev.Status = "配置冲突"
				return true
			}
			found = true
			value = v
			ev.Source = d.source
			if r.switchKey != "" {
				ev.Guard = r.switchKey + " 需要 " + r.switchWant
				if val := d.switches[r.switchKey]; val != "" {
					ev.Guard += "，当前 " + val
					ev.Disabled = val != r.switchWant
				}
				if ev.Disabled {
					ev.Guard += "，当前配置不走此分支"
				}
			}
		}
		return found
	}
	if !choose(s.docs) && !choose(h.config.files(f)) {
		return nil
	}
	if ev.Status != "" {
		return ev
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(u.Host, "$*{}") {
		ev.Status = "基址不可用"
		return ev
	}
	ev.Host = strings.ToLower(u.Host)
	route := u.EscapedPath() + r.Key
	if route == "" {
		route = "/"
	}
	if r.endpoint {
		r.Key = route
	}
	ev.Path = route
	ev.Status = "仅配置"
	if h.r.config.live != nil && logPath.MatchString(route) && slices.ContainsFunc(s.docs, func(d configDoc) bool { return d.module == h.config.scope(f).module.Name && d.values[r.BaseKey] != "" }) {
		ev.Status = "网关窗口内未命中"
	}
	for _, g := range s.Routes {
		if g.Method != r.Operation || g.Path != route {
			continue
		}
		if !strings.EqualFold(g.Host, ev.Host) {
			if ev.Service == "" {
				ev.Status = "仅其他主机命中"
			}
			continue
		}
		if ev.Service != "" && (ev.Service != g.Service || (ev.Upstream == nil) != (g.Upstream == nil) || ev.Upstream != nil && *ev.Upstream != *g.Upstream) {
			ev.Upstream = nil
			ev.Service = ""
			ev.Status = "网关多目标"
			ev.Hits = 0
			return ev
		}
		ev.Upstream = g.Upstream
		ev.Gateway = g.Gateway
		ev.Hours = g.Hours
		ev.Service = g.Service
		ev.Hits += g.Hits
		ev.Status = "网关路由"
		if ev.Hits > 0 {
			ev.Status = "网关已观测"
		}
	}
	if ev.Upstream != nil && ev.Upstream.Service != "" {
		ev.Service = ev.Upstream.Service
		ev.Status = "网关已观测 · Kubernetes Service"
	} else if ev.Hits > 0 && strings.EqualFold(ev.Service, ev.Host) {
		ev.Service = ""
		ev.Status = "网关已观测（仅主机）"
	}
	return ev
}
func (e *RouteEvidence) summary() string {
	if e == nil {
		return ""
	}
	text := strings.TrimSpace(e.Environment + " " + e.Source + " " + e.Host + " " + e.Status)
	if e.Service != "" {
		text += " → " + e.Service
	}
	if e.Hits > 0 {
		text += fmt.Sprintf("（%d 次）", e.Hits)
	}
	if e.Guard != "" {
		text += " · " + e.Guard
	}
	if e.ObservedAt != "" {
		text += " · " + e.ObservedAt
	}
	return text
}

// Keep the client's generated types pinned to go.mod. Only the server
// registration crosses to the deployed revision of the same wire service.
func (r *resolver) deployedServer(t named, svc service, method string) (service, string, bool) {
	if r.config.routes == nil || t.pkg.cacheKey == "" {
		return svc, "", true
	}
	name, old, _ := strings.Cut(t.pkg.cacheKey, "@")
	v := r.config.routes.Deployments[name]
	if v == "" || v == old {
		return svc, "", true
	}
	var found service
	for k, c := range r.services {
		if k.pkg.cacheKey != name+"@"+v || c.wire != svc.wire || c.methods[method] != svc.methods[method] {
			continue
		}
		if found.wire != "" && found.loc != c.loc {
			return svc, "部署版本注册不唯一", false
		}
		found = c
	}
	note := "客户端 " + old + " · 部署 " + v
	if found.wire == "" {
		return svc, note + " 未找到相同 RPC 描述", false
	}
	return found, note, true
}
