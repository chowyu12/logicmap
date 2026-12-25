package analysis

import "testing"

func TestServicePaths(t *testing.T) {
	for _, tc := range []struct {
		name, body                            string
		calls, forks, joins, async, decisions int
	}{
		{"serial", "Direct();Direct()", 2, 0, 0, 0, 0},
		{"exclusive", "if ok {Direct()}else{Direct()}", 2, 0, 0, 0, 1},
		{"group", "g.Go(func()error{Direct();return nil});g.Go(func()error{Direct();return nil});_=g.Wait();Direct()", 3, 1, 1, 0, 0},
		{"batch", "for _,v:=range values{v:=v; g.Go(func()error{Direct();return nil})};g.Wait()", 1, 1, 1, 0, 0},
		{"conditional launch", "w.Add(1);go func(){defer w.Done();Direct()}();x:=prepare();if ok{w.Add(1);go func(){defer w.Done();Direct()}()};w.Wait();Direct()", 3, 1, 1, 0, 1},
		{"other group", "go func(){defer w.Done();Direct()}();other.Wait();Direct()", 2, 0, 0, 1, 0},
		{"no join", "g.Go(func()error{Direct();return nil});Direct()", 2, 0, 0, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roots, o := traceFixture(t)
			writeFixture(t, roots[0], map[string]string{"routes.go": "package web\nfunc Run(){" + tc.body + "}"})
			o.Func = "Run"
			o.Logic = true
			g, err := Trace(roots, o)
			if err != nil {
				t.Fatal(err)
			}
			f := g.ServiceFlow
			if f == nil || f.Partial || !f.Overview {
				t.Fatalf("missing projection %+v", f)
			}
			counts := map[string]int{}
			for _, n := range f.Nodes {
				counts[n.Kind]++
			}
			for _, e := range f.Edges {
				counts[e.Transfer]++
				a, b := f.Nodes[e.From-1], f.Nodes[e.To-1]
				if e.Transfer == "call" && (a.Callee != b.ServiceLane || b.Kind != "下游处理") {
					t.Fatal(a, b)
				}
				if tc.name == "group" && (e.Transfer == "return" && b.Kind != "汇合" && b.Kind != "结束" || a.Kind == "汇合" && b.Kind != "gRPC") {
					t.Fatal(a, b)
				}
			}
			for kind, want := range map[string]int{"call": tc.calls, "return": tc.calls - tc.async, "并发": tc.forks, "汇合": tc.joins, "异步": tc.async, "判断": tc.decisions} {
				if counts[kind] != want {
					t.Errorf("%s want %d, got %v", kind, want, counts)
				}
			}
		})
	}
}
