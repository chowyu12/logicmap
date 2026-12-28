package analysis

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"strings"
)

// Track typed consumer fields, keeping service versions and receiver types
// separate even when they use identical field names.
type apolloField struct {
	owner named
	field string
}
type apolloRead struct{ ns, key, read string }

func apolloLiteral(r *resolver, m *method, e ast.Expr) string {
	if v := lit(e); v != "" {
		return v
	}
	_, v := (redisScope{m: m, r: r}).resolve(e)
	return lit(v)
}
func apolloNamespace(r *resolver, m *method, e ast.Expr) string {
	c, ok := e.(*ast.CallExpr)
	if !ok || len(c.Args) != 1 || shortName(c.Fun) != "GetConfig" {
		return ""
	}
	ns := apolloLiteral(r, m, c.Args[0])
	if !serviceToken.MatchString(ns) {
		return ""
	}
	return ns
}
func apolloPrefix(r *resolver, m *method, loop *ast.RangeStmt) string {
	key := ident(loop.Key)
	if key == "" || key == "_" {
		return ""
	}
	var prefix string
	ast.Inspect(loop.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) != 2 || ident(c.Args[0]) != key {
			return true
		}
		if sel, ok := c.Fun.(*ast.SelectorExpr); ok && m.src.imports[ident(sel.X)] == "strings" && sel.Sel.Name == "HasPrefix" {
			prefix = apolloLiteral(r, m, c.Args[1])
		}
		return true
	})
	return prefix
}

func apolloFields(r *resolver) map[apolloField]apolloRead {
	fields := map[apolloField]apolloRead{}
	add := func(key apolloField, a apolloRead) {
		if prev, ok := fields[key]; ok && (prev.ns != a.ns || prev.key != a.key) {
			fields[key] = apolloRead{}
			return
		}
		fields[key] = a
	}
	var units []*unit
	for _, u := range r.dirs {
		for _, f := range u.files {
			if bytes.Contains(f.data, []byte("GetConfig(")) && !strings.HasSuffix(f.path, ".pb.go") {
				units = append(units, u)
				break
			}
		}
	}
	for _, u := range units {
		r.load(u)
		for _, list := range u.funcs {
			for _, m := range list {
				if m.decl.Body == nil || !bytes.Contains(m.src.data, []byte("GetConfig(")) {
					continue
				}
				bind := func(typ, field string, e ast.Expr) {
					if ns := apolloNamespace(r, m, e); ns != "" && typ != "" && field != "" {
						add(apolloField{named{u, typ}, field}, apolloRead{ns, "", fmt.Sprintf("GetConfig(%q) → %s（%s:%d）", ns, field, m.src.path, m.src.line(e))})
					}
				}
				ast.Inspect(m.decl.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.CompositeLit:
						for _, el := range x.Elts {
							if kv, ok := el.(*ast.KeyValueExpr); ok {
								bind(ident(x.Type), ident(kv.Key), kv.Value)
							}
						}
					case *ast.AssignStmt:
						if m.decl.Recv != nil && len(x.Lhs) == 1 && len(x.Rhs) == 1 {
							recv := m.decl.Recv.List[0]
							if sel, ok := x.Lhs[0].(*ast.SelectorExpr); ok && len(recv.Names) == 1 && ident(sel.X) == recv.Names[0].Name {
								bind(ident(recv.Type), sel.Sel.Name, x.Rhs[0])
							}
						}
					}
					return true
				})
			}
		}
	}
	for _, u := range units {
		for _, list := range u.funcs {
			for _, m := range list {
				if m.decl.Recv == nil || m.decl.Body == nil {
					continue
				}
				recv := m.decl.Recv.List[0]
				if len(recv.Names) != 1 {
					continue
				}
				owner := named{u, ident(recv.Type)}
				for _, stmt := range m.decl.Body.List {
					as, ok := stmt.(*ast.AssignStmt)
					if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
						continue
					}
					dst, ok := as.Lhs[0].(*ast.SelectorExpr)
					if !ok || ident(dst.X) != recv.Names[0].Name {
						continue
					}
					c, ok := as.Rhs[0].(*ast.CallExpr)
					if !ok || len(c.Args) != 1 {
						continue
					}
					src, ok := c.Args[0].(*ast.SelectorExpr)
					if !ok || ident(src.X) != ident(dst.X) {
						continue
					}
					raw := fields[apolloField{owner, src.Sel.Name}]
					if raw.ns == "" || raw.key != "" {
						continue
					}
					pkg := u
					if fn, ok := c.Fun.(*ast.SelectorExpr); ok {
						pkg = r.shardPackage(m.src, ident(fn.X))
					}
					decoder := shardFunction(pkg, shortName(c.Fun))
					if decoder == nil || decoder.decl.Body == nil || decoder.decl.Type.Params.NumFields() != 1 || len(decoder.decl.Type.Params.List[0].Names) != 1 {
						continue
					}
					for _, st := range decoder.decl.Body.List {
						loop, ok := st.(*ast.RangeStmt)
						if !ok || ident(loop.X) != decoder.decl.Type.Params.List[0].Names[0].Name {
							continue
						}
						if prefix := apolloPrefix(r, decoder, loop); baseKeyName.MatchString(prefix) {
							add(apolloField{owner, dst.Sel.Name}, apolloRead{raw.ns, prefix + "*", raw.read + " → " + decoder.decl.Name.Name + " → " + dst.Sel.Name})
						}
					}
				}
			}
		}
	}
	return fields
}

func (t ApolloTarget) reads(r *resolver, queue []*method, cfg *redisConfigs, emit func(*method, []arc, *ApolloAccess)) {
	fields := apolloFields(r)
	names := map[string]bool{}
	for k := range fields {
		names[k.field] = true
	}
	for _, m := range queue {
		if m.decl.Body == nil || strings.HasSuffix(m.src.path, ".pb.go") {
			continue
		}
		seen := map[[2]string]bool{}
		writes := map[token.Pos]bool{}
		r.walk(m, func(n ast.Node, vars env) {
			resolve := func(e ast.Expr) apolloRead {
				if _, ok := e.(*ast.Ident); ok {
					_, e = (redisScope{m: m, r: r}).resolve(e)
				}
				if ns := apolloNamespace(r, m, e); ns != "" {
					return apolloRead{ns, "", fmt.Sprintf("GetConfig(%q)", ns)}
				}
				if sel, ok := e.(*ast.SelectorExpr); ok && names[sel.Sel.Name] {
					owners := r.infer(m.src, sel.X, vars, 0)
					if len(owners) == 1 {
						return fields[apolloField{owners[0], sel.Sel.Name}]
					}
				}
				return apolloRead{}
			}
			var a apolloRead
			var key string
			switch x := n.(type) {
			case *ast.AssignStmt:
				if x.Tok == token.ASSIGN {
					for _, lhs := range x.Lhs {
						writes[lhs.Pos()] = true
					}
				}
				return
			case *ast.RangeStmt:
				a = resolve(x.X)
				if a.ns != "" && a.key == "" {
					if p := apolloPrefix(r, m, x); p != "" {
						key = p + "*"
					}
				}
			case *ast.IndexExpr:
				if writes[x.Pos()] {
					return
				}
				a = resolve(x.X)
				if a.ns != "" && a.key == "" {
					key = apolloLiteral(r, m, x.Index)
				}
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || len(x.Args) == 0 || !(sel.Sel.Name == "Get" || strings.HasPrefix(sel.Sel.Name, "Get") && strings.HasSuffix(sel.Sel.Name, "Value")) {
					return
				}
				a = resolve(sel.X)
				if a.ns != "" {
					key = apolloLiteral(r, m, x.Args[0])
				}
			default:
				return
			}
			if a.key != "" {
				key = a.key
			}
			pair := [2]string{a.ns, key}
			if !t.matches(a.ns, key) || seen[pair] {
				return
			}
			seen[pair] = true
			site := m.loc
			site.Line = m.src.line(n)
			source := shardOrigin(cfg.files(m.src), &shardRule{namespace: a.ns}, t.Env)
			emit(m, nil, &ApolloAccess{Namespace: a.ns, Key: key, Source: source, Read: a.read, Site: site})
		})
	}
}
