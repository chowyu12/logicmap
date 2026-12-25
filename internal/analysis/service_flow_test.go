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

func TestParallelClientBoundaries(t *testing.T) {
	roots, o := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{
		"go.mod": "module example.org/web\nrequire example.org/missing v1.2.3\n",
		"run.go": `package web
 import payments "example.org/missing/sdk"
 type Dependencies struct{ Billing payments.Reader }
 func Run(d *Dependencies){
  g.Go(func(){Direct()})
  g.Go(func(){d.Billing.Read(ctx,&payments.ReadRequest{})})
  g.Go(func(){d.Billing.Read(ctx,&payments.ReadRequest{})})
  g.Go(func(){d.Billing.Write(ctx,&payments.Unrelated{})})
  g.Wait()
 }`})
	o.Func = "Run"
	o.Logic = true
	g, err := Trace(roots, o)
	if err != nil {
		t.Fatal(err)
	}
	f := g.ServiceFlow
	if f == nil {
		t.Fatal("no overview")
	}
	clients, tasks, calls := 0, 0, 0
	lines := map[int]bool{}
	for _, n := range f.Nodes {
		if n.Boundary != nil {
			clients++
			lines[n.Line] = true
			if n.RPC != "" || n.Callee != "" || n.Boundary.Module != "example.org/missing@v1.2.3" || n.Boundary.Method != "Read" {
				t.Fatal(n)
			}
		}
	}
	for _, e := range f.Edges {
		if e.Task != "" {
			tasks++
		}
		if e.Transfer == "call" {
			calls++
		}
	}
	if clients != 2 || len(lines) != 2 || tasks != 3 || calls != 1 {
		t.Fatalf("clients=%d lines=%v tasks=%d calls=%d", clients, lines, tasks, calls)
	}
}
