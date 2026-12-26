package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/module"
)

// Only the private profile defines executable commands and the permitted
// module namespace. Source-controlled data is limited to validated names.
type discoveryRules struct {
	FetchMissing                       bool
	ModulePrefix, Workload, TagPattern string
	AppKeys                            []string
	Apollo                             liveQuery
}
type ServiceMapping struct {
	Namespace, Workload, Image, Revision, Application, Source, Issue string
	Local                                                            bool
	Keys                                                             []string
}
type discoveredModule struct {
	src   *source
	local bool
}

var serviceToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,126}$`)

func (d discoveryRules) validate() error {
	if module.CheckPath(strings.TrimSuffix(d.ModulePrefix, "/")) != nil || !strings.Contains(d.Workload, "{{module}}") || len(d.AppKeys) == 0 || !strings.Contains(strings.Join(d.Apollo.Command, " "), "{{app}}") {
		return fmt.Errorf("自动发现需要模块范围、工作负载模板、应用配置项和 Apollo 模板")
	}
	if re, err := regexp.Compile(d.TagPattern); err != nil || re.NumSubexp() != 1 {
		return fmt.Errorf("自动发现需要镜像版本捕获组")
	}
	return nil
}
func (run *liveRun) modules(g *CallGraph, methods []*method, cfg *redisConfigs) map[string]discoveredModule {
	modules := map[string]discoveredModule{}
	add := func(id int) {
		f := methods[id].src
		name := cfg.scope(f).module.Name
		if !strings.HasPrefix(name, strings.TrimSuffix(run.profile.Discovery.ModulePrefix, "/")+"/") || module.CheckPath(name) != nil {
			return
		}
		for _, s := range run.profile.Services {
			if s.Module == name {
				return
			}
		}
		modules[name] = discoveredModule{f, !cfg.repos[f.repo].Cached}
	}
	add(0)
	for _, edge := range g.Edges {
		if edge.RPC != "" {
			add(edge.To)
		}
	}
	return modules
}
func serviceNameFor(name string) string {
	if prefix, _, ok := module.SplitPathVersion(name); ok {
		name = prefix
	}
	return path.Base(name)
}
func (d discoveryRules) bind(name string, rows []workload) (liveService, error) {
	token := serviceNameFor(name)
	svc := liveService{Module: name, Workload: strings.ReplaceAll(d.Workload, "{{module}}", token), TagPattern: d.TagPattern}
	for _, w := range rows {
		if w.Metadata.Name != "" {
			w.Name = w.Metadata.Name
			w.Namespace = w.Metadata.Namespace
			for _, c := range w.Spec.Template.Spec.Containers {
				w.Images = append(w.Images, c.Image)
			}
		}
		if w.Name != svc.Workload {
			continue
		}
		for _, image := range w.Images {
			j := strings.LastIndex(image, ":")
			if j <= strings.LastIndex(image, "/") || j < 1 || path.Base(image[:j]) != token {
				continue
			}
			if svc.Image != "" {
				return svc, fmt.Errorf("多个镜像匹配")
			}
			svc.Namespace = w.Namespace
			svc.Image = image[:j]
		}
	}
	if svc.Image == "" {
		return svc, fmt.Errorf("未匹配工作负载与镜像")
	}
	return svc, nil
}

// Re-index only when a reachable RPC has a newly resolved server revision.
// Deployment changes can introduce further RPCs. Bound the number of rounds.
func (run *liveRun) discover(g *CallGraph, methods []*method, cfg *redisConfigs) error {
	mods := run.modules(g, methods, cfg)
	count := map[string]int{}
	var pending, tokens []string
	for name := range mods {
		token := serviceNameFor(name)
		count[token]++
		if run.summary.Mappings[name] == nil {
			pending = append(pending, name)
			tokens = append(tokens, token)
		}
	}
	for name := range mods {
		if count[serviceNameFor(name)] > 1 && run.snapshot.Deployments[name] != "" {
			return fmt.Errorf("部署依赖中发现同名模块 %s，已停止自动匹配", name)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if len(run.summary.Mappings)+len(pending) > 64 {
		return fmt.Errorf("自动发现超出 64 个模块")
	}
	slices.Sort(tokens)
	for _, token := range tokens {
		if !serviceToken.MatchString(token) {
			return fmt.Errorf("模块短名无法作为工作负载标识")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var rows []workload
	if err := run.profile.Kubernetes.read(ctx, &rows, "{{modules}}", strings.Join(tokens, ",")); err != nil {
		return fmt.Errorf("Kubernetes · %w", err)
	}
	type result struct {
		name, v string
		err     error
	}
	done := make(chan result, len(pending))
	jobs := make(chan struct{}, 4)
	n := 0
	for _, name := range pending {
		m := &ServiceMapping{Local: mods[name].local}
		run.summary.Mappings[name] = m
		if count[serviceNameFor(name)] != 1 {
			m.Issue = "模块短名冲突"
			continue
		}
		svc, err := run.profile.Discovery.bind(name, rows)
		if err != nil {
			m.Issue = err.Error()
			continue
		}
		rev, err := svc.revision(rows)
		if err != nil {
			m.Issue = err.Error()
			continue
		}
		m.Namespace = svc.Namespace
		m.Workload, m.Image, m.Revision = svc.Workload, svc.Image, rev
		if m.Local {
			continue
		}
		if run.rounds >= 3 {
			m.Issue = "已达部署递归上限"
			continue
		}
		n++
		go func() {
			jobs <- struct{}{}
			defer func() { <-jobs }()
			v, err := cachedDeployment(name, rev)
			if err != nil {
				v, err = resolveRevision(ctx, name, rev)
			}
			done <- result{name, v, err}
		}()
	}
	for range n {
		res := <-done
		if res.err != nil {
			run.summary.Mappings[res.name].Issue = res.err.Error()
			continue
		}
		run.snapshot.Deployments[res.name] = res.v
		run.retry = true
	}
	if run.retry {
		run.rounds++
	}
	return nil
}

func appIdentity(docs []configDoc, keys []string, env string) (string, string) {
	for _, key := range keys {
		for _, specific := range []bool{true, false} {
			app, source := "", ""
			for _, doc := range docs {
				if (doc.env != "") != specific || specific && doc.env != env {
					continue
				}
				v, ok := doc.values[key]
				if !ok {
					continue
				}
				if !serviceToken.MatchString(v) || app != "" && app != v {
					return "", ""
				}
				app, source = v, doc.source+" · "+key
			}
			if app != "" {
				return app, source
			}
		}
	}
	return "", ""
}
func (b *flowBuilder) discoverApps(run *liveRun, cfg *redisConfigs) {
	mods := run.modules(b.graph, b.methods, cfg)
	keys := map[string][]string{}
	switches := map[string][]string{}
	for site, r := range b.resources {
		if r.System == "HTTP" && r.BaseKey != "" && (r.Key != "" || r.endpoint) {
			name := cfg.scope(b.methods[site.id].src).module.Name
			keys[name] = append(keys[name], r.BaseKey)
			r.switchKey, r.switchWant = requestSwitch(b.methods[site.id], site.pos, r.BaseKey)
			if r.switchKey != "" {
				switches[name] = append(switches[name], r.switchKey)
			}
		}
	}
	d := run.profile.Discovery
	run.snapshot.docs = run.snapshot.docs[:len(run.profile.Services)]
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	type result struct {
		name string
		doc  configDoc
		err  error
	}
	done := make(chan result, len(mods))
	jobs := make(chan struct{}, 4)
	n := 0
	for _, name := range slices.Sorted(maps.Keys(mods)) {
		m := run.summary.Mappings[name]
		if m == nil || m.Workload == "" || m.Issue != "" {
			continue
		}
		slices.Sort(keys[name])
		m.Keys = slices.Compact(keys[name])
		m.Application, m.Source = appIdentity(cfg.files(mods[name].src), d.AppKeys, run.profile.Environment)
		if m.Application == "" {
			m.Issue = "未找到唯一 Apollo 应用"
			continue
		}
		var prefixes []string
		for _, q := range b.queries {
			if q.sku != nil && q.sku.module == name && q.sku.keyItem != "" {
				prefixes = append(prefixes, q.sku.keyItem)
			}
		}
		s := liveService{prefixes: prefixes, switches: switches[name], Module: name, Keys: m.Keys, Apollo: d.Apollo}
		s.Apollo.Command = slices.Clone(s.Apollo.Command)
		for i, v := range s.Apollo.Command {
			s.Apollo.Command[i] = strings.ReplaceAll(v, "{{app}}", m.Application)
		}
		n++
		go func() {
			jobs <- struct{}{}
			defer func() { <-jobs }()
			doc, err := s.config(ctx)
			done <- result{name, doc, err}
		}()
	}
	for range n {
		res := <-done
		m := run.summary.Mappings[res.name]
		if res.err != nil {
			m.Issue = "Apollo · " + res.err.Error()
			if len(res.doc.values) == 0 {
				continue
			}
		}
		res.doc.source = m.Application + " · " + res.doc.source
		run.summary.Releases[res.name] = res.doc.source
		run.snapshot.docs = append(run.snapshot.docs, res.doc)
	}
}

func observedPaths(b *flowBuilder, cfg *redisConfigs, docs []configDoc) (paths, hosts []string, wanted []gatewayRoute) {
	for site, r := range b.resources {
		if r.System != "HTTP" || r.Key == "" && !r.endpoint {
			continue
		}
		name := cfg.scope(b.methods[site.id].src).module.Name
		for _, doc := range docs {
			if doc.module == name && doc.values[r.BaseKey] != "" {
				u, _ := url.Parse(doc.values[r.BaseKey])
				route := u.EscapedPath() + r.Key
				if route == "" {
					route = "/"
				}
				if !logPath.MatchString(route) {
					continue
				}
				wanted = append(wanted, gatewayRoute{Host: strings.ToLower(u.Host), Path: route, Method: r.Operation})
				paths = append(paths, route)
				hosts = append(hosts, strings.ToLower(u.Host))
			}
		}
	}
	return
}

// Reuse a version only when the local Go download metadata identifies a
// single commit and the corresponding source directory is still present.
func cachedDeployment(name, rev string) (string, error) {
	miss := fmt.Errorf("no cached revision")
	escaped, err := module.EscapePath(name)
	if err != nil || !revisionID.MatchString(rev) {
		return "", miss
	}
	dir := filepath.Join(moduleCache(), "cache", "download", filepath.FromSlash(escaped), "@v")
	entries, _ := os.ReadDir(dir)
	found := ""
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".info") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		var info struct {
			Version string
			Origin  struct{ Hash string }
		}
		if err != nil || json.Unmarshal(data, &info) != nil || !strings.HasPrefix(info.Origin.Hash, rev) || len(info.Origin.Hash) != 40 || info.Version+".info" != entry.Name() {
			continue
		}
		p, err := moduleDir(name + "@" + info.Version)
		if err != nil {
			continue
		}
		if _, err = os.Stat(filepath.Join(p, "go.mod")); err != nil {
			continue
		}
		if found != "" {
			return "", miss
		}
		found = info.Version
	}
	if found == "" {
		return "", miss
	}
	return found, nil
}

func (run *liveRun) fillClients(missing []string) {
	d := run.profile.Discovery
	if !d.FetchMissing || run.clientRounds >= 3 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	jobs := make(chan struct{}, 4)
	results := make(chan Download, len(missing))
	n := 0
	for _, key := range missing {
		if len(run.attempted) >= 12 || run.attempted[key] || !strings.HasPrefix(key, strings.TrimSuffix(d.ModulePrefix, "/")+"/") {
			continue
		}
		run.attempted[key] = true
		n++
		go func() {
			jobs <- struct{}{}
			defer func() { <-jobs }()
			res := Download{Module: key}
			if err := downloadModule(ctx, key); err != nil {
				res.Error = err.Error()
			}
			results <- res
		}()
	}
	if n > 0 {
		run.clientRounds++
	}
	for range n {
		res := <-results
		run.downloads = append(run.downloads, res)
		if res.Error == "" {
			run.retry = true
		}
	}
}

func (run *liveRun) finalSummary() *LiveSummary {
	l := *run.summary
	l.Mappings = maps.Clone(l.Mappings)
	l.Versions = maps.Clone(l.Versions)
	for name, m := range l.Mappings {
		if m.Application == "" && m.Issue == "" {
			delete(l.Mappings, name)
			delete(l.Versions, name)
		}
	}
	return &l
}
