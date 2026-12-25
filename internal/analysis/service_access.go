package analysis

import (
	"go/ast"
	"go/token"
	"net/url"
	"strings"
)

// Follow the URL parameter to a concrete HTTP verb inside a wrapper.
// A method name alone is not enough to classify an arbitrary Get as HTTP.
func (b *flowBuilder) httpWrapper(i int, c *ast.CallExpr) *Resource {
	edges := b.calls[i][c.Lparen]
	if len(edges) != 1 || edges[0].RPC != "" {
		return nil
	}
	dst := b.methods[edges[0].To]
	if dst.decl.Body == nil || dst.decl.Type.Params == nil {
		return nil
	}
	index := 0
	for _, field := range dst.decl.Type.Params.List {
		for _, param := range field.Names {
			if index >= len(c.Args) {
				return nil
			}
			arg := c.Args[index]
			index++
			name := strings.ToLower(param.Name)
			if name != "url" && name != "uri" && name != "endpoint" {
				continue
			}
			var verb string
			ast.Inspect(dst.decl.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 || ident(call.Args[0]) != param.Name {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch strings.ToUpper(sel.Sel.Name) {
				case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD":
					verb = strings.ToUpper(sel.Sel.Name)
				}
				return true
			})
			if verb != "" {
				m := b.methods[i]
				key := httpPath(redisScope{m: m, r: b.resolver}, arg, 0)
				if key != "" {
					return &Resource{System: "HTTP", Operation: verb, Key: key, Site: m.src.loc(c, shortName(c.Fun))}
				}
			}
		}
	}
	return nil
}

// Keep only the path. Never display URL credentials, query parameters or headers.
func httpPath(s redisScope, e ast.Expr, depth int) string {
	if depth > 12 || e == nil {
		return ""
	}
	if x, ok := e.(*ast.BinaryExpr); ok && x.Op == token.ADD {
		return httpPath(s, x.Y, depth+1)
	}
	if text := lit(e); text != "" {
		u, err := url.Parse(text)
		if err == nil && strings.HasPrefix(u.Path, "/") {
			return u.EscapedPath()
		}
		return ""
	}
	next, val := s.resolve(e)
	return httpPath(next, val, depth+1)
}

// Collect evidence separately from the expanded diagram's node budget. A
// nested RPC owns its own operations. Keep one shortest path per call site.
func (w *serviceWalk) serviceAccess(root int) []FlowNode {
	b := *w.flowBuilder
	b.BusinessFlow = BusinessFlow{}
	b.stack = append([]int(nil), w.stack...)
	queue := [][]int{{root}}
	seen := map[int]bool{root: true}
	for len(queue) > 0 {
		ids := queue[0]
		queue = queue[1:]
		id := ids[len(ids)-1]
		b.stack = append(b.stack[:len(w.stack)], ids...)
		frame := flowFrame{flowBuilder: &b, id: id, logicReader: logicReader{f: b.methods[id].src}}
		body := b.methods[id].decl.Body
		if body == nil {
			continue
		}
		ast.Inspect(body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			site := dbSite{id, c.Lparen}
			r := b.resources[site]
			if (r != nil && r.System == "HTTP") || (r == nil && b.queries[site] != nil) {
				frame.inline(c, 0)
				return true
			}
			for _, e := range b.calls[id][c.Lparen] {
				if e.RPC == "" && !seen[e.To] {
					seen[e.To] = true
					queue = append(queue, append(append([]int{}, ids...), e.To))
				}
			}
			return true
		})
	}
	return b.Nodes
}
