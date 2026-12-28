package analysis

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

// InfraBinding records a reachable ServiceContext use and its wiring site.
// Registry names are logical identifiers, never network destinations.
type InfraBinding struct {
	pos                                      token.Pos
	Function                                 int
	Module, Kind, Field, Instance, Operation string
	Use, Init                                Location
	Candidate                                bool `json:",omitempty"`
}

type infraValue struct {
	kind, key string
	init      Location
}

type infraContext struct {
	r        *resolver
	contexts map[*ast.SelectorExpr]bool
	fields   map[string][]infraValue
}

var infraImport = regexp.MustCompile(`(?:^|/)infra/utils(?:/v[0-9]+)?/([a-z]+)$`)
var infraKey = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
var registries = map[string]string{
	"grpc.GetGRPCMap":            "gRPC",
	"db.GetDBMap":                "数据库",
	"redis.GetRedisMap":          "Redis",
	"redis.GetTairMap":           "Tair",
	"es.GetESMap":                "Elasticsearch",
	"elastic.GetESMap":           "Elasticsearch",
	"kafka.GetProducerMap":       "Kafka 生产者",
	"kafka.GetReaderMap":         "Kafka 消费者",
	"rmq.GetProducerMap":         "RocketMQ 生产者",
	"rmq.GetSimpleConsumerMap":   "RocketMQ 消费者",
	"rmq.GetLitePushConsumerMap": "RocketMQ 消费者",
}

func infraScope(r *resolver, m *method) redisScope {
	return redisScope{r: r, m: m, state: &keyEval{http: true}}
}

func infraLiteral(scope redisScope, e ast.Expr) string {
	for range 6 {
		if v := lit(e); infraKey.MatchString(v) {
			return v
		}
		if e == nil {
			break
		}
		scope, e = scope.resolve(e)
	}
	return ""
}

// Follow map aliases, comma-ok lookups, checked registry wrappers and
// generated client/model constructors. Avoid ambiguous multi-input factories.
func (c *infraContext) values(scope redisScope, e ast.Expr, depth int) []infraValue {
	if depth > 10 || e == nil {
		return nil
	}
	next := func(x ast.Expr) []infraValue { return c.values(scope, x, depth+1) }
	switch v := ast.Unparen(e).(type) {
	case *ast.Ident:
		at, x := scope.resolve(v)
		if x != nil {
			return c.values(at, x, depth+1)
		}
	case *ast.SelectorExpr:
		if c.contexts[v] {
			return c.fields[v.Sel.Name]
		}
	case *ast.IndexExpr:
		key := infraLiteral(scope, v.Index)
		if key == "" {
			return nil
		}
		var out []infraValue
		for _, base := range next(v.X) {
			if base.key == "" {
				base.key = key
				out = append(out, base)
			}
		}
		return out
	case *ast.CallExpr:
		if sel, ok := v.Fun.(*ast.SelectorExpr); ok {
			pkg := infraImport.FindStringSubmatch(scope.m.src.imports[ident(sel.X)])
			if pkg != nil && len(v.Args) == 0 {
				if kind := registries[pkg[1]+"."+sel.Sel.Name]; kind != "" {
					return []infraValue{{kind: kind}}
				}
			}
		}
		if len(v.Args) == 0 && scope.m.src.unit != nil {
			helpers := scope.m.src.funcs["."+ident(v.Fun)]
			if len(helpers) == 1 {
				fn := helpers[0]
				body := fn.decl.Body.List
				if len(body) > 0 {
					if ret, ok := body[len(body)-1].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
						return c.values(infraScope(c.r, fn), ret.Results[0], depth+1)
					}
				}
			}
		}
		if strings.HasPrefix(shortName(v.Fun), "New") {
			var out []infraValue
			for _, arg := range v.Args {
				out = append(out, next(arg)...)
			}
			if len(v.Args) == 1 || len(out) == 1 {
				return out
			}
		}
	}
	return nil
}

func (r *resolver) infraFields(u *unit) map[string][]infraValue {
	c := infraContext{r: r, contexts: map[*ast.SelectorExpr]bool{}, fields: map[string][]infraValue{}}
	type assignment struct {
		m           *method
		field, expr ast.Expr
	}
	var list []assignment
	for _, file := range u.files {
		if file.tree == nil {
			continue
		}
		for _, decl := range file.tree.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			m := &method{src: file, decl: fn}
			r.walk(m, func(node ast.Node, vars env) {
				switch n := node.(type) {
				case *ast.SelectorExpr:
					if _, ok := u.fields["ServiceContext"][n.Sel.Name]; ok {
						ts := r.infer(file, n.X, vars, 0)
						c.contexts[n] = len(ts) == 1 && ts[0] == (named{u, "ServiceContext"})
					}
				case *ast.CompositeLit:
					if ident(n.Type) != "ServiceContext" {
						return
					}
					for _, item := range n.Elts {
						if kv, ok := item.(*ast.KeyValueExpr); ok {
							list = append(list, assignment{m, kv.Key, kv.Value})
						}
					}
				case *ast.AssignStmt:
					if len(n.Lhs) != 1 || len(n.Rhs) != 1 {
						return
					}
					field, ok := n.Lhs[0].(*ast.SelectorExpr)
					if !ok {
						return
					}
					types := r.infer(file, field.X, vars, 0)
					if len(types) == 1 && types[0] == (named{u, "ServiceContext"}) {
						list = append(list, assignment{m, field.Sel, n.Rhs[0]})
					}
				}
			})
		}
	}
	// Resolve registry fields first so initialization order across files does not matter.
	for pass := 0; pass < 2; pass++ {
		for _, a := range list {
			name := ident(a.field)
			if _, ok := u.fields["ServiceContext"][name]; !ok {
				continue
			}
			for _, v := range c.values(infraScope(r, a.m), a.expr, 0) {
				if (pass == 0) != (v.key == "") {
					continue
				}
				v.init = a.m.src.loc(a.field, a.m.decl.Name.Name)
				if !slices.Contains(c.fields[name], v) {
					c.fields[name] = append(c.fields[name], v)
				}
			}
		}
	}
	return c.fields
}

func (r *resolver) infraBindings(g *CallGraph, methods []*method) {
	byPkg := map[*unit]map[string][]infraValue{}
	cfg := redisConfigs{repos: g.Repositories}
	// Only typed ServiceContext packages loaded by the ordinary call resolver
	// can contribute. Skip the extra traversal for other frameworks.
	enabled := false
	for _, u := range r.dirs {
		if u.fields["ServiceContext"] == nil {
			continue
		}
		for _, file := range u.files {
			for _, path := range file.imports {
				if infraImport.MatchString(path) {
					enabled = true
					break
				}
			}
			if enabled {
				break
			}
		}
		if enabled {
			break
		}
	}
	if !enabled {
		return
	}
	for i, m := range methods {
		if strings.HasSuffix(m.src.path, ".pb.go") {
			continue
		}
		r.walk(m, func(n ast.Node, vars env) {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return
			}
			scope := infraScope(r, m)
			var bind func(ast.Expr, int, string)
			bind = func(e ast.Expr, depth int, index string) {
				if depth > 4 {
					return
				}
				switch v := ast.Unparen(e).(type) {
				case *ast.Ident:
					if _, local := vars[v.Name]; !local {
						return
					}
					if at, x := scope.resolve(v); at.m == m && x != nil && x.Pos() < v.Pos() {
						bind(x, depth+1, index)
					}
				case *ast.CallExpr:
					if strings.HasPrefix(shortName(v.Fun), "New") {
						for _, arg := range v.Args {
							bind(arg, depth+1, index)
						}
					}
				case *ast.IndexExpr:
					if key := infraLiteral(scope, v.Index); key != "" {
						bind(v.X, depth+1, key)
					}
				case *ast.SelectorExpr:
					ts := r.infer(m.src, v.X, vars, 0)
					if len(ts) != 1 || ts[0].name != "ServiceContext" {
						return
					}
					u := ts[0].pkg
					if byPkg[u] == nil {
						byPkg[u] = r.infraFields(u)
					}
					vs := byPkg[u][v.Sel.Name]
					for _, src := range vs {
						if src.key == "" {
							src.key = index
						}
						if src.key == "" {
							continue
						}
						dep := InfraBinding{pos: call.Lparen, Function: i, Module: cfg.scope(m.src).module.Name, Kind: src.kind, Field: v.Sel.Name, Instance: src.key, Operation: sel.Sel.Name, Use: m.src.loc(call, m.loc.Name), Init: src.init, Candidate: len(vs) > 1}
						if !slices.Contains(g.Framework, dep) {
							g.Framework = append(g.Framework, dep)
						}
					}
				}
			}
			bind(sel.X, 0, "")
		})
	}
}

// Match the business call to the generated client on this stack. A shared
// wrapper may be entered from different context fields on separate branches.
func (w *serviceWalk) infraClient(method string) string {
	for i := len(w.stack) - 2; i >= 0; i-- {
		var key string
		for _, d := range w.graph.Framework {
			if d.Function != w.stack[i] || d.Kind != "gRPC" || d.Operation != method || d.Candidate {
				continue
			}
			for _, edge := range w.calls[d.Function][d.pos] {
				if edge.To != w.stack[i+1] {
					continue
				}
				if key != "" && key != d.Instance {
					return ""
				}
				key = d.Instance
			}
		}
		if key != "" {
			return key
		}
	}
	return ""
}

// Infra's task helpers take a tracing label before the callback. Wait is
// associated only with the actual group argument or the same constructed pool.
func infraTask(m *method, c *ast.CallExpr) (*ast.FuncLit, string) {
	isThreading := func(call *ast.CallExpr) bool {
		match := infraImport.FindStringSubmatch(m.src.imports[receiver(call)])
		return match != nil && match[1] == "threading"
	}
	if isThreading(c) {
		switch shortName(c.Fun) {
		case "AsyncRunSafe":
			if len(c.Args) == 3 {
				fn, _ := c.Args[2].(*ast.FuncLit)
				return fn, ""
			}
		case "AsyncRunWithWg",
			"AsyncRunWithEg":
			if len(c.Args) == 4 {
				fn, _ := c.Args[2].(*ast.FuncLit)
				return fn, ident(c.Args[3])
			}
		}
	}
	if shortName(c.Fun) == "Run" && len(c.Args) == 1 && receiver(c) != "" {
		_, origin := (redisScope{m: m}).resolve(c.Fun.(*ast.SelectorExpr).X)
		if ctor, ok := origin.(*ast.CallExpr); ok && isThreading(ctor) && shortName(ctor.Fun) == "NewPool" {
			fn, _ := c.Args[0].(*ast.FuncLit)
			return fn, receiver(c)
		}
	}
	return nil, ""
}
