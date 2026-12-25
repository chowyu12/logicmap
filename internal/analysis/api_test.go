package analysis

import (
	"path/filepath"
	"testing"
)

func TestHTTPThroughGRPC(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{
		"mount.go": `package web
import h "net/http"
func mount(router Router, deps *Container) {
 router.Attach([]Endpoint{
 {Method:h.MethodPost, Path:"/read", Handler:Entry(deps)},
 }, WithPrefix("/v2"))
}`,
		"service.api": "type Query {\n ID string `json:\"id,optional\"` // item key\n}\n" +
			`type Result {
 Count int
 }
 @server(
 prefix: v2
 group: items
 )
 service inventory {
 @doc "Read item"
 @handler Entry
 post /read (Query) returns (Result)
 }`})
	graph, err := Trace(roots, TraceOptions{HTTPMethod: "POST", URL: "/v2/read", Repo: -1, Root: -1, Depth: 16})
	if err != nil {
		t.Fatal(err)
	}
	a := graph.API
	if a == nil || a.Entry.Name != "Entry" || a.Definition == nil || a.Registration.Line != 5 || a.Group != "items" || a.Description != "Read item" || len(a.RequestFields) != 1 || a.RequestFields[0].Name != "id" || len(a.ResponseFields) != 1 {
		t.Fatalf("%+v", a)
	}
	for _, e := range graph.Edges {
		if e.RPC == "demo.Catalog.Read" && graph.Nodes[e.To].Name == "(*Executor).Read" && e.Registration != nil {
			return
		}
	}
	t.Fatal("HTTP entry did not reach registered service")
}

func TestHTTPPatterns(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module example.org/service",
		"http.go": `package svc
 import "net/http"
 import other "example.org/service/api"
 type handler struct{}
 func (*handler) Read(){}
 func mount(h *handler,router Router,prefix string){
 http.HandleFunc("GET /orders/{id}",h.Read)
 http.Handle("/ready",http.HandlerFunc(other.Status))
 g:=router.Group("/api")
 v:=g.Group("/v2")
 v.POST("/orders",auth,other.Create)
 v.GET("/orders",h.Read)
 c:=makeHandler()
 router.PUT("/orders",c.Read)
 dyn:=router.Group(prefix)
 dyn.GET("/hidden",h.Read)
 router.Add([]Route{{Method:http.MethodGet,Path:"/unknown",Handler:h.Read}}, WithPrefix(prefix))
 }
 `,
		"ctor.go":     "package svc;func makeHandler()*handler{return &handler{}}",
		"api/impl.go": "package api;func Status(){};func Create(){}",
		"draft.api":   "service web {\n@handler Create\npost /future\n}",
	})
	ws, err := Index([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.APIs) != 6 {
		t.Fatal(ws.APIs)
	}
	for _, tc := range [][3]string{{"GET", "/orders/{id}", "(*handler).Read"}, {"ANY", "/ready", "Status"}, {"POST", "/api/v2/orders", "Create"}, {"GET", "/api/v2/orders", "(*handler).Read"}, {"PUT", "/orders", "(*handler).Read"}} {
		a, err := ws.FindAPI(tc[0], tc[1], -1)
		if err != nil || a.Entry == nil || a.Entry.Name != tc[2] {
			t.Fatal(tc, a, err)
		}
	}
	if _, err := Trace([]string{root}, TraceOptions{HTTPMethod: "POST", URL: "/future", Depth: 3, Repo: -1}); err == nil {
		t.Fatal("traced declaration-only handler")
	}
}
func TestAPICollision(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"a", "b"} {
		writeFixture(t, filepath.Join(root, dir), map[string]string{".git/config": "", "route.go": `package api
 func init(){http.HandleFunc("GET /status",Serve)}
 func Serve(){}`})
	}
	ws, err := Index([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ws.FindAPI("GET", "/status", -1); err == nil {
		t.Fatal("ambiguous route")
	}
	a, err := ws.FindAPI("GET", "/status", 1)
	if err != nil || a.Entry.Path != "b/route.go" {
		t.Fatal(a, err)
	}
}
