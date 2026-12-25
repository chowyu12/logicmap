package analysis

import (
	"strings"
	"testing"
)

func TestFlowRoundTrip(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"mount.go": `package web
func mount(r Router){r.POST("/orders",Handler)}
func Handler(){if !ValidateUser(){return};Direct();PublishEvent()}
func ValidateUser()bool{return true}
func PublishEvent(){}
`})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
type Executor struct{}
func New()*Executor{return &Executor{}}
func(e *Executor)Read(){if !allowed(){return};SaveOrder()}
func allowed()bool{if blocked{return false};return true}
func SaveOrder(){}
`})
	g, err := Trace(roots, TraceOptions{HTTPMethod: "POST", URL: "/orders", Repo: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	f := g.Flow
	if f == nil || f.Partial {
		t.Fatal(f)
	}
	next := map[int]map[string]int{}
	for _, e := range f.Edges {
		if e.From < 1 || e.To < 1 || e.From > len(f.Nodes) || e.To > len(f.Nodes) {
			t.Fatal(e)
		}
		if next[e.From] == nil {
			next[e.From] = map[string]int{}
		}
		next[e.From][e.Label] = e.To
	}
	var validate, rule, rpc, save, publish int
	for _, n := range f.Nodes {
		if n.Line < 1 || n.Function >= len(g.Nodes) {
			t.Fatal(n)
		}
		switch {
		case n.Kind == "gRPC" && strings.Contains(n.Text, "demo.Catalog.Read"):
			rpc = n.ID
		case n.Text == "校验用户":
			validate = n.ID
		case n.Text == "保存订单":
			save = n.ID
		case n.Text == "发布事件":
			publish = n.ID
		case n.Kind == "判断" && strings.Contains(n.Text, "blocked"):
			rule = n.ID
		}
	}
	if validate*rpc*save*publish*rule == 0 {
		t.Fatal(f.Nodes)
	}
	if f.Nodes[next[validate]["否"]-1].Kind != "结束" {
		t.Fatal(next)
	}
	if next[rule]["否"] != save || next[rule]["是"] != publish || next[save][""] != publish {
		t.Fatal(f)
	}
	pos := next[validate]["是"]
	for _, want := range []int{rpc, rule} {
		for i := 0; pos != want && i < len(f.Nodes); i++ {
			pos = next[pos][""]
		}
		if pos != want {
			t.Fatal(f)
		}
	}
}

func TestFlowLoopAndShortCircuit(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"main.go": `package demo
func Process(){
 for _,item:=range items{
 if item.Score<limit || !item.Valid {continue}
 if done{break}
 SaveOrder()
 }
 PublishEvent()
}
`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	f := g.Flow
	seen := map[string]bool{}
	for _, e := range f.Edges {
		a, c := f.Nodes[e.From-1], f.Nodes[e.To-1]
		if a.Text == "保存订单" && c.Kind == "循环" {
			seen["cycle"] = true
		}
		if a.Kind == "跳转" && c.Text == "发布事件" {
			seen["break"] = true
		}
		if a.Text == "评分小于上限" && e.Label == "否" && c.Kind == "判断" {
			seen["short"] = true
		}
	}
	if len(seen) != 3 {
		t.Fatal(f, seen)
	}
}

func TestCorePreservesOutcomesAndFallback(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"main.go": `package demo
 import "log"
 func Process()string {
   log.Printf("start")
   if err:=ValidateRequest(req);err!=nil{log.Printf("invalid");return "bad request"}
   if !HasStock(){return "库存不足"}
   if err:=SaveOrder();err!=nil{RetrySave()}
   return "完成"
 }`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	f := g.Flow.CoreFlow()
	var visible, hidden []string
	seen := map[int]int{}
	for i, n := range f.Nodes {
		if n.ID != i+1 {
			t.Fatal(n)
		}
		visible = append(visible, n.Text)
		seen[n.SourceID]++
		for _, d := range n.Details {
			hidden = append(hidden, d.Text)
			seen[d.ID]++
		}
	}
	for _, n := range g.Flow.Nodes {
		if seen[n.ID] != 1 {
			t.Fatal(n, seen)
		}
	}
	for _, e := range f.Edges {
		if e.From < 1 || e.To < 1 || e.From > len(f.Nodes) || e.To > len(f.Nodes) {
			t.Fatal(e)
		}
	}
	for _, want := range []string{"库存不足", "完成", "上一步是否出错", "保存订单"} {
		if !strings.Contains(strings.Join(visible, ","), want) {
			t.Fatal(want, visible)
		}
	}
	for _, want := range []string{"记录日志", "校验请求", "bad request"} {
		if !strings.Contains(strings.Join(hidden, ","), want) || strings.Contains(strings.Join(visible, ","), want) {
			t.Fatal(want, visible, hidden)
		}
	}
}

func TestScopedTraceImportedHandler(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"mount.go": `package web
 import other "example.org/contract/v2"
 func mount(r Router){r.GET("/cross",other.External)}`})
	writeFixture(t, roots[1], map[string]string{"external.go": `package transport
 func External(){SaveOrder()}`})
	ws, err := Index(roots)
	if err != nil {
		t.Fatal(err)
	}
	api, err := ws.FindAPI("GET", "/cross", -1)
	if err != nil || api.Entry == nil {
		t.Fatal(api, err)
	}
	g, err := Trace(roots, TraceOptions{HTTPMethod: "GET", URL: "/cross", Repo: api.Repo, Root: -1, Depth: 16, Logic: true})
	if err != nil || g.Nodes[0].Name != "External" {
		t.Fatal(err, g.Nodes)
	}
}
