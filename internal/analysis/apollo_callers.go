package analysis

import (
	"fmt"
	"slices"
	"strings"
)

type ApolloTarget struct{ Key, Namespace, Env string }
type ApolloAccess struct {
	Before                       int
	Namespace, Key, Source, Read string
	Site                         Location
	Query                        *DatabaseQuery `json:",omitempty"`
}

func ApolloCallers(paths []string, t ApolloTarget) (CallerReport, error) {
	if !baseKeyName.MatchString(strings.TrimSuffix(t.Key, "*")) || t.Namespace != "" && !serviceToken.MatchString(t.Namespace) || t.Env != "" && !profileName.MatchString(t.Env) {
		return CallerReport{}, fmt.Errorf("请输入配置项或末尾带 * 的前缀，并检查命名空间和环境")
	}
	return callers(paths, "", TraceOptions{Root: -1, Repo: -1, Logic: true, shards: &shardLookup{configOnly: true, configEnv: t.Env}}, nil, nil, &t)
}
func (t ApolloTarget) matches(ns, key string) bool {
	if ns == "" || key == "" || t.Namespace != "" && t.Namespace != ns {
		return false
	}
	if prefix, ok := strings.CutSuffix(t.Key, "*"); ok {
		return strings.HasPrefix(key, prefix) || strings.HasSuffix(key, "*") && strings.HasPrefix(prefix, strings.TrimSuffix(key, "*"))
	}
	return key == t.Key || strings.HasSuffix(key, "*") && strings.HasPrefix(t.Key, strings.TrimSuffix(key, "*"))
}

func (out *CallerReport) apolloPaths(ws Workspace, roots []string, entries map[Location]*method, incoming map[*method][]arc, queue []*method, r *resolver) {
	cfg := &redisConfigs{repos: ws.Repositories, roots: roots, resolver: r, local: map[configScope][]configDoc{}, namespaces: map[configScope]map[string]string{}}
	r.http = &httpIndex{config: cfg, r: r, ws: ws, paths: roots, resolved: map[string]*HTTPResolution{}}
	b, ids := callerGraph(queue, incoming)
	b.resolver = r
	b.graph.Repositories = ws.Repositories
	for _, m := range queue {
		b.graph.Nodes = append(b.graph.Nodes, m.loc)
	}
	r.infraBindings(b.graph, queue)
	b.discoverQueries(func(int) {})
	b.bindQueryInstances()
	emit := func(m *method, tail []arc, a *ApolloAccess) {
		start := len(out.Matches)
		out.paths(ws.APIs, entries, incoming, m, nil, tail, nil)
		for i := start; i < len(out.Matches); i++ {
			p := &out.Matches[i]
			hit := *a
			hit.Before = len(p.Nodes) - len(tail) - 1
			p.Apollo = &hit
			p.Candidate = p.Candidate || strings.HasSuffix(a.Key, "*") && (!strings.HasSuffix(out.Apollo.Key, "*") || !strings.HasPrefix(a.Key, strings.TrimSuffix(out.Apollo.Key, "*")))
		}
	}
	for _, e := range b.graph.Edges {
		q := b.queries[dbSite{e.From, e.pos}]
		if q == nil || !q.Shard {
			continue
		}
		s := q.shard
		if !out.Apollo.matches(s.namespace, s.prefix+"*") {
			continue
		}
		m := queue[e.From]
		site := m.loc
		site.Line = e.Line
		read := s.configRead
		if s.selector != nil {
			site = s.selector.loc
			read += " → " + site.Name
		}
		tail := []arc{{m, queue[e.To], e}}
		for i := len(q.Evidence) - 1; i >= 0; i-- {
			ev := q.Evidence[i]
			if ev.Name == "执行查询" {
				tail = append(tail, b.executionPath(e.To, ev)...)
				break
			}
		}
		emit(m, tail, &ApolloAccess{Namespace: s.namespace, Key: s.prefix + "*", Source: shardOrigin(cfg.files(m.src), s, out.Apollo.Env), Site: site, Read: read, Query: q})
	}
	out.Apollo.reads(r, queue, cfg, func(m *method, _ []arc, a *ApolloAccess) {
		b.apolloSQL(cfg, ids, incoming[m], m, *a, emit)
		start := len(out.Matches)
		emit(m, nil, a)
		// A getter can be both a direct read and the witness for a database
		// operation. Fold only when the caller and the exact getter agree.
		for i := len(out.Matches) - 1; i >= start; i-- {
			path := out.Matches[i]
			last := len(path.Nodes) - 1
			if last < 1 {
				continue
			}
			for j := 0; j < start; j++ {
				db := out.Matches[j]
				dep := db.Apollo
				if db.apiIndex == path.apiIndex && dep.Query != nil && dep.Namespace == a.Namespace && dep.Key == a.Key && dep.Site.Path == a.Site.Path && dep.Site.Root == a.Site.Root && dep.Site.Name == a.Site.Name && dep.Before == last-1 && slices.Equal(path.Nodes[:last], db.Nodes[:last]) {
					out.Matches = slices.Delete(out.Matches, i, i+1)
					break
				}
			}
		}
	})

	routes := map[[2]string]bool{}
	for _, p := range out.Matches {
		routes[[2]string{p.Method, p.Path}] = true
	}
	out.DistinctRoutes = len(routes)
	slices.SortStableFunc(out.Matches, func(a, b CallerPath) int { return a.apiIndex - b.apiIndex })
}
