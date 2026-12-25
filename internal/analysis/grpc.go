package analysis

import (
	"go/ast"
	"slices"
	"strings"
)

type registrationSite struct {
	method *method
	call   *ast.CallExpr
	name   string
}

func (r *resolver) discover() {
	r.pending = map[Location][]registrationSite{}
	// Use the standard grpc.ServiceDesc, including streaming methods. No directory or framework convention.
	for _, f := range r.special {
		if !r.parseSource(f) {
			continue
		}
		for _, decl := range f.tree.Decls {
			d, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range d.Specs {
				v, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, value := range v.Values {
					obj, ok := bare(value).(*ast.CompositeLit)
					if !ok {
						continue
					}
					typ, ok := obj.Type.(*ast.SelectorExpr)
					if !ok || typ.Sel.Name != "ServiceDesc" || f.imports[ident(typ.X)] != "google.golang.org/grpc" {
						continue
					}
					s := service{methods: map[string]string{}}
					var server string
					var descriptors []*ast.CompositeLit
					ast.Inspect(obj, func(n ast.Node) bool {
						if d, ok := n.(*ast.CompositeLit); ok {
							descriptors = append(descriptors, d)
						}
						kv, ok := n.(*ast.KeyValueExpr)
						if !ok {
							return true
						}
						switch ident(kv.Key) {
						case "ServiceName":
							s.wire = lit(kv.Value)
						case "HandlerType":
							if c, ok := kv.Value.(*ast.CallExpr); ok {
								server = ident(c.Fun)
							}
						}
						return true
					})
					if s.wire == "" || !strings.HasSuffix(server, "Server") {
						continue
					}
					// Generated Go names may capitalize a letter after a digit.
					// Keep the exact wire spelling for reporting and reverse lookup.
					prefix := "_" + strings.TrimSuffix(server, "Server") + "_"
					for _, d := range descriptors {
						var wire, handler string
						for _, elt := range d.Elts {
							kv, ok := elt.(*ast.KeyValueExpr)
							if !ok {
								continue
							}
							switch ident(kv.Key) {
							case "MethodName", "StreamName":
								wire = lit(kv.Value)
							case "Handler":
								handler = ident(kv.Value)
							}
						}
						if wire == "" {
							continue
						}
						method := wire
						if strings.HasPrefix(handler, prefix) && strings.HasSuffix(handler, "_Handler") {
							generated := strings.TrimSuffix(strings.TrimPrefix(handler, prefix), "_Handler")
							if strings.EqualFold(generated, strings.ReplaceAll(wire, "_", "")) {
								method = generated
							}
						}
						s.methods[method] = wire
					}
					s.loc = f.loc(obj, s.wire)
					r.services[named{f.unit, strings.TrimSuffix(server, "Server") + "Client"}] = s
				}
			}
		}
	}
	for _, f := range r.special {
		if f.tree == nil {
			continue
		}
		for _, d := range f.tree.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !strings.Contains(f.text(fn.Body), "Register") {
				continue
			}
			m := &method{src: f, decl: fn}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) < 2 {
					return true
				}
				name := ident(call.Fun)
				units := []*unit{f.unit}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					name = sel.Sel.Name
					units = r.imports(f, ident(sel.X))
				}
				if !strings.HasPrefix(name, "Register") || !strings.HasSuffix(name, "Server") {
					return true
				}
				client := strings.TrimSuffix(strings.TrimPrefix(name, "Register"), "Server") + "Client"
				for _, u := range units {
					s, ok := r.services[named{u, client}]
					if !ok {
						continue
					}
					r.pending[s.loc] = append(r.pending[s.loc], registrationSite{m, call, name})
				}
				return true
			})
		}
	}
}

// Resolving registration arguments loads constructors and their packages.
// Defer that work until the trace actually reaches the corresponding client.
func (r *resolver) registrations(loc Location) []registration {
	for _, site := range r.pending[loc] {
		r.walk(site.method, func(n ast.Node, vars env) {
			if n != site.call {
				return
			}
			f := site.method.src
			for _, t := range r.infer(f, site.call.Args[1], vars, 0) {
				for _, v := range r.concrete(t) {
					reg := registration{v, f.loc(site.call, site.name)}
					if !slices.Contains(r.bindings[loc], reg) {
						r.bindings[loc] = append(r.bindings[loc], reg)
					}
				}
			}
		})
	}
	delete(r.pending, loc)
	return r.bindings[loc]
}
