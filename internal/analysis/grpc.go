package analysis

import (
	"go/ast"
	"slices"
	"strings"
)

func (r *resolver) discover() {
	// Use the standard grpc.ServiceDesc, including streaming methods. No directory or framework convention.
	for _, f := range r.special {
		r.load(f.unit)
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
					s := service{methods: map[string]bool{}}
					var server string
					ast.Inspect(obj, func(n ast.Node) bool {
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
						case "MethodName", "StreamName":
							s.methods[lit(kv.Value)] = true
						}
						return true
					})
					if s.wire == "" || !strings.HasSuffix(server, "Server") {
						continue
					}
					s.loc = f.loc(obj, s.wire)
					r.services[named{f.unit, strings.TrimSuffix(server, "Server") + "Client"}] = s
				}
			}
		}
	}
	for _, f := range r.special {
		for _, d := range f.tree.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !strings.Contains(f.text(fn.Body), "Register") {
				continue
			}
			r.walk(&method{src: f, decl: fn}, func(n ast.Node, vars env) {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) < 2 {
					return
				}
				name := ident(call.Fun)
				units := []*unit{f.unit}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					name = sel.Sel.Name
					units = r.imports(f, ident(sel.X))
				}
				if !strings.HasPrefix(name, "Register") || !strings.HasSuffix(name, "Server") {
					return
				}
				client := strings.TrimSuffix(strings.TrimPrefix(name, "Register"), "Server") + "Client"
				for _, u := range units {
					s, ok := r.services[named{u, client}]
					if !ok {
						continue
					}
					values := r.infer(f, call.Args[1], vars, 0)
					for _, t := range values {
						for _, v := range r.concrete(t) {
							reg := registration{v, f.loc(call, name)}
							if !slices.Contains(r.bindings[s.wire], reg) {
								r.bindings[s.wire] = append(r.bindings[s.wire], reg)
							}
						}
					}
				}
			})
		}
	}
}
