package analysis

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
)

// Match the actual namespace read that populates the field consumed by a
// table decoder. A change notification alone doesn't refresh a copied map.
func infraConfigCall(f *source, e ast.Expr, name string) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok || shortName(c.Fun) != name {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	client, ok := sel.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg := infraImport.FindStringSubmatch(f.imports[ident(client.X)])
	return len(pkg) == 2 && pkg[1] == "config"
}

func (s *shardRule) bindConfig(cfg *redisConfigs, src *source, fn *ast.FuncDecl, decode *ast.CallExpr, group string) {
	field := shortName(decode.Args[0])
	s.namespace = cfg.namespace(src, field)
	if field == "" || s.namespace == "" || fn.Recv == nil {
		return
	}
	typ := ident(fn.Recv.List[0].Type)
	for _, f := range src.files {
		if !bytes.Contains(f.data, []byte("GetConfig")) || !cfg.resolver.parseSource(f) {
			continue
		}
		for _, d := range f.tree.Decls {
			init, ok := d.(*ast.FuncDecl)
			if !ok || init.Body == nil || init.Recv != nil {
				continue
			}
			var load *ast.CallExpr
			var receiver string
			listeners := map[string]bool{}
			ast.Inspect(init.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.FuncLit:
					return false
				case *ast.AssignStmt:
					if len(x.Lhs) != 1 || len(x.Rhs) != 1 {
						return true
					}
					obj, ok := bare(x.Rhs[0]).(*ast.CompositeLit)
					if !ok || ident(obj.Type) != typ {
						return true
					}
					for _, elt := range obj.Elts {
						kv, ok := elt.(*ast.KeyValueExpr)
						if !ok || ident(kv.Key) != field || !infraConfigCall(f, kv.Value, "GetConfig") {
							continue
						}
						call := kv.Value.(*ast.CallExpr)
						if len(call.Args) == 1 && lit(call.Args[0]) == s.namespace {
							load = call
							receiver = ident(x.Lhs[0])
						}
					}
				case *ast.GoStmt:
					if sel, ok := x.Call.Fun.(*ast.SelectorExpr); ok && receiver != "" && ident(sel.X) == receiver {
						listeners[sel.Sel.Name] = true
					}
				}
				return true
			})
			if load == nil {
				continue
			}
			if start, file := cfg.resolver.infraStartup(f, init.Name.Name); start != "" {
				s.startupFile = file
				s.loading = append(s.loading, start)
			}
			s.readSite = fmt.Sprintf("%s · L%d", field, f.line(load))
			s.configRead = fmt.Sprintf("GetConfig(%q) → %s → %s → %s（%s:%d）", s.namespace, field, shortName(decode.Fun), group, f.path, f.line(load))
			s.loading = append(s.loading, "启动加载 · "+init.Name.Name+" → "+s.configRead)
			s.loading = append(s.loading, "Infra Utils 从 agollo 的命名空间缓存复制配置；配置变更通知本身不会改写已复制的字段")
			for _, file := range src.files {
				if !bytes.Contains(file.data, []byte("OnChange")) || !cfg.resolver.parseSource(file) {
					continue
				}
				for _, decl := range file.tree.Decls {
					handler, ok := decl.(*ast.FuncDecl)
					if !ok || !listeners[handler.Name.Name] || handler.Body == nil || handler.Recv == nil || ident(handler.Recv.List[0].Type) != typ {
						continue
					}
					if note := s.refresh(file, handler, field, fn.Name.Name); note != "" {
						s.loading = append(s.loading, note)
					}
				}
			}
			return
		}
	}
}

func (s *shardRule) refresh(f *source, handler *ast.FuncDecl, field, rebuild string) string {
	recv := handler.Recv.List[0]
	if len(recv.Names) != 1 {
		return ""
	}
	owner := recv.Names[0].Name
	var channel string
	for _, stmt := range handler.Body.List {
		if a, ok := stmt.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 && infraConfigCall(f, a.Rhs[0], "OnChange") {
			channel = ident(a.Lhs[0])
		}
		loop, ok := stmt.(*ast.ForStmt)
		if !ok || channel == "" {
			continue
		}
		read, ok := loop.Cond.(*ast.UnaryExpr)
		if !ok || read.Op != token.ARROW || ident(read.X) != channel {
			continue
		}
		var loaded int
		for _, st := range loop.Body.List {
			if a, ok := st.(*ast.AssignStmt); ok && len(a.Lhs) == 1 && len(a.Rhs) == 1 {
				sel, ok := a.Lhs[0].(*ast.SelectorExpr)
				if ok && ident(sel.X) == owner && sel.Sel.Name == field {
					if !infraConfigCall(f, a.Rhs[0], "GetConfig") {
						return ""
					}
					c := a.Rhs[0].(*ast.CallExpr)
					if len(c.Args) != 1 || lit(c.Args[0]) != s.namespace {
						return ""
					}
					loaded = f.line(c)
				}
			}
			e, ok := st.(*ast.ExprStmt)
			if !ok {
				continue
			}
			c, ok := e.X.(*ast.CallExpr)
			if !ok {
				continue
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || ident(sel.X) != owner || sel.Sel.Name != rebuild {
				continue
			}
			if loaded != 0 {
				return fmt.Sprintf("变更刷新 · %s 在 L%d 重新读取 %s，随后调用 %s（%s:%d）", handler.Name.Name, loaded, s.namespace, rebuild, f.path, f.line(c))
			}
			return fmt.Sprintf("刷新风险 · %s 调用 %s 前，未见直接重新读取 %s；可能沿用启动时的 %s（%s:%d）", handler.Name.Name, rebuild, s.namespace, field, f.path, f.line(c))
		}
	}
	return ""
}

// Pin the startup evidence to the same module and constructor as this model.
func (r *resolver) infraStartup(f *source, constructor string) (string, string) {
	for _, u := range r.dirs {
		if u.repo != f.repo || u.moduleRoot != f.moduleRoot {
			continue
		}
		for _, src := range u.files {
			if !bytes.Contains(src.data, []byte("func main(")) || !r.parseSource(src) {
				continue
			}
			for _, d := range src.tree.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Name.Name != "main" || fn.Body == nil {
					continue
				}
				var startup, file string
				for _, stmt := range fn.Body.List {
					switch st := stmt.(type) {
					case *ast.ExprStmt:
						c, ok := st.X.(*ast.CallExpr)
						if !ok || shortName(c.Fun) != "MustLoad" {
							continue
						}
						sel, ok := c.Fun.(*ast.SelectorExpr)
						if !ok {
							continue
						}
						pkg := src.imports[ident(sel.X)]
						m := infraImport.FindStringSubmatch(pkg)
						if len(m) != 2 || m[1] != "conf" {
							continue
						}
						_, version, _ := strings.Cut(src.requires[pkg], "@")
						if len(c.Args) > 0 {
							file = apolloStartupFile(src, c.Args[0])
						}
						startup = fmt.Sprintf("启动入口 · %s:%d → Infra Utils %s conf.MustLoad → 初始化 Apollo", src.path, src.line(c), version) + r.infraApolloSettings(src, ident(sel.X))
					case *ast.AssignStmt:
						if startup == "" || len(st.Rhs) != 1 {
							continue
						}
						c, ok := st.Rhs[0].(*ast.CallExpr)
						if !ok || shortName(c.Fun) != constructor {
							continue
						}
						if sel, ok := c.Fun.(*ast.SelectorExpr); ok && slices.Contains(r.imports(src, ident(sel.X)), f.unit) {
							return startup + " → " + constructor, file
						}
					}
				}
			}
		}
	}
	return "", ""
}

// Restrict framework evidence to the imported package. Report environment
// variable names from source, never values from the analyzer's environment.
func (r *resolver) infraApolloSettings(main *source, alias string) string {
	units := r.imports(main, alias)
	if len(units) != 1 {
		return ""
	}
	u := units[0]
	r.load(u)
	fn := shardFunction(u, "initApolloAndLog")
	if fn == nil || fn.decl.Body == nil {
		return ""
	}
	var parts []string
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		switch st := n.(type) {
		case *ast.AssignStmt:
			if len(st.Lhs) != 1 || len(st.Rhs) != 1 {
				return true
			}
			dst, ok := st.Lhs[0].(*ast.SelectorExpr)
			if !ok || dst.Sel.Name != "AppID" || shortName(dst.X) != "Apollo" {
				return true
			}
			if v, ok := st.Rhs[0].(*ast.SelectorExpr); ok {
				parts = append(parts, "AppID 取自 "+v.Sel.Name)
			}
		case *ast.CallExpr:
			sel, ok := st.Fun.(*ast.SelectorExpr)
			if !ok || len(st.Args) != 1 || sel.Sel.Name != "Getenv" || fn.src.imports[ident(sel.X)] != "os" {
				return true
			}
			k := lit(st.Args[0])
			if k == "" {
				k = lit(u.globals[ident(st.Args[0])].expr)
			}
			if baseKeyName.MatchString(k) {
				parts = append(parts, "运行时读取 "+k)
			}
		}
		return true
	})
	if len(parts) == 0 {
		return ""
	}
	return "（" + strings.Join(parts, "，") + "）"
}
