package analysis

import (
	"go/ast"
	"go/token"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var baseKeyName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,95}$`)

const baseMarker = "\x00base\x00"

type httpSink struct {
	verb             string
	method, endpoint ast.Expr
	weak             bool
}

func verbName(v string) string {
	v = strings.ToUpper(strings.TrimPrefix(v, "Method"))
	if v == "POSTFORM" {
		return "POST"
	}
	switch v {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return v
	}
	return ""
}
func verbExpr(s redisScope, e ast.Expr) string {
	for range 10 {
		if e == nil {
			return ""
		}
		if sel, ok := e.(*ast.SelectorExpr); ok {
			if s.m.src.imports[ident(sel.X)] == "net/http" {
				return verbName(sel.Sel.Name)
			}
			// Follow a request options parameter to the caller's Method assignment.
			if s.parent != nil && s.m.decl != nil {
				idx := 0
				for _, field := range s.m.decl.Type.Params.List {
					for _, param := range field.Names {
						if param.Name == ident(sel.X) && idx < len(s.args) {
							arg := s.args[idx]
							if id := ident(arg); id != "" {
								var rhs ast.Expr
								for _, st := range s.parent.m.decl.Body.List {
									if st.End() >= arg.Pos() {
										break
									}
									a, ok := st.(*ast.AssignStmt)
									if !ok || len(a.Lhs) != 1 {
										continue
									}
									if fld, ok := a.Lhs[0].(*ast.SelectorExpr); ok && ident(fld.X) == id && fld.Sel.Name == sel.Sel.Name {
										rhs = a.Rhs[0]
									}
								}
								if rhs != nil {
									return verbExpr(*s.parent, rhs)
								}
							}
						}
						idx++
					}
				}
			}
		}
		if lit(e) != "" {
			return verbName(lit(e))
		}
		s, e = s.resolve(e)
	}
	return ""
}

// Inspect the receiver itself. An HTTP request elsewhere in the same
// function must not promote cache.Get or headers.Get to a network call.
func httpReceiver(m *method, recv ast.Expr) bool {
	f := m.src
	var init ast.Expr
	if id, ok := recv.(*ast.Ident); ok {
		_, init = (redisScope{m: m}).resolve(id)
		if init != nil {
			recv = init
		}
		for _, field := range m.decl.Type.Params.List {
			for _, name := range field.Names {
				if name.Name == id.Name {
					recv = field.Type
				}
			}
		}
	}
	if v, ok := bare(recv).(*ast.CompositeLit); ok {
		recv = v.Type
	}
	if sel, ok := bare(recv).(*ast.SelectorExpr); ok {
		pkg := f.imports[ident(sel.X)]
		if pkg == "net/http" && (sel.Sel.Name == "DefaultClient" || sel.Sel.Name == "Client") {
			return true
		}
		if strings.Contains(pkg, "/resty") && sel.Sel.Name == "Request" {
			return true
		}
	}
	for {
		call, ok := recv.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		switch sel.Sel.Name {
		case "R", "SetQueryParam", "SetResult":
			return true
		}
		recv = sel.X
	}
}

// url.Parse followed by a query-only update preserves the host and path.
func parsedAddress(m *method, e ast.Expr) ast.Expr {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return e
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "String" || ident(sel.X) == "" {
		return e
	}
	var address ast.Expr
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= call.Pos() {
			return false
		}
		a, ok := n.(*ast.AssignStmt)
		if !ok || a.End() >= call.Pos() {
			return true
		}
		for _, lhs := range a.Lhs {
			if field, ok := lhs.(*ast.SelectorExpr); ok && ident(field.X) == ident(sel.X) && field.Sel.Name != "RawQuery" {
				address = nil
			}
			if ident(lhs) != ident(sel.X) {
				continue
			}
			address = nil
			if parse, ok := a.Rhs[0].(*ast.CallExpr); ok && len(parse.Args) == 1 {
				if ctor, ok := parse.Fun.(*ast.SelectorExpr); ok && ctor.Sel.Name == "Parse" && m.src.imports[ident(ctor.X)] == "net/url" {
					address = parse.Args[0]
				}
			}
		}
		return true
	})
	if address != nil {
		return address
	}
	return e
}

func detectHTTP(m *method, c *ast.CallExpr) httpSink {
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || len(c.Args) == 0 {
		return httpSink{}
	}
	f := m.src
	pkg := f.imports[ident(sel.X)]
	verb := verbName(sel.Sel.Name)
	if pkg == "net/http" && verb != "" {
		return httpSink{verb: verb, endpoint: c.Args[0]}
	}
	if sel.Sel.Name == "Do" {
		arg := c.Args[0]
		if id, ok := arg.(*ast.Ident); ok {
			ast.Inspect(m.decl.Body, func(n ast.Node) bool {
				if n == nil || n.Pos() >= c.Pos() {
					return false
				}
				if a, ok := n.(*ast.AssignStmt); ok && a.End() < c.Pos() && ident(a.Lhs[0]) == id.Name {
					arg = a.Rhs[0]
				}
				return true
			})
		}
		if call, ok := arg.(*ast.CallExpr); ok {
			if ctor, ok := call.Fun.(*ast.SelectorExpr); ok && f.imports[ident(ctor.X)] == "net/http" {
				offset := 0
				if ctor.Sel.Name == "NewRequestWithContext" {
					offset = 1
				} else if ctor.Sel.Name != "NewRequest" {
					return httpSink{}
				}
				if len(call.Args) > offset+1 {
					return httpSink{method: call.Args[offset], endpoint: call.Args[offset+1]}
				}
			}
		}
	}
	if verb == "" && sel.Sel.Name != "Execute" {
		return httpSink{}
	}
	if !httpReceiver(m, sel.X) {
		// An untyped transport is only a candidate when a URL parameter
		// is forwarded and its caller actually supplies an absolute path.
		if verb != "" && ident(sel.X) == "client" && strings.EqualFold(ident(c.Args[0]), "url") {
			return httpSink{verb: verb, endpoint: c.Args[0], weak: true}
		}
		return httpSink{}
	}
	if sel.Sel.Name == "Execute" && len(c.Args) > 1 {
		return httpSink{method: c.Args[0], endpoint: c.Args[1]}
	}
	if verb != "" {
		return httpSink{verb: verb, endpoint: c.Args[0]}
	}
	return httpSink{}
}

// Recover a functional option only if the setter targets the same package,
// receiver type and field and has exactly one reachable binding.
func (b *flowBuilder) optionURL(s redisScope, sel *ast.SelectorExpr) keyPattern {
	unknown := keyPattern{"", ""}
	if s.m.decl == nil || s.m.decl.Recv == nil {
		return unknown
	}
	recv := s.m.decl.Recv.List[0]
	if len(recv.Names) != 1 || ident(sel.X) != recv.Names[0].Name {
		return unknown
	}
	var result keyPattern
	for _, edge := range b.graph.Edges {
		setter := b.methods[edge.To]
		if setter.decl == nil || setter.src.unit != s.m.src.unit || setter.decl.Body == nil || setter.decl.Type.Params.NumFields() != 1 {
			continue
		}
		names := setter.decl.Type.Params.List[0].Names
		if len(names) != 1 {
			continue
		}
		for _, st := range setter.decl.Body.List {
			ret, ok := st.(*ast.ReturnStmt)
			if !ok || len(ret.Results) != 1 {
				continue
			}
			fn, ok := ret.Results[0].(*ast.FuncLit)
			if !ok || len(fn.Type.Params.List) != 1 {
				continue
			}
			arg := fn.Type.Params.List[0]
			if ident(arg.Type) != ident(recv.Type) || len(arg.Names) != 1 {
				continue
			}
			for _, st := range fn.Body.List {
				a, ok := st.(*ast.AssignStmt)
				if !ok || len(a.Lhs) != 1 || ident(a.Rhs[0]) != names[0].Name {
					continue
				}
				fld, ok := a.Lhs[0].(*ast.SelectorExpr)
				if !ok || fld.Sel.Name != sel.Sel.Name || ident(fld.X) != arg.Names[0].Name {
					continue
				}
				caller := b.methods[edge.From]
				args := s.state.index.arguments(arc{caller, setter, edge})
				if len(args) != 1 || result != nil || caller.src.repo != s.m.src.repo {
					return unknown
				}
				result = (redisScope{m: caller, r: s.r, state: s.state}).key(args[0], 0)
			}
		}
	}
	if result == nil {
		return unknown
	}
	return result
}

func (b *flowBuilder) discoverHTTP(mark func(int)) {
	idx := &redisIndex{graph: b, ids: b.keys.ids, args: map[*method]map[token.Pos][]ast.Expr{}}
	incoming := make([][]CallEdge, len(b.methods))
	for _, e := range b.graph.Edges {
		if e.RPC == "" && len(b.calls[e.From][e.pos]) == 1 {
			incoming[e.To] = append(incoming[e.To], e)
		}
	}
	// Promoting an HTTP sink to its caller replaces that call site with a
	// terminal resource. Stop before swallowing a sibling service path.
	dispatch := make([]bool, len(b.methods))
	var protect func(int)
	protect = func(i int) {
		if dispatch[i] {
			return
		}
		dispatch[i] = true
		for _, edge := range incoming[i] {
			protect(edge.From)
		}
	}
	for _, edge := range b.graph.Edges {
		if edge.RPC != "" {
			protect(edge.From)
		}
	}
	for i, m := range b.methods {
		if m.decl.Body == nil || strings.HasSuffix(m.src.path, ".pb.go") {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sink := detectHTTP(m, c)
			if sink.endpoint == nil {
				return true
			}
			sink.endpoint = parsedAddress(m, sink.endpoint)
			budget := 100
			var follow func(int, []CallEdge)
			follow = func(id int, chain []CallEdge) {
				budget--
				if budget < 0 {
					return
				}
				pending := false
				state := &keyEval{index: idx, http: true}
				s := redisScope{m: b.methods[id], r: b.resolver, state: state, pending: &pending}
				site := dbSite{id, c.Lparen}
				if len(chain) > 0 {
					site.pos = chain[len(chain)-1].pos
				}
				for j := len(chain) - 1; j >= 0; j-- {
					e := chain[j]
					dst := b.methods[e.To]
					s = s.child(dst, idx.arguments(arc{s.m, dst, e}))
					pos := c.Lparen
					if j > 0 {
						pos = chain[j-1].pos
					}
					if excludedHTTPBranch(s, pos) {
						return
					}
				}
				verb := sink.verb
				if verb == "" {
					verb = verbExpr(s, sink.method)
				}
				pat := s.key(sink.endpoint, 0)
				if pending && !dispatch[id] && len(chain) < 8 && len(incoming[id]) > 0 {
					for _, e := range incoming[id] {
						if e.From == i || slices.ContainsFunc(chain, func(p CallEdge) bool { return p.From == e.From }) {
							continue
						}
						follow(e.From, append(chain, e))
					}
					return
				}
				if verb == "" {
					return
				}
				if len(pat) > 1 && state.config == "" {
					scope, expr := s, sink.endpoint
					for k := 0; k < 12 && expr != nil; k++ {
						if field, ok := expr.(*ast.SelectorExpr); ok {
							pat = b.optionURL(scope, field)
							break
						}
						scope, expr = scope.resolve(expr)
					}
				}
				text, _, _ := strings.Cut(pat.display(), "?")
				text, _, _ = strings.Cut(text, "#")
				if strings.HasPrefix(text, baseMarker) {
					state.config, text, _ = strings.Cut(strings.TrimPrefix(text, baseMarker), "\x00")
				} else {
					state.config = ""
				}
				if sink.weak && (!strings.HasPrefix(text, "/") || len(chain) == 0) {
					return
				}
				r := &Resource{System: "HTTP", Operation: verb, BaseKey: state.config, Site: b.methods[id].src.loc(c, shortName(c.Fun))}
				if field, ok := strings.CutPrefix(r.BaseKey, "field:"); ok {
					r.BaseField = field
					r.BaseKey = ""
				}
				if len(chain) > 0 {
					r.Site = b.methods[id].loc
					r.Site.Line = chain[len(chain)-1].Line
				}
				if strings.Contains(text, "{…}") || state.conditional || strings.Contains(text, baseMarker) {
					r.Dynamic = true
				} else if text == "" && r.BaseKey != "" {
					r.endpoint = true
				} else if u, err := url.Parse(text); err == nil && strings.HasPrefix(u.Path, "/") && (u.Scheme == "" || u.Scheme == "https" || u.Scheme == "http") {
					r.Key = u.EscapedPath()
					if u.User == nil {
						r.Host = u.Host
						if u.Scheme != "" {
							r.origin = u.Scheme + "://" + u.Host
						}
						if r.Host == "" && !r.endpoint && r.BaseKey == "" && r.BaseField == "" {
							if sel, ok := c.Fun.(*ast.SelectorExpr); ok && verbName(sel.Sel.Name) != "" {
								r.Host = clientOrigin(s, sel.X, 0)
							}
						}
					}
				} else {
					r.Dynamic = true
				}
				if old := b.resources[site]; old != nil {
					if old.System == "HTTP" && (old.Operation != verb || old.Host != r.Host || old.origin != r.origin || old.Key != r.Key || old.BaseKey != r.BaseKey || old.BaseField != r.BaseField) {
						old.Host = ""
						old.origin = ""
						old.Key = ""
						old.BaseKey = ""
						old.BaseField = ""
						old.Dynamic = true
						old.Operation = "HTTP"
					}
					return
				}
				b.resources[site] = r
				mark(id)
			}
			follow(i, nil)
			return true
		})
	}
}

// clientOrigin follows the specific request builder, including a factory
// returning (request, error). Do not borrow a base URL from another client.
func clientOrigin(s redisScope, expr ast.Expr, depth int) string {
	if depth > 12 || s.m.decl == nil {
		return ""
	}
	switch v := expr.(type) {
	case *ast.Ident:
		next, val := s.resolve(v)
		return clientOrigin(next, val, depth+1)
	case *ast.CallExpr:
		sel, ok := v.Fun.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		if sel.Sel.Name == "R" || strings.HasPrefix(sel.Sel.Name, "Set") {
			return clientOrigin(s, sel.X, depth+1)
		}
		targets := s.state.index.targets(s.m, v.Lparen)
		if len(targets) != 1 || targets[0].decl.Body == nil {
			return ""
		}
		var result ast.Expr
		for _, st := range targets[0].decl.Body.List {
			if ret, ok := st.(*ast.ReturnStmt); ok && len(ret.Results) > 0 {
				if result != nil {
					return ""
				}
				result = ret.Results[0]
			}
		}
		return clientOrigin(s.child(targets[0], v.Args), result, depth+1)
	case *ast.SelectorExpr:
		recv := s.m.decl.Recv
		if recv == nil || len(recv.List[0].Names) != 1 || ident(v.X) != recv.List[0].Names[0].Name {
			return ""
		}
		return constructorOrigin(s.m.src.unit, ident(recv.List[0].Type), v.Sel.Name)
	}
	return ""
}

func constructorOrigin(u *unit, typ, field string) string {
	var host string
	for _, methods := range u.funcs {
		for _, m := range methods {
			if m.decl.Recv != nil || m.decl.Body == nil {
				continue
			}
			for _, st := range m.decl.Body.List {
				a, ok := st.(*ast.AssignStmt)
				if !ok || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
					continue
				}
				dst, ok := a.Lhs[0].(*ast.SelectorExpr)
				if !ok || dst.Sel.Name != field {
					continue
				}
				scope := redisScope{m: m}
				_, init := scope.resolve(dst.X)
				obj, ok := bare(init).(*ast.CompositeLit)
				if !ok || ident(obj.Type) != typ {
					continue
				}
				call, ok := a.Rhs[0].(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return ""
				}
				setter, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || setter.Sel.Name != "SetBaseURL" {
					return ""
				}
				pat := scope.key(call.Args[0], 0)
				if len(pat) != 1 {
					return ""
				}
				base, err := url.Parse(pat[0])
				if err != nil || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Scheme != "https" && base.Scheme != "http" || !logHost.MatchString(base.Host) || base.Path != "" && base.Path != "/" || host != "" && host != base.Host {
					return ""
				}
				host = base.Host
			}
		}
	}
	return host
}

// Only bind a switch to a request inside the true branch of a checked
// lookup on the same config map as the URL. Do not expose arbitrary values.
func requestSwitch(m *method, pos token.Pos, urlKey string) (key, want string) {
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		stmt, ok := n.(*ast.IfStmt)
		if !ok || pos < stmt.Body.Pos() || pos > stmt.Body.End() {
			return true
		}
		init, ok := stmt.Init.(*ast.AssignStmt)
		if !ok || len(init.Lhs) != 2 || len(init.Rhs) != 1 {
			return true
		}
		lookup, ok := init.Rhs[0].(*ast.IndexExpr)
		if !ok || !baseKeyName.MatchString(lit(lookup.Index)) {
			return true
		}
		cond, ok := stmt.Cond.(*ast.BinaryExpr)
		if !ok || cond.Op != token.LAND || ident(cond.X) != ident(init.Lhs[1]) {
			return true
		}
		eq, ok := cond.Y.(*ast.BinaryExpr)
		if !ok || eq.Op != token.EQL || ident(eq.X) != ident(init.Lhs[0]) || !switchValue(lit(eq.Y)) {
			return true
		}
		ast.Inspect(stmt.Body, func(node ast.Node) bool {
			if item, ok := node.(*ast.IndexExpr); ok && item.Pos() < pos && lit(item.Index) == urlKey && m.src.text(item.X) == m.src.text(lookup.X) {
				key, want = lit(lookup.Index), lit(eq.Y)
			}
			return true
		})
		return true
	})
	return
}
func switchValue(s string) bool {
	switch s {
	case "on", "off", "true", "false", "1", "0":
		return true
	}
	return false
}

// A wrapper can contain both GET and POST transports. Exclude an arm only
// when a method parameter and the compared verb resolve at this call site.
func excludedHTTPBranch(s redisScope, pos token.Pos) bool {
	if s.parent == nil || s.m.decl.Body == nil {
		return false
	}
	for _, stmt := range s.m.decl.Body.List {
		branch, ok := stmt.(*ast.IfStmt)
		if !ok || branch.Init != nil || pos < branch.Body.Pos() || pos > branch.End() {
			continue
		}
		test, ok := branch.Cond.(*ast.BinaryExpr)
		if !ok || (test.Op != token.EQL && test.Op != token.NEQ) {
			continue
		}
		param := ident(test.X)
		if param == "" {
			continue
		}
		for i := range s.args {
			if sqlParameter(s.m, i) != param {
				continue
			}
			actual, want := verbExpr(s, test.X), verbExpr(s, test.Y)
			if actual == "" || want == "" {
				return false
			}
			match := (actual == want) == (test.Op == token.EQL)
			return match != (pos <= branch.Body.End())
		}
	}
	return false
}
