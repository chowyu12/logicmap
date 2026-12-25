package analysis

import (
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"path"
	"sort"
	"strings"
)

// API keeps the contract, registration and executable entry separate.
type API struct {
	items                           map[string][]APIField
	Repo                            int
	Method, Path, Handler           string
	Group, Description              string
	Request, Response               string
	RequestFields, ResponseFields   []APIField
	Registration, Definition, Entry *Location
	Issue                           string `json:",omitempty"`
}
type APIField struct {
	Name, Type, Comment string
	Default             string `json:"-"`
}
type apiKey struct {
	repo                         int
	module, method, url, handler string
}
type route struct {
	API
	module, dir, importPath, receiver, factory string
}

func (a route) key() apiKey { return apiKey{a.Repo, a.module, a.Method, a.Path, a.Handler} }

type contractType struct {
	repo         int
	module, name string
}
type apiIndex struct {
	routes, definitions []route
	schemas             map[contractType][]APIField
	packages            map[string][]packageDir
	factories           map[factoryKey][]string
	contracts           map[factoryKey][]string
}
type factoryKey struct {
	repo      int
	dir, name string
}
type packageDir struct {
	repo int
	dir  string
}

func newAPIIndex() *apiIndex {
	return &apiIndex{contracts: map[factoryKey][]string{}, factories: map[factoryKey][]string{}, schemas: map[contractType][]APIField{}, packages: map[string][]packageDir{}}
}
func (idx *apiIndex) finish(w *Workspace) {
	type key struct {
		repo      int
		dir, name string
	}
	symbols := map[key][]Location{}
	methods := map[key][]key{}
	for _, file := range w.Files {
		for _, s := range file.Symbols {
			k := key{file.Repo, path.Dir(file.Path), s.Name}
			if _, member, ok := strings.Cut(s.Name, ")."); ok && len(symbols[k]) == 0 {
				method := key{file.Repo, k.dir, member}
				methods[method] = append(methods[method], k)
			}
			symbols[k] = append(symbols[k], Location{w.Repositories[file.Repo].Root, file.Repo, file.Path, s.Name, s.Line})
		}
	}
	defs := map[apiKey][]int{}
	used := make([]bool, len(idx.definitions))
	for i, d := range idx.definitions {
		defs[d.key()] = append(defs[d.key()], i)
	}
	add := func(a route) {
		fields := func(name string) []APIField {
			return idx.schemas[contractType{a.Repo, a.module, strings.TrimLeft(name, "[]*")}]
		}
		a.RequestFields = fields(a.Request)
		a.ResponseFields = fields(a.Response)
		for _, v := range a.ResponseFields {
			if strings.HasPrefix(v.Type, "[]") {
				if a.items == nil {
					a.items = map[string][]APIField{}
				}
				a.items[v.Name] = fields(v.Type)
			}
		}
		if a.Group == "" {
			a.Group = strings.Split(strings.TrimLeft(a.Path, "/"), "/")[0]
		}
		w.APIs = append(w.APIs, a.API)
	}
	for _, a := range idx.routes {
		keyDef := a.key()
		matches := defs[keyDef]
		if len(matches) == 0 && strings.HasSuffix(a.Handler, "Handler") {
			keyDef.handler = strings.TrimSuffix(a.Handler, "Handler")
			matches = defs[keyDef]
		}
		if len(matches) == 1 {
			d := idx.definitions[matches[0]]
			used[matches[0]] = true
			a.Definition = d.Definition
			a.Description = d.Description
			a.Group = d.Group
			a.Request = d.Request
			a.Response = d.Response
		}
		if a.factory != "" {
			names := idx.factories[factoryKey{a.Repo, a.dir, a.factory}]
			if len(names) == 1 {
				a.receiver = names[0]
			} else {
				a.Issue = "未确认构造函数返回类型"
			}
		}
		var locs []Location
		lookup := func(repo int, dir string) {
			if a.receiver != "" {
				// Require the full declared method set in the same package.
				if contract := idx.contracts[factoryKey{repo, dir, a.receiver}]; len(contract) > 0 {
					for _, k := range methods[key{repo, dir, a.Handler}] {
						recv := strings.Trim(strings.TrimSuffix(k.name, "."+a.Handler), "(*)")
						count := 0
						for _, name := range contract {
							if len(symbols[key{repo, dir, "(" + recv + ")." + name}])+len(symbols[key{repo, dir, "(*" + recv + ")." + name}]) == 1 {
								count++
							}
						}
						if count == len(contract) {
							locs = append(locs, symbols[k]...)
						}
					}
					return
				}
				for _, recv := range []string{"(" + a.receiver + ").", "(*" + a.receiver + ")."} {
					locs = append(locs, symbols[key{repo, dir, recv + a.Handler}]...)
				}
			} else {
				locs = append(locs, symbols[key{repo, dir, a.Handler}]...)
			}
		}
		if a.Issue == "" {
			if a.importPath == "" {
				lookup(a.Repo, a.dir)
			} else {
				for _, p := range idx.packages[a.importPath] {
					lookup(p.repo, p.dir)
				}
			}
			switch len(locs) {
			case 1:
				a.Entry = &locs[0]
			case 0:
				a.Issue = "未找到处理函数声明"
			default:
				a.Issue = "处理函数有多个候选"
			}
		}
		add(a)
	}
	for i, d := range idx.definitions {
		if !used[i] {
			d.Issue = "仅有接口定义，未匹配 Go 注册"
			add(d)
		}
	}
	sort.SliceStable(w.APIs, func(i, j int) bool {
		a, b := w.APIs[i], w.APIs[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		return a.Repo < b.Repo
	})
}

func (w Workspace) FindAPI(method, url string, repo int) (API, error) {
	var matches []API
	for _, a := range w.APIs {
		if strings.EqualFold(a.Method, method) && a.Path == url && (repo < 0 || a.Repo == repo) {
			matches = append(matches, a)
		}
	}
	if len(matches) == 0 {
		return API{}, fmt.Errorf("未找到 %s %s，请用 api search 检查注册路径", method, url)
	}
	if len(matches) > 1 {
		return API{}, fmt.Errorf("匹配 %d 个接口，请用 -repo 指定仓库编号或缩小目录范围", len(matches))
	}
	return matches[0], nil
}

const dynamicPrefix = "\x00"

func joinURL(prefix, url string) string {
	if prefix == dynamicPrefix {
		return ""
	}
	if prefix == "" || prefix == "/" {
		return url
	}
	return "/" + strings.Trim(prefix, "/") + "/" + strings.TrimPrefix(url, "/")
}
func verb(x string) bool {
	switch x {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "CONNECT", "TRACE", "ANY":
		return true
	}
	return false
}
func accessor(e ast.Expr) string {
	if sel, ok := e.(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}
	return ident(e)
}
func (idx *apiIndex) goFile(root, repo int, rel, module, pkg string, fs *token.FileSet, f *ast.File) {
	dir := path.Dir(rel)
	if pkg != "" {
		dirs := idx.packages[pkg]
		item := packageDir{repo, dir}
		if len(dirs) == 0 || dirs[len(dirs)-1] != item {
			idx.packages[pkg] = append(dirs, item)
		}
	}
	imports := map[string]string{}
	for _, im := range f.Imports {
		p := lit(im.Path)
		id := path.Base(p)
		if im.Name != nil {
			id = im.Name.Name
		}
		imports[id] = p
	}
	constants := map[string]string{}
	var str func(ast.Expr) string
	str = func(e ast.Expr) string {
		switch v := e.(type) {
		case *ast.Ident:
			return constants[v.Name]
		case *ast.BinaryExpr:
			if v.Op == token.ADD {
				a, b := str(v.X), str(v.Y)
				if a != "" && b != "" {
					return a + b
				}
			}
		case *ast.SelectorExpr:
			if imports[ident(v.X)] == "net/http" && strings.HasPrefix(v.Sel.Name, "Method") {
				return strings.ToUpper(strings.TrimPrefix(v.Sel.Name, "Method"))
			}
		}
		return lit(e)
	}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.TYPE {
			for _, spec := range g.Specs {
				t := spec.(*ast.TypeSpec)
				if iface, ok := t.Type.(*ast.InterfaceType); ok {
					var methods []string
					for _, field := range iface.Methods.List {
						if len(field.Names) != 1 {
							methods = nil
							break
						}
						methods = append(methods, field.Names[0].Name)
					}
					idx.contracts[factoryKey{repo, dir, t.Name.Name}] = methods
				}
			}
		}
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.CONST {
			for _, spec := range g.Specs {
				if v, ok := spec.(*ast.ValueSpec); ok {
					for i, id := range v.Names {
						if i < len(v.Values) {
							constants[id.Name] = str(v.Values[i])
						}
					}
				}
			}
		}
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if fn.Recv == nil && fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
			if name := ident(fn.Type.Results.List[0].Type); name != "" {
				k := factoryKey{repo, dir, fn.Name.Name}
				idx.factories[k] = append(idx.factories[k], name)
			}
		}
		groups := map[string]string{}
		types := map[string]ast.Expr{}
		for _, list := range []*ast.FieldList{fn.Recv, fn.Type.Params} {
			if list != nil {
				for _, p := range list.List {
					for _, n := range p.Names {
						types[n.Name] = p.Type
					}
				}
			}
		}
		record := func(method, url string, handler ast.Expr, n ast.Node) {
			method = strings.ToUpper(method)
			if !verb(method) || !strings.HasPrefix(url, "/") || handler == nil {
				return
			}
			if c, ok := handler.(*ast.CallExpr); ok {
				if accessor(c.Fun) == "HandlerFunc" && len(c.Args) == 1 {
					handler = c.Args[0]
				} else {
					handler = c.Fun
				}
			}
			name := accessor(handler)
			a := route{API: API{Repo: repo, Method: method, Path: url, Handler: name, Registration: &Location{root, repo, rel, fn.Name.Name, fs.PositionFor(n.Pos(), false).Line}}, dir: dir, module: module}
			if name == "" {
				a.Handler = "(inline)"
				a.Issue = "内联或动态处理函数"
			}
			if sel, ok := handler.(*ast.SelectorExpr); ok {
				id := ident(sel.X)
				if p := imports[id]; p != "" {
					a.importPath = p
				} else if ty := types[id]; ty != nil {
					if call, ok := ty.(*ast.CallExpr); ok {
						a.factory = ident(call.Fun)
					} else {
						a.receiver = accessor(bare(ty))
					}
					if other, ok := bare(ty).(*ast.SelectorExpr); ok {
						a.importPath = imports[ident(other.X)]
					}
					if a.receiver == "" && a.factory == "" {
						a.Issue = "接收者类型未知"
					}
				} else {
					a.Issue = "无法确认处理函数所属包或类型"
				}
			}
			idx.routes = append(idx.routes, a)
		}
		var group func(ast.Expr) string
		group = func(e ast.Expr) string {
			if c, ok := e.(*ast.CallExpr); ok && len(c.Args) > 0 {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Group" {
					base, part := group(sel.X), str(c.Args[0])
					if arg, ok := c.Args[0].(*ast.BasicLit); ok && arg.Kind == token.STRING && part == "" {
						return base
					}
					if part == "" || base == dynamicPrefix {
						return dynamicPrefix
					}
					return joinURL(base, "/"+strings.TrimPrefix(part, "/"))
				}
			}
			return groups[ident(e)]
		}
		// Prefix options apply only to route literals inside their own registration call.
		type bindings struct {
			prefix string
			groups map[string]string
			types  map[string]ast.Expr
		}
		var stack []bindings
		prefix := ""
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if n == nil {
				last := stack[len(stack)-1]
				prefix, groups, types = last.prefix, last.groups, last.types
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, bindings{prefix, groups, types})
			switch x := n.(type) {
			case *ast.BlockStmt:
				groups = maps.Clone(groups)
				types = maps.Clone(types)
			case *ast.AssignStmt:
				for i, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok && i < len(x.Rhs) {
						groups[id.Name] = group(x.Rhs[i])
						if call, ok := x.Rhs[i].(*ast.CallExpr); ok {
							types[id.Name] = call
						}
						if obj, ok := bare(x.Rhs[i]).(*ast.CompositeLit); ok {
							types[id.Name] = obj.Type
						}
					}
				}
			case *ast.CallExpr:
				for _, arg := range x.Args {
					if opt, ok := arg.(*ast.CallExpr); ok && len(opt.Args) > 0 && accessor(opt.Fun) == "WithPrefix" {
						prefix = str(opt.Args[0])
						if prefix == "" {
							prefix = dynamicPrefix
						}
					}
				}
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || len(x.Args) < 2 {
					break
				}
				method := sel.Sel.Name
				url := str(x.Args[0])
				if method == "HandleFunc" || method == "Handle" {
					method = "ANY"
					if left, right, ok := strings.Cut(url, " "); ok && verb(left) {
						method = left
						url = strings.TrimSpace(right)
					}
					if method == "ANY" && len(x.Args) >= 3 && verb(url) {
						method = url
						url = str(x.Args[1])
					}
				} else if method == "Any" {
					method = "ANY"
				}
				if verb(method) && strings.HasPrefix(url, "/") {
					record(method, joinURL(group(sel.X), url), x.Args[len(x.Args)-1], x)
				}
			case *ast.CompositeLit:
				var m, url string
				var h ast.Expr
				for _, el := range x.Elts {
					if kv, ok := el.(*ast.KeyValueExpr); ok {
						switch ident(kv.Key) {
						case "Method":
							m = str(kv.Value)
						case "Path":
							url = str(kv.Value)
						case "Handler":
							h = kv.Value
						}
					}
				}
				if m != "" && url != "" {
					record(m, joinURL(prefix, url), h, h)
				}
			}
			return true
		})
	}
}
