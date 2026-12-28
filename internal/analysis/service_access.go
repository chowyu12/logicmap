package analysis

import (
	"go/ast"
	"go/token"
	"slices"
)

// Collect evidence separately from the expanded diagram's node budget. A
// nested RPC owns its own operations. Keep one shortest path per call site.
func (w *serviceWalk) serviceAccess(root int) []FlowNode {
	b := *w.flowBuilder
	b.BusinessFlow = BusinessFlow{}
	b.stack = append([]int(nil), w.stack...)
	queue := [][]int{{root}}
	seen := map[int]bool{root: true}
	// BFS selects the shortest evidence path. Display those sites in lexical
	// call order, so an earlier helper read precedes a later direct write.
	paths := map[int][]token.Pos{}
	order := map[int][]token.Pos{}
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
			if (r != nil && (r.System == "HTTP" || r.System == "Redis" || r.Instance != "")) || (r == nil && b.queries[site] != nil) {
				node := frame.inline(c, 0)
				order[node] = append(slices.Clone(paths[id]), c.Lparen)
				return true
			}
			for _, e := range b.calls[id][c.Lparen] {
				if e.RPC == "" && !seen[e.To] {
					seen[e.To] = true
					paths[e.To] = append(slices.Clone(paths[id]), c.Lparen)
					queue = append(queue, append(append([]int{}, ids...), e.To))
				}
			}
			return true
		})
	}
	slices.SortStableFunc(b.Nodes, func(a, b FlowNode) int { return slices.Compare(order[a.ID], order[b.ID]) })
	for i := range b.Nodes {
		b.Nodes[i].ID = i + 1
	}
	return b.Nodes
}
