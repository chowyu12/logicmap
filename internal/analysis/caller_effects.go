package analysis

import (
	"go/ast"
	"strings"
)

// CallerEffect is a possible operation inside the selected implementation.
// It does not assert that every caller takes that branch.
type CallerEffect struct {
	System, Operation string
	Read, Write       bool
	Site              Location
}

// Traverse local Go calls only. Do not attribute a nested service's effects
// to its caller, or use client code as evidence for an unresolved RPC.
func (out *CallerReport) callerEffects(queue []*method, incoming map[*method][]arc) {
	if len(out.Matches) == 0 {
		return
	}
	b, ids := callerGraph(queue, incoming)
	byLoc := map[Location]*method{}
	children := map[*method][]*method{}
	for _, m := range queue {
		byLoc[m.loc] = m
		for _, a := range incoming[m] {
			if a.edge.RPC == "" && !a.edge.Candidate {
				children[a.from] = append(children[a.from], m)
			}
		}
	}
	cache := map[*method][]CallerEffect{}
	bound := map[*unit]*dbBindings{}
	for i := range out.Matches {
		p := &out.Matches[i]
		if out.RPC != "" && p.Edges[len(p.Edges)-1].To < 0 {
			continue
		}
		root := byLoc[p.Nodes[len(p.Nodes)-1]]
		if root == nil {
			continue
		}
		if effects, ok := cache[root]; ok {
			p.Effects = effects
			continue
		}
		seen := map[*method]bool{root: true}
		todo := []*method{root}
		for len(todo) > 0 {
			m := todo[0]
			todo = todo[1:]
			for _, child := range children[m] {
				if !seen[child] {
					seen[child] = true
					todo = append(todo, child)
				}
			}
			if m.decl.Body == nil {
				continue
			}
			u := m.src.unit
			if bound[u] == nil {
				bound[u] = bindings(u)
			}
			scanStatements(m, bound[u], nil, func(c *ast.CallExpr, s string) {
				switch shortName(c.Fun) {
				case "Prepare", "PrepareContext":
					return
				}
				q := queryFromSQL(s, shortName(c.Fun) == "PrepareBatch")
				if q == nil || len(q.Tables) == 0 {
					return
				}
				op := q.Operation
				if op == "" {
					op = "SELECT"
				}
				read := op == "SELECT"
				p.Effects = append(p.Effects, CallerEffect{"SQL", op + " · " + strings.Join(q.Tables, "、"), read, !read, m.src.loc(c, "SQL")})
			}, nil)

			ast.Inspect(m.decl.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || redisOps[strings.ToUpper(shortName(c.Fun))] == "" {
					return true
				}
				if r := b.clientAt(ids[m], c); r != nil && r.System == "Redis" {
					mode := redisOps[r.Operation]
					p.Effects = append(p.Effects, CallerEffect{"Redis", r.Operation, strings.Contains(mode, "r"), strings.Contains(mode, "w"), r.Site})
				}
				return true
			})
		}
		cache[root] = p.Effects
	}
}
