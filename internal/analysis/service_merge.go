package analysis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
)

// Match projected alternatives, never arbitrary equal labels. Keep the original
// call graph untouched so each checkout can still be inspected independently.
func (w *serviceWalk) mergeAlternatives() {
	out := make([][]FlowLink, len(w.Nodes)+1)
	for _, e := range w.Edges {
		out[e.From] = append(out[e.From], e)
	}
	type pair struct{ a, b int }
	match := func(a, b int) []pair {
		pending := []pair{{a, b}}
		seen := map[pair]bool{}
		var pairs []pair
		for len(pending) > 0 {
			p := pending[0]
			pending = pending[1:]
			if p.a == p.b || seen[p] {
				continue
			}
			seen[p] = true
			x, y := w.Nodes[p.a-1], w.Nodes[p.b-1]
			if len(out[p.a]) != len(out[p.b]) || !w.sameServiceStep(x, y) {
				return nil
			}
			pairs = append(pairs, p)
			for i, e := range out[p.a] {
				other := out[p.b][i]
				if e.Outcome != other.Outcome || e.Label != other.Label || e.Task != other.Task || e.Transfer != other.Transfer {
					return nil
				}
				pending = append(pending, pair{e.To, other.To})
			}
		}
		return pairs
	}
	// A missing value and an expired value may lead to the same helper.
	// Share its tail only for consecutive decisions with the same continuation.
	for _, n := range w.Nodes {
		edges := out[n.ID]
		if n.Kind != "判断" || len(edges) != 2 {
			continue
		}
		x, y := w.Nodes[edges[0].To-1], w.Nodes[edges[1].To-1]
		if x.Kind != "判断" || y.Kind != "判断" || len(out[y.ID]) != 2 {
			continue
		}
		z := w.Nodes[out[y.ID][0].To-1]
		if x.serviceCall != "" && x.Function == z.Function && x.Line == z.Line && len(match(x.ID, z.ID)) > 0 {
			out[y.ID][0].To = x.ID
		}
	}
	redirect := map[int]int{}
	for _, n := range w.Nodes {
		if n.Kind != "候选" {
			continue
		}
		var keep []FlowLink
		for _, e := range out[n.ID] {
			merged := false
			for _, prior := range keep {
				pairs := match(prior.To, e.To)
				if len(pairs) == 0 {
					continue
				}
				for _, p := range pairs {
					first, other := &w.Nodes[p.a-1], &w.Nodes[p.b-1]
					if first.Function == other.Function {
						continue
					}
					for _, v := range []*FlowNode{first, other} {
						loc := w.graph.Nodes[v.Function]
						loc.Line = v.Line
						if !slices.Contains(first.Sources, loc) {
							first.Sources = append(first.Sources, loc)
						}
					}
				}
				merged = true
				break
			}
			if !merged {
				keep = append(keep, e)
			}
		}
		out[n.ID] = keep
		if len(keep) == 1 {
			redirect[n.ID] = keep[0].To
		} else {
			w.Nodes[n.ID-1].Text = fmt.Sprintf("存在 %d 条不同的候选路径", len(keep))
		}
	}
	w.Edges = nil
	for _, edges := range out {
		for _, e := range edges {
			for redirect[e.To] != 0 {
				e.To = redirect[e.To]
			}
			w.Edges = append(w.Edges, e)
		}
	}
	w.compact()
	w.markTransfers()
}

func (w *serviceWalk) sameServiceStep(a, b FlowNode) bool {
	if a.guardResult != b.guardResult || a.serviceCall != b.serviceCall || a.Kind != b.Kind || a.Text != b.Text || a.ServiceLane != b.ServiceLane || a.RPC != b.RPC || a.Registry != b.Registry || a.Callee != b.Callee || a.VersionNote != b.VersionNote || a.Deployment != b.Deployment || a.Candidate != b.Candidate || a.HTTP != nil || b.HTTP != nil || a.Boundary != nil || b.Boundary != nil || len(a.Accesses) != len(b.Accesses) {
		return false
	}
	x, y := w.methods[a.Function], w.methods[b.Function]
	if x.loc.Name != y.loc.Name || a.Line-x.loc.Line != b.Line-y.loc.Line {
		return false
	}
	if x != y && (x.src.importPath == "" || x.src.importPath != y.src.importPath || x.src.name != y.src.name || x.src.text(x.decl) != y.src.text(y.decl)) {
		return false
	}
	for i, u := range a.Accesses {
		v := b.Accesses[i]
		if u.Kind != v.Kind || u.Text != v.Text || u.Candidate != v.Candidate {
			return false
		}
		// Location paths differ across checkouts. Compare the actual query and
		// resource facts, including filters, operation, key and expiration.
		facts := func(n FlowNode) []byte {
			if n.Database != nil {
				q := *n.Database
				q.Evidence = nil
				data, _ := json.Marshal(q)
				return data
			}
			if n.Resource != nil {
				r := *n.Resource
				r.Site = Location{}
				data, _ := json.Marshal(r)
				return data
			}
			return nil
		}
		if !bytes.Equal(facts(u), facts(v)) {
			return false
		}
	}
	return true
}
