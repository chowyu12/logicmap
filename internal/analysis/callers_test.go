package analysis

import "testing"

func TestCallers(t *testing.T) {
	roots, o := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 import biz "example.org/worker/deep"
 func Local(){biz.New().Read()}
 func Loop(){Loop(); Direct()}
 func mount(r Router){
 r.GET("/one",Direct)
 r.POST("/two",Direct)
 r.GET("/three",Entry)
 r.GET("/local",Local)
 r.GET("/loop",Loop)
 r.GET("/other",Unknown)
 r.GET("/stream",Stream)
 r.GET("/cycle",Recursive)
 }`})
	for _, tc := range []struct {
		rpc, fn string
		count   int
	}{
		{"Catalog.Read", "", 4}, {"demo.Other.Read", "", 1}, {"demo.Catalog.Watch", "", 1},
		{"", "persist", 5}, {"", "(*Executor).Read", 5}, {"", "(*Unrelated).Read", 0}, {"", "Recursive", 1},
	} {
		o.Func = tc.fn
		g, err := Callers(roots, tc.rpc, o)
		if err != nil || len(g.Matches) != tc.count {
			t.Fatalf("%+v: %v %+v", tc, err, g)
		}
		for _, p := range g.Matches {
			if p.Path == "/local" && tc.rpc != "" {
				t.Fatal("local call treated as RPC")
			}
			if p.Candidate != (p.Path == "/three") {
				t.Fatalf("unexpected candidate %+v", p)
			}
			if tc.fn != "" && p.Nodes[len(p.Nodes)-1].Name != tc.fn {
				t.Fatal(p)
			}
			if tc.rpc != "" {
				last := p.Edges[len(p.Edges)-1]
				if last.RPC != g.RPC || (last.To < 0) != (p.Path == "/other") {
					t.Fatal(last)
				}
			}
		}
	}
	o.Func = "Read"
	if _, err := Callers(roots, "", o); err == nil {
		t.Fatal("ambiguous function")
	}
	o.Func = ""
	if _, err := Callers(roots, "Read", o); err == nil {
		t.Fatal("unqualified RPC")
	}
}
