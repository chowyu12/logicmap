package analysis

import (
	"fmt"
	"slices"
	"strings"
)

type CallerReport struct {
	TableGroups []TableGroup `json:",omitempty"`

	DistinctRoutes                           int             `json:",omitempty"`
	Apollo                                   *ApolloTarget   `json:",omitempty"`
	RedisIssues                              []RedisAccess   `json:",omitempty"`
	Redis                                    *RedisTarget    `json:",omitempty"`
	UnknownKeys                              int             `json:",omitempty"`
	Database                                 *DatabaseTarget `json:",omitempty"`
	MatchedAPIs                              int
	Roots                                    []string
	Repositories                             []Repository
	Warnings                                 []string
	RPC                                      string
	Function                                 *Location
	TotalAPIs, MissingEntries, Visited, Gaps int
	Matches                                  []CallerPath
}
type CallerPath struct {
	Query        *DatabaseQuery `json:",omitempty"`
	Effects      []CallerEffect `json:",omitempty"`
	Apollo       *ApolloAccess  `json:",omitempty"`
	Redis        *RedisAccess   `json:",omitempty"`
	apiIndex     int
	Access       *DatabaseAccess `json:",omitempty"`
	Method, Path string
	Repo         int
	Registration *Location
	Candidate    bool
	Nodes        []Location
	Edges        []CallEdge
}
type arc struct {
	from, to *method
	edge     CallEdge
}

// Callers walks the union of all HTTP-reachable functions once. A service
// method matches the dispatch edge, never a plain Go call to the same server.
func Callers(paths []string, rpc string, o TraceOptions) (CallerReport, error) {
	return callers(paths, rpc, o, nil, nil, nil)
}
func callers(paths []string, rpc string, o TraceOptions, db *DatabaseTarget, redis *RedisTarget, apollo *ApolloTarget) (CallerReport, error) {
	out := CallerReport{Matches: []CallerPath{}, Database: db, Redis: redis, Apollo: apollo}
	if db == nil && redis == nil && apollo == nil {
		if (rpc == "") == (o.Func == "") || o.Line < 0 || o.Root < -1 || rpc != "" && (o.File != "" || o.Line != 0 || o.Root >= 0) {
			return out, fmt.Errorf("请指定 -rpc 服务名.方法名 或 -func 函数名，位置参数仅适用于函数")
		}
	}
	r := newResolver(o)
	ws, err := index(paths, r.collect)
	if err != nil {
		return out, err
	}
	out.Roots, out.Repositories, out.Warnings = ws.Roots, ws.Repositories, ws.Warnings
	out.TotalAPIs = len(ws.APIs)
	var target *method
	if rpc == "" && db == nil && redis == nil && apollo == nil {
		matches := r.matches(o)
		if len(matches) == 0 {
			return out, fmt.Errorf("未找到函数 %s", o.Func)
		}
		if len(matches) > 1 {
			return out, fmt.Errorf("%s 匹配 %d 个函数，请用接收者、-file、-line 或 -root 限定", o.Func, len(matches))
		}
		target = matches[0]
		out.Function = &target.loc
	}
	r.discover()
	if rpc != "" {
		out.RPC, err = r.rpcName(rpc)
		if err != nil {
			return out, err
		}
	}
	entries := r.httpEntries(ws.APIs)
	incoming := map[*method][]arc{}
	var queue []*method
	enqueue := func(m *method) {
		if _, seen := incoming[m]; !seen {
			incoming[m] = nil
			queue = append(queue, m)
		}
	}
	for _, a := range ws.APIs {
		if a.Entry == nil || entries[*a.Entry] == nil {
			out.MissingEntries++
			continue
		}
		enqueue(entries[*a.Entry])
	}
	var seeds []arc
	for i := 0; i < len(queue); i++ {
		from := queue[i]
		r.calls(from, func(to *method, e CallEdge) {
			a := arc{from, to, e}
			if rpc != "" && e.RPC == out.RPC {
				seeds = append(seeds, a)
			}
			if to != nil {
				enqueue(to)
				incoming[to] = append(incoming[to], a)
			}
		}, func(int, string, string) { out.Gaps++ })
	}
	out.Visited = len(queue)
	if apollo != nil {
		roots, err := Roots(paths)
		if err != nil {
			return out, err
		}
		out.apolloPaths(ws, roots, entries, incoming, queue, r)
	} else if redis != nil {
		redis.configs.repos = ws.Repositories
		redis.configs.resolver = r
		out.redisPaths(ws.APIs, entries, incoming, queue, r)
		redis.configs = nil
	} else if db != nil {
		out.databasePaths(ws.APIs, entries, incoming, queue)
	} else if slot := sqlInput(target); slot >= 0 {
		out.sqlPaths(ws.APIs, entries, incoming, queue, r, target, slot)
	} else {
		out.paths(ws.APIs, entries, incoming, target, seeds, nil, nil)
		out.callerEffects(queue, incoming)
	}
	routes := map[[2]string]bool{}
	seen := map[int]bool{}
	for _, p := range out.Matches {
		seen[p.apiIndex] = true
		routes[[2]string{p.Method, p.Path}] = true
	}
	out.MatchedAPIs = len(seen)
	out.DistinctRoutes = len(routes)
	return out, nil
}
func (out *CallerReport) paths(apis []API, entries map[Location]*method, incoming map[*method][]arc, target *method, seeds, tail []arc, access *DatabaseAccess) {
	confirmed := backtrack(incoming, target, seeds, false)
	all := backtrack(incoming, target, seeds, true)
	for index, a := range apis {
		if a.Entry == nil {
			continue
		}
		m := entries[*a.Entry]
		next := confirmed
		if _, ok := next[m]; !ok {
			next = all
		}
		if _, ok := next[m]; !ok {
			continue
		}
		p := CallerPath{apiIndex: index, Repo: a.Repo, Method: a.Method, Path: a.Path, Registration: a.Registration, Nodes: []Location{m.loc}, Edges: []CallEdge{}}
		add := func(step arc) {
			e := step.edge
			e.From = len(p.Nodes) - 1
			e.To = -1
			if step.to != nil {
				e.To = len(p.Nodes)
				p.Nodes = append(p.Nodes, step.to.loc)
			}
			p.Candidate = p.Candidate || e.Candidate
			p.Edges = append(p.Edges, e)
		}
		for m != target {
			step := next[m]
			add(step)
			if step.edge.RPC != "" && step.edge.RPC == out.RPC {
				break
			}
			m = step.to
		}
		for _, step := range tail {
			add(step)
		}
		p.Access = access
		if access != nil {
			p.Candidate = p.Candidate || access.Candidate
		}
		out.Matches = append(out.Matches, p)
	}
}

// The first visit gives a shortest witness, including for cyclic graphs.
func backtrack(incoming map[*method][]arc, target *method, seeds []arc, candidates bool) map[*method]arc {
	next := map[*method]arc{}
	var queue []*method
	visit := func(a arc) {
		if _, seen := next[a.from]; seen || a.edge.Candidate && !candidates {
			return
		}
		next[a.from] = a
		queue = append(queue, a.from)
	}
	if target != nil {
		visit(arc{from: target})
	}
	for _, a := range seeds {
		visit(a)
	}
	for i := 0; i < len(queue); i++ {
		for _, a := range incoming[queue[i]] {
			visit(a)
		}
	}
	return next
}

func (r *resolver) rpcName(rpc string) (string, error) {
	var names []string
	for _, svc := range r.services {
		for _, name := range svc.methods {
			full := svc.wire + "." + name
			if full == rpc {
				return rpc, nil
			}
			if strings.Contains(rpc, ".") && strings.HasSuffix(full, "."+rpc) {
				names = append(names, full)
			}
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 {
		return "", fmt.Errorf("未找到 gRPC 方法 %s，请检查 Service.Method 和生成代码所在目录", rpc)
	}
	if len(names) > 1 {
		return "", fmt.Errorf("请指定完整方法名 %s", strings.Join(names, ", "))
	}
	return names[0], nil
}

func (r *resolver) httpEntries(apis []API) map[Location]*method {
	type fileKey struct {
		root int
		path string
	}
	entryFiles := map[fileKey]bool{}
	entries := map[Location]*method{}
	for _, a := range apis {
		if a.Entry != nil {
			entries[*a.Entry] = nil
			entryFiles[fileKey{a.Entry.Root, a.Entry.Path}] = true
		}
	}
	for _, u := range r.dirs {
		for _, f := range u.files {
			// Only parse packages containing an HTTP entry.
			if !entryFiles[fileKey{u.root, f.path}] {
				continue
			}
			r.load(u)
			for _, ms := range u.funcs {
				for _, m := range ms {
					if _, ok := entries[m.loc]; ok {
						entries[m.loc] = m
					}
				}
			}
			break
		}
	}
	return entries
}
