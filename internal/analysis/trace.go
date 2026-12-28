package analysis

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

type TraceOptions struct {
	HTTPAddressesOnly                      bool
	ShardValues, ShardProfile, ShardConfig string
	shards                                 *shardLookup
	upstream                               bool
	LiveProfile                            string
	live                                   *liveRun
	HTTPConfig                             string
	routes                                 *routeSnapshot
	FetchDeps                              bool
	Logic                                  bool
	CacheSource                            bool
	HTTPMethod, URL                        string
	Repo                                   int
	Func, File                             string
	Root, Line, Depth                      int
}
type Location struct {
	Root, Repo int
	Path, Name string
	Line       int
}
type CallEdge struct {
	Deployment                       string `json:",omitempty"`
	MissingVersion                   string `json:",omitempty"`
	VersionNote                      string `json:",omitempty"`
	pos                              token.Pos
	From, To, Line                   int
	Kind                             string
	Candidate                        bool
	RPC                              string    `json:",omitempty"`
	Client, Descriptor, Registration *Location `json:",omitempty"`
}
type Gap struct {
	From, Line   int
	Name, Reason string
}
type CallGraph struct {
	HTTPAddresses  []HTTPAddress    `json:",omitempty"`
	Framework      []InfraBinding   `json:",omitempty"`
	Live           *LiveSummary     `json:",omitempty"`
	MissingModules []string         `json:",omitempty"`
	Downloads      []Download       `json:",omitempty"`
	ServiceFlow    *BusinessFlow    `json:",omitempty"`
	StageFlow      *BusinessFlow    `json:",omitempty"`
	CoreFlow       *BusinessFlow    `json:",omitempty"`
	Flow           *BusinessFlow    `json:",omitempty"`
	Logic          []Implementation `json:",omitempty"`
	Overview       []int            `json:",omitempty"`
	CacheSource    map[int]string   `json:",omitempty"`
	API            *API             `json:",omitempty"`
	Version        int
	Roots          []string
	Repositories   []Repository
	Nodes          []Location
	Edges          []CallEdge
	Gaps           []Gap
	Warnings       []string
	Truncated      bool
}
type unit struct {
	importPath      string
	moduleRoot      string
	cacheDir        string
	cacheKey        string
	requires        map[string]string
	root, repo      int
	name            string
	files           []*source
	funcs           map[string][]*method
	fields          map[string]map[string]typeExpr
	aliases         map[string]typeExpr
	interfaces      map[string]bool
	factories       map[string][]*method
	globals         map[string]typeExpr
	implementations map[string][]typeExpr
}
type source struct {
	*unit
	path    string
	data    []byte
	imports map[string]string
	set     *token.FileSet
	tree    *ast.File
}
type typeExpr struct {
	file *source
	expr ast.Expr
}
type named struct {
	pkg  *unit
	name string
}
type method struct {
	src  *source
	decl *ast.FuncDecl
	loc  Location
}
type service struct {
	wire    string
	methods map[string]string
	loc     Location
}
type registration struct {
	impl named
	loc  Location
}
type resolver struct {
	http          *httpIndex
	boundaries    map[*ast.CallExpr]*ClientBoundary
	unresolved    map[*method]bool
	entryVersions map[string]string
	alternatives  map[[2]string]string
	dirs          map[string]*unit
	packages      map[string][]*unit
	special       []*source
	entries       []*source
	services      map[named]service
	bindings      map[Location][]registration
	pending       map[Location][]registrationSite
	config        TraceOptions
}

func (f *source) line(n ast.Node) int { return f.set.PositionFor(n.Pos(), false).Line }
func (f *source) loc(n ast.Node, name string) Location {
	return Location{f.root, f.repo, f.path, name, f.line(n)}
}
func (f *source) text(n ast.Node) string {
	return string(f.data[f.set.PositionFor(n.Pos(), false).Offset:f.set.PositionFor(n.End(), false).Offset])
}
func (r *resolver) collect(root, repo int, rel, pkg string, data []byte, file *ast.File) *unit {
	key := fmt.Sprintf("%d/%s:%s", root, path.Dir(rel), file.Name.Name)
	u := r.dirs[key]
	if u == nil {
		u = &unit{root: root, repo: repo, name: file.Name.Name, importPath: pkg}
		r.dirs[key] = u
		if pkg != "" {
			r.packages[pkg] = append(r.packages[pkg], u)
		}
	}
	f := &source{unit: u, path: rel, data: data}
	u.files = append(u.files, f)
	if bytes.Contains(data, []byte("ServiceDesc")) || bytes.Contains(data, []byte("Register")) && bytes.Contains(data, []byte("Server")) {
		r.special = append(r.special, f)
	}
	o := r.config
	if o.Func != "" && (o.Root < 0 || root == o.Root) && (o.File == "" || rel == o.File) {
		// A name match only schedules a candidate. matches verifies its AST.
		if bytes.Contains(data, []byte(o.Func[strings.LastIndex(o.Func, ".")+1:])) {
			r.entries = append(r.entries, f)
		}
	}
	return u
}
func bare(e ast.Expr) ast.Expr {
	for {
		switch v := e.(type) {
		case *ast.StarExpr:
			e = v.X
		case *ast.ParenExpr:
			e = v.X
		case *ast.UnaryExpr:
			e = v.X
		case *ast.IndexExpr:
			e = v.X
		case *ast.IndexListExpr:
			e = v.X
		default:
			return e
		}
	}
}
func ident(e ast.Expr) string {
	if id, ok := bare(e).(*ast.Ident); ok {
		return id.Name
	}
	return ""
}
func lit(e ast.Expr) string {
	if v, ok := e.(*ast.BasicLit); ok {
		s, _ := strconv.Unquote(v.Value)
		return s
	}
	return ""
}
func (r *resolver) load(u *unit) {
	if u.funcs != nil {
		return
	}
	u.funcs = map[string][]*method{}
	u.globals = map[string]typeExpr{}
	u.implementations = map[string][]typeExpr{}
	u.fields = map[string]map[string]typeExpr{}
	u.aliases = map[string]typeExpr{}
	u.interfaces = map[string]bool{}
	u.factories = map[string][]*method{}
	for _, f := range u.files {
		if !r.parseSource(f) {
			continue
		}
		for _, decl := range f.tree.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body == nil {
					continue
				}
				m := &method{f, d, f.loc(d, functionName(d, f.text))}
				recv := ""
				if d.Recv != nil && len(d.Recv.List) > 0 {
					recv = ident(d.Recv.List[0].Type)
				}
				key := recv + "." + d.Name.Name
				u.funcs[key] = append(u.funcs[key], m)
				if recv == "" && d.Type.Results != nil && len(d.Type.Results.List) > 0 {
					typ := ident(d.Type.Results.List[0].Type)
					if typ != "" {
						u.factories[typ] = append(u.factories[typ], m)
					}
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if v, ok := spec.(*ast.ValueSpec); ok {
						for i, id := range v.Names {
							// Explicit interface checks and typed package initializers
							// provide evidence even when no constructor returns the interface.
							if key := ident(v.Type); key != "" && i < len(v.Values) {
								if impl := implementationType(v.Values[i]); impl != nil {
									u.implementations[key] = append(u.implementations[key], typeExpr{f, impl})
								}
							}
							if id.Name == "_" {
								continue
							}
							if v.Type != nil && d.Tok != token.CONST {
								u.globals[id.Name] = typeExpr{f, v.Type}
							} else if i < len(v.Values) {
								u.globals[id.Name] = typeExpr{f, v.Values[i]}
							}
						}
					}
					t, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					name := t.Name.Name
					if t.Assign.IsValid() {
						u.aliases[name] = typeExpr{f, t.Type}
					}
					switch typ := t.Type.(type) {
					case *ast.StructType:
						fields := map[string]typeExpr{}
						for _, v := range typ.Fields.List {
							if len(v.Names) == 0 && shortName(v.Type) != "" {
								fields[shortName(v.Type)] = typeExpr{f, v.Type}
							}
							for _, field := range v.Names {
								fields[field.Name] = typeExpr{f, v.Type}
							}
						}
						u.fields[name] = fields
					case *ast.InterfaceType:
						u.interfaces[name] = true
					}
				}
			}
		}
	}
}
func implementationType(expr ast.Expr) ast.Expr {
	switch v := bare(expr).(type) {
	case *ast.CompositeLit:
		return v.Type
	case *ast.CallExpr:
		if len(v.Args) == 1 {
			if ident(v.Fun) == "new" {
				return v.Args[0]
			}
			if ident(v.Args[0]) == "nil" {
				if paren, ok := v.Fun.(*ast.ParenExpr); ok {
					if ptr, ok := paren.X.(*ast.StarExpr); ok {
						return ptr.X
					}
				}
			}
		}
	}
	return nil
}

func (r *resolver) imports(f *source, id string) []*unit {
	targets := r.packages[f.imports[id]]
	want, declared := f.requires[f.imports[id]]
	if !declared && len(targets) == 1 {
		return targets
	}
	var matched []*unit
	for _, p := range targets {
		if p.repo == f.repo {
			return []*unit{p}
		}
		if p.cacheKey == "" || p.cacheKey == want {
			matched = append(matched, p)
		}
	}
	// For a missing transitive version only, retain the entry module's
	// explicitly imported version as a labelled candidate. Never pick an
	// arbitrary package from another checkout or bypass a replace directive.
	if len(matched) == 0 && want != "" && f.cacheKey != "" {
		alt := r.entryVersions[f.imports[id]]
		name, version, _ := strings.Cut(want, "@")
		other, selected, _ := strings.Cut(alt, "@")
		if name != other || semver.Compare(selected, version) <= 0 {
			return nil
		}
		for _, u := range targets {
			if alt != "" && u.cacheKey == alt {
				matched = append(matched, u)
				r.alternatives[[2]string{f.cacheKey, alt}] = want
			}
		}
	}
	return matched
}
func (r *resolver) types(f *source, e ast.Expr, depth int) []named {
	if depth > 16 {
		return nil
	}
	var out []named
	switch v := bare(e).(type) {
	case *ast.Ident:
		out = []named{{f.unit, v.Name}}
	case *ast.SelectorExpr:
		for _, p := range r.imports(f, ident(v.X)) {
			out = append(out, named{p, v.Sel.Name})
		}
	}
	var result []named
	for _, t := range out {
		r.load(t.pkg)
		if alias, ok := t.pkg.aliases[t.name]; ok {
			result = append(result, r.types(alias.file, alias.expr, depth+1)...)
		} else {
			result = append(result, t)
		}
	}
	return result
}

type env map[string][]named

func (r *resolver) global(u *unit, name string, depth int) []named {
	r.load(u)
	global, ok := u.globals[name]
	if !ok {
		return nil
	}
	switch bare(global.expr).(type) {
	case *ast.CallExpr, *ast.CompositeLit:
		// Initializers run in the declaring package, outside caller scope.
		return r.infer(global.file, global.expr, nil, depth+1)
	default:
		return r.types(global.file, global.expr, 0)
	}
}

func (r *resolver) infer(f *source, e ast.Expr, vars env, depth int) []named {
	if depth > 16 {
		return nil
	}
	if index, ok := e.(*ast.IndexExpr); ok {
		if field, ok := index.X.(*ast.SelectorExpr); ok {
			var elems []named
			for _, base := range r.infer(f, field.X, vars, depth+1) {
				t := base.pkg.fields[base.name][field.Sel.Name]
				if mt, ok := t.expr.(*ast.MapType); ok {
					elems = append(elems, r.types(t.file, mt.Value, 0)...)
				}
			}
			if len(elems) > 0 {
				return elems
			}
		}
	}
	switch v := bare(e).(type) {
	case *ast.Ident:
		if values, ok := vars[v.Name]; ok {
			return values
		}
		return r.global(f.unit, v.Name, depth)
	case *ast.CompositeLit:
		return r.types(f, v.Type, 0)
	case *ast.SelectorExpr:
		var out []named
		if id, ok := v.X.(*ast.Ident); ok && f.imports[id.Name] != "" {
			if _, local := vars[id.Name]; !local {
				for _, pkg := range r.imports(f, id.Name) {
					out = append(out, r.global(pkg, v.Sel.Name, depth)...)
				}
				return out
			}
		}
		for _, base := range r.infer(f, v.X, vars, depth+1) {
			if field, ok := base.pkg.fields[base.name][v.Sel.Name]; ok {
				out = append(out, r.types(field.file, field.expr, 0)...)
			}
		}
		return out
	case *ast.CallExpr:
		if ident(v.Fun) == "new" && len(v.Args) == 1 {
			return r.types(f, v.Args[0], 0)
		}
		var out []named
		for _, fn := range r.direct(f, v.Fun, vars, depth+1) {
			if results := fn.decl.Type.Results; results != nil && len(results.List) > 0 {
				out = append(out, r.types(fn.src, results.List[0].Type, 0)...)
			}
		}
		return out
	}
	return nil
}
func (r *resolver) direct(f *source, e ast.Expr, vars env, depth int) []*method {
	switch v := bare(e).(type) {
	case *ast.Ident:
		return f.funcs["."+v.Name]
	case *ast.SelectorExpr:
		var out []*method
		if id := ident(v.X); id != "" && f.imports[id] != "" && vars[id] == nil {
			for _, u := range r.imports(f, id) {
				r.load(u)
				out = append(out, u.funcs["."+v.Sel.Name]...)
			}
		} else {
			for _, t := range r.infer(f, v.X, vars, depth+1) {
				out = append(out, t.pkg.funcs[t.name+"."+v.Sel.Name]...)
			}
		}
		return out
	}
	return nil
}

// Walk lexical blocks with independent bindings, including returned handler closures.
func (r *resolver) walk(m *method, visit func(ast.Node, env)) {
	f := m.src
	vars := env{}
	params := func(list *ast.FieldList) {
		if list != nil {
			for _, p := range list.List {
				for _, n := range p.Names {
					vars[n.Name] = r.types(f, p.Type, 0)
				}
			}
		}
	}
	params(m.decl.Recv)
	params(m.decl.Type.Params)
	var stack []env
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil {
			vars = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, vars)
		switch s := n.(type) {
		case *ast.BlockStmt, *ast.IfStmt, *ast.FuncLit, *ast.ForStmt, *ast.RangeStmt:
			cp := env{}
			for k, v := range vars {
				cp[k] = v
			}
			vars = cp
			if closure, ok := s.(*ast.FuncLit); ok {
				params(closure.Type.Params)
			}
		case *ast.AssignStmt:
			for i, l := range s.Lhs {
				id, ok := l.(*ast.Ident)
				if !ok || id.Name == "_" || i >= len(s.Rhs) {
					continue
				}
				vars[id.Name] = r.infer(f, s.Rhs[i], vars, 0)
			}
		case *ast.ValueSpec:
			for i, id := range s.Names {
				if s.Type != nil {
					vars[id.Name] = r.types(f, s.Type, 0)
				} else if i < len(s.Values) {
					vars[id.Name] = r.infer(f, s.Values[i], vars, 0)
				}
			}
		}
		visit(n, vars)
		return true
	})
}
func (r *resolver) concrete(t named) []named {
	if !t.pkg.interfaces[t.name] {
		return []named{t}
	}
	var out []named
	for _, binding := range t.pkg.implementations[t.name] {
		for _, impl := range r.types(binding.file, binding.expr, 0) {
			if !impl.pkg.interfaces[impl.name] && !slices.Contains(out, impl) {
				out = append(out, impl)
			}
		}
	}
	for _, factory := range t.pkg.factories[t.name] {
		r.walk(factory, func(n ast.Node, vars env) {
			ret, ok := n.(*ast.ReturnStmt)
			if !ok || len(ret.Results) == 0 {
				return
			}
			for _, v := range r.infer(factory.src, ret.Results[0], vars, 0) {
				if !v.pkg.interfaces[v.name] && !slices.Contains(out, v) {
					out = append(out, v)
				}
			}
		})
	}
	return out
}

func newResolver(o TraceOptions) *resolver {
	return &resolver{dirs: map[string]*unit{}, packages: map[string][]*unit{}, services: map[named]service{}, bindings: map[Location][]registration{}, config: o}
}
func (r *resolver) matches(o TraceOptions) []*method {
	var entries []*method
	for _, f := range r.entries {
		r.load(f.unit)
		for _, methods := range f.funcs {
			for _, m := range methods {
				if m.src == f && (o.Line == 0 || o.Line == m.loc.Line) && (m.loc.Name == o.Func || m.decl.Name.Name == o.Func) {
					entries = append(entries, m)
				}
			}
		}
	}
	return entries
}
func traceLocal(paths []string, o TraceOptions) (CallGraph, error) {
	var graph CallGraph
	if (o.Func == "" && o.HTTPMethod == "") || o.Depth < 1 || o.Depth > 64 {
		return graph, fmt.Errorf("需要 -func 入口名和 1 到 64 的追踪深度")
	}
	routes, err := readRoutes(o.HTTPConfig)
	if err != nil {
		return graph, err
	}
	if o.live != nil {
		routes = o.live.snapshot
	}
	o.routes = routes
	if o.HTTPConfig != "" {
		o.Logic = true
	}
	r := newResolver(o)
	ws, err := indexScope(paths, r.collect, &o)
	if err != nil {
		return graph, err
	}
	if o.Logic {
		roots, err := Roots(paths)
		if err != nil {
			return graph, err
		}
		cfg := &redisConfigs{roots: roots, repos: ws.Repositories, env: routes.Environment, local: map[configScope][]configDoc{}}
		r.http = &httpIndex{config: cfg, paths: roots, r: r, ws: ws, resolved: map[string]*HTTPResolution{}}
	}
	graph, err = traceIndexed(ws, r, o, false)
	if o.live != nil {
		if o.live.err != nil {
			return CallGraph{}, o.live.err
		}
		if o.live.retry && err == nil {
			o.live.retry = false
			return traceLocal(paths, o)
		}
		graph.Live = o.live.finalSummary()
		graph.Downloads = o.live.downloads
	}
	return graph, err
}
func traceIndexed(ws Workspace, r *resolver, o TraceOptions, nested bool) (CallGraph, error) {
	graph := CallGraph{Version: 1, Roots: ws.Roots, Repositories: ws.Repositories, Warnings: ws.Warnings}
	if o.HTTPMethod != "" {
		api, err := ws.FindAPI(o.HTTPMethod, o.URL, o.Repo)
		if err != nil {
			return graph, err
		}
		if api.Entry == nil {
			return graph, fmt.Errorf("%s %s: %s", api.Method, api.Path, api.Issue)
		}
		graph.API = &api
		o.Func = api.Entry.Name
		o.Line = api.Entry.Line
		for _, u := range r.dirs {
			if u.root == api.Entry.Root {
				for _, f := range u.files {
					if f.path == api.Entry.Path {
						r.entries = append(r.entries, f)
					}
				}
			}
		}
	}
	entries := r.matches(o)
	if len(entries) == 0 {
		return graph, fmt.Errorf("未找到入口 %s，请检查路径或刷新索引", o.Func)
	}
	if len(entries) > 1 {
		return graph, fmt.Errorf("入口 %s 匹配 %d 个函数，请用 -root、-file 和 -line 限定入口", o.Func, len(entries))
	}
	r.boundaries = map[*ast.CallExpr]*ClientBoundary{}
	r.unresolved = map[*method]bool{}
	r.entryVersions = map[string]string{}
	r.alternatives = map[[2]string]string{}
	for _, u := range r.dirs {
		if u.repo == entries[0].src.repo && u.moduleRoot == entries[0].src.moduleRoot {
			for imp, key := range u.requires {
				if old, ok := r.entryVersions[imp]; ok && old != key {
					key = ""
				}
				r.entryVersions[imp] = key
			}
		}
	}
	if !nested {
		r.discover()
	}
	queue := []*method{entries[0]}
	ids := map[*method]int{entries[0]: 0}
	depths := []int{0}
	graph.Nodes = append(graph.Nodes, entries[0].loc)
	for i := 0; i < len(queue); i++ {
		m := queue[i]
		if o.Logic {
			graph.Logic = append(graph.Logic, readLogic(m))
		}
		if o.CacheSource && ws.Repositories[m.loc.Repo].Cached {
			if graph.CacheSource == nil {
				graph.CacheSource = map[int]string{}
			}
			graph.CacheSource[i] = m.src.text(m.decl)
		}
		if depths[i] >= o.Depth {
			graph.Truncated = true
			continue
		}
		r.calls(m, func(dst *method, e CallEdge) {
			if dst == nil {
				return
			}
			id, ok := ids[dst]
			if !ok {
				if len(queue) >= 500 {
					graph.Truncated = true
					return
				}
				id = len(queue)
				ids[dst] = id
				queue = append(queue, dst)
				depths = append(depths, depths[i]+1)
				graph.Nodes = append(graph.Nodes, dst.loc)
			}
			e.From = i
			e.To = id
			if want := r.alternatives[[2]string{m.src.cacheKey, dst.src.cacheKey}]; want != "" {
				e.MissingVersion = want
				note := "缺少 " + want + "，入口依赖候选 " + dst.src.cacheKey
				e.VersionNote = note
				e.Candidate = true
				if !slices.Contains(graph.Warnings, note) {
					graph.Warnings = append(graph.Warnings, note)
				}
			}

			graph.Edges = append(graph.Edges, e)
		}, func(line int, name, reason string) { graph.Gaps = append(graph.Gaps, Gap{i, line, name, reason}) })
	}
	r.infraBindings(&graph, queue)
	graph.missing(r)
	if o.live != nil && o.live.profile.Discovery != nil && !nested {
		if err := o.live.discover(&graph, queue, r.http.config); err != nil {
			return graph, err
		}
		if !o.live.retry && !o.FetchDeps {
			o.live.fillClients(graph.MissingModules)
		}
		if o.live.retry {
			return graph, nil
		}
	}
	if o.Logic {
		graph.overview()
		graph.Flow = buildFlow(&graph, queue, r)
		if o.HTTPAddressesOnly && graph.Flow != nil {
			graph.collectAddresses()
		}
	}
	return graph, nil
}

// calls reports a nil destination for a known RPC without a resolved server.
func (r *resolver) calls(m *method, add func(*method, CallEdge), miss func(int, string, string)) {
	f := m.src
	r.walk(m, func(n ast.Node, vars env) {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return
		}
		line := f.line(call)
		gap := func(name, reason string) { miss(line, name, reason) }
		connect := func(dst *method, e CallEdge) { e.Line = line; e.pos = call.Lparen; add(dst, e) }
		sel, isSel := bare(call.Fun).(*ast.SelectorExpr)
		if isSel {
			receivers := r.infer(f, sel.X, vars, 0)
			handled := false
			for _, t := range receivers {
				if svc, ok := r.services[t]; ok && svc.methods[sel.Sel.Name] != "" {
					handled = true
					rpc := svc.wire + "." + svc.methods[sel.Sel.Name]
					var client *Location
					for _, impl := range r.concrete(t) {
						if decls := impl.pkg.funcs[impl.name+"."+sel.Sel.Name]; len(decls) == 1 {
							client = &decls[0].loc
							break
						}
					}
					server, note, ok := r.deployedServer(t, svc, sel.Sel.Name)
					if !ok {
						gap(rpc, note)
						connect(nil, CallEdge{Kind: "grpc", RPC: rpc, Client: client, Descriptor: &svc.loc, Candidate: true})
						continue
					}
					regs := r.registrations(server.loc)
					if len(regs) == 0 {
						connect(nil, CallEdge{Kind: "grpc", RPC: rpc, Client: client, Descriptor: &svc.loc, Candidate: len(receivers) > 1})
						gap(rpc, "未找到可解析的服务注册")
						continue
					}
					for _, reg := range regs {
						targets := reg.impl.pkg.funcs[reg.impl.name+"."+sel.Sel.Name]
						if len(targets) == 0 {
							connect(nil, CallEdge{Kind: "grpc", RPC: rpc, Client: client, Descriptor: &svc.loc, Candidate: len(receivers) > 1})
							gap(rpc, "注册类型未找到具体方法")
							continue
						}
						for _, dst := range targets {
							connect(dst, CallEdge{Kind: "grpc", RPC: rpc, Client: client, Descriptor: &svc.loc, Registration: &reg.loc, Deployment: note, Candidate: len(regs) > 1 || len(targets) > 1 || len(receivers) > 1})
						}
					}
				} else if t.pkg.interfaces[t.name] {
					handled = true
					found := false
					for _, impl := range r.concrete(t) {
						for _, dst := range impl.pkg.funcs[impl.name+"."+sel.Sel.Name] {
							connect(dst, CallEdge{Kind: "interface", Candidate: true})
							found = true
						}
					}
					if !found {
						gap(t.name+"."+sel.Sel.Name, "接口绑定未知")
					}
				}
			}
			if handled {
				return
			}
		}
		targets := r.direct(f, call.Fun, vars, 0)
		for _, dst := range targets {
			// Constructor result types are used even when generated transport internals are skipped.
			if results := dst.decl.Type.Results; results != nil && len(results.List) > 0 {
				if _, ok := r.services[named{dst.src.unit, ident(results.List[0].Type)}]; ok {
					continue
				}
			}
			connect(dst, CallEdge{Kind: "go", Candidate: len(targets) > 1})
		}
		if len(targets) == 0 && isSel && f.imports[ident(sel.X)] != "" && strings.HasSuffix(sel.Sel.Name, "Client") && strings.HasPrefix(sel.Sel.Name, "New") {
			gap(sel.Sel.Name, "客户端构造函数不在工作区")
		}
		if len(targets) == 0 && isSel && f.imports[ident(sel.X)] == "" {
			if typ, key := r.externalField(f, sel.X, vars); typ != "" {
				if r.boundaries != nil && key != "" && matchesRequest(f, call, typ, sel.Sel.Name, key) {
					r.boundaries[call] = &ClientBoundary{Module: key, Receiver: typ, Method: sel.Sel.Name}
					r.unresolved[m] = true
				}
				gap(sel.Sel.Name, "工作区外 · "+typ)
				return
			}
			gap(sel.Sel.Name, "接收者或方法未解析")
		}
	})
}

// externalField identifies the boundary of a typed dependency without
// inventing an implementation for a package missing from the workspace.
func (r *resolver) externalField(f *source, recv ast.Expr, vars env) (string, string) {
	field, ok := recv.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	owners := r.infer(f, field.X, vars, 0)
	if len(owners) != 1 {
		return "", ""
	}
	owner := owners[0]
	info, ok := owner.pkg.fields[owner.name][field.Sel.Name]
	if !ok {
		return "", ""
	}
	typ, ok := bare(info.expr).(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	pkg := info.file.imports[ident(typ.X)]
	if pkg == "" || len(r.imports(info.file, ident(typ.X))) != 0 {
		return "", ""
	}
	return pkg + "." + typ.Sel.Name, info.file.requires[pkg]
}

func (r *resolver) parseSource(f *source) bool {
	if f.set != nil {
		return f.tree != nil
	}
	f.set = token.NewFileSet()
	mode := parser.SkipObjectResolution
	if r.config.Logic {
		mode |= parser.ParseComments
	}
	tree, err := parser.ParseFile(f.set, f.path, f.data, mode)
	if err != nil {
		return false
	}
	f.tree = tree
	f.imports = map[string]string{}
	for _, im := range f.tree.Imports {
		p := lit(im.Path)
		name := path.Base(p)
		if targets := r.packages[p]; len(targets) > 0 {
			name = targets[0].name
		}
		if im.Name != nil {
			name = im.Name.Name
		}
		f.imports[name] = p
	}
	return true
}

// A typed receiver and a matching request literal are evidence of a
// client boundary, not proof of gRPC, a registration or a service name.
func matchesRequest(f *source, call *ast.CallExpr, receiver, method, key string) bool {
	if len(call.Args) < 2 {
		return false
	}
	req, ok := bare(call.Args[1]).(*ast.CompositeLit)
	if !ok {
		return false
	}
	t, ok := req.Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg := f.imports[ident(t.X)]
	return pkg != "" && (f.requires[pkg] == key || strings.HasPrefix(receiver, pkg+".") && strings.LastIndex(receiver, ".") == len(pkg)) && (t.Sel.Name == method+"Req" || t.Sel.Name == method+"Request")
}
