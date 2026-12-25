package analysis

import (
	"path/filepath"
	"testing"
)

// Source-only fixtures: different repository roots, import aliases, package names,
// and directory layouts. They are parsed without loading external modules.
func traceFixture(t *testing.T) ([]string, TraceOptions) {
	base := t.TempDir()
	app := filepath.Join(base, "entry")
	contract := filepath.Join(base, "contract")
	server := filepath.Join(base, "backend")
	writeFixture(t, app, map[string]string{
		".git/config": "", "go.mod": "module example.org/web",
		"start.go": `package web
import api "example.org/contract/v2"
type Reader interface{ Read() }
type wrapper struct{}
func build() Reader {return &wrapper{}}
func (*wrapper) Read(){client:=api.NewCatalogClient(nil);client.Read()}
type Container struct { R Reader }
type handler struct { deps *Container }
func Entry(c *Container)func(){return func(){h:=&handler{deps:c};h.run()}}
func (h *handler)run(){ h.deps.R.Read() }
func Stream(c api.CatalogClient){c.Watch()}
func Unknown(c api.OtherClient){c.Read()}
func Recursive(){ Recursive() }
func Direct(){ api.NewCatalogClient(nil).Read() }
func NoClient(x any){ x.Read() }
`})
	writeFixture(t, contract, map[string]string{
		".git": "gitdir: external", "go.mod": "module example.org/contract/v2",
		"generated.go": `package transport
import grpcLib "google.golang.org/grpc"
type CatalogClient interface{Read();Watch()}
type catalogClient struct{}
func NewCatalogClient(c any)CatalogClient{return &catalogClient{}}
func (*catalogClient)Read(){}
func (*catalogClient)Watch(){}
type CatalogServer interface{Read();Watch()}
type OtherClient interface{Read()}
type OtherServer interface{Read()}
var a=grpcLib.ServiceDesc{ServiceName:"demo.Catalog",HandlerType:(*CatalogServer)(nil),Methods:[]grpcLib.MethodDesc{{MethodName:"Read"}},Streams:[]grpcLib.StreamDesc{{StreamName:"Watch"}}}
var b=grpcLib.ServiceDesc{ServiceName:"demo.Other",HandlerType:(*OtherServer)(nil),Methods:[]grpcLib.MethodDesc{{MethodName:"Read"}}}
func RegisterCatalogServer(s any,impl CatalogServer){}
`})
	writeFixture(t, server, map[string]string{
		".git/config": "", "go.mod": "module example.org/worker",
		"run.go": `package worker
import "example.org/contract/v2"
import logic "example.org/worker/deep"
func start(){s:=logic.New();transport.RegisterCatalogServer(nil,s)}
`,
		"deep/impl.go": `package business
type Executor struct{}
func New()*Executor{return &Executor{}}
func (e *Executor) Read(){persist()}
func (e *Executor) Watch(){}
func persist(){}
type Unrelated struct{}
func (*Unrelated) Read(){}
`})
	return []string{app, contract, server}, TraceOptions{Root: -1, Func: "Entry", Depth: 16}
}
func TestTraceEvidence(t *testing.T) {
	roots, o := traceFixture(t)
	g, err := Trace(roots, o)
	if err != nil {
		t.Fatal(err)
	}
	var rpc, wrapper, downstream bool
	for _, e := range g.Edges {
		n := g.Nodes[e.To]
		if n.Name == "(*Unrelated).Read" {
			t.Fatal("linked unrelated method")
		}
		if e.Kind == "interface" {
			wrapper = e.Candidate && n.Name == "(*wrapper).Read"
		}
		if e.Kind == "grpc" {
			rpc = !e.Candidate && e.RPC == "demo.Catalog.Read" && e.Client != nil && e.Descriptor != nil && e.Registration != nil && n.Name == "(*Executor).Read" && n.Path == "deep/impl.go"
		}
		if n.Name == "persist" {
			downstream = true
		}
	}
	if !rpc || !wrapper || !downstream {
		t.Fatalf("incomplete trace: %+v", g)
	}
	for _, name := range []string{"Stream", "Direct"} {
		o.Func = name
		g, err = Trace(roots, o)
		if err != nil || len(g.Edges) == 0 || g.Edges[0].Kind != "grpc" {
			t.Fatalf("%s: %v %+v", name, err, g)
		}
	}
}
func TestTraceMissingAndAmbiguous(t *testing.T) {
	roots, o := traceFixture(t)
	for _, name := range []string{"Unknown", "NoClient"} {
		o.Func = name
		g, err := Trace(roots, o)
		if err != nil || len(g.Edges) != 0 || len(g.Gaps) == 0 {
			t.Fatalf("%s: %+v %v", name, g, err)
		}
	}
	o.Func = "Direct"
	g, err := Trace(roots[:2], o)
	if err != nil || len(g.Edges) != 0 || len(g.Gaps) != 1 {
		t.Fatal(g, err)
	}
	writeFixture(t, roots[2], map[string]string{"other.go": `package worker
import pb "example.org/contract/v2"
type second struct{}
func (*second) Read(){}
func (*second) Watch(){}
func alt(){pb.RegisterCatalogServer(nil,&second{})}`})
	g, err = Trace(roots, o)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, e := range g.Edges {
		if e.Kind == "grpc" && e.Candidate {
			count++
		}
	}
	if count != 2 {
		t.Fatal(g)
	}
	o.Func = "Read"
	if _, err := Trace(roots, o); err == nil {
		t.Fatal("ambiguous entry accepted")
	}
	o.Func = "Recursive"
	g, err = Trace(roots, o)
	if err != nil || len(g.Nodes) != 1 || len(g.Edges) != 1 || g.Truncated {
		t.Fatal(g, err)
	}
	o.Func = "Entry"
	o.Depth = 1
	g, err = Trace(roots, o)
	if err != nil || !g.Truncated {
		t.Fatal(g, err)
	}
}

func TestImportedGlobalClients(t *testing.T) {
	roots, o := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 import service "example.org/worker/adapter"
 func mount(r Router){r.POST("/transfer",Transfer);r.GET("/shadow",Shadow)}
 func Transfer(){service.Default.Fetch(); service.Writer.Save(); service.Other.Save()}
 func Shadow(){service:=struct{}{};service.Default.Fetch()}
 `})
	writeFixture(t, roots[2], map[string]string{"adapter/client.go": `package adapter
 import sdk "example.org/outside"
 type Reader interface{Fetch()}
 var Default Reader
 var _ Reader = (*reader)(nil)
 type reader struct{remote *sdk.Client}
 func(r *reader)Fetch(){r.remote.Read()}
 type wrong struct{}
 func(*wrong)Fetch(){}
 type writer struct{}
 func(*writer)Save(){}
 func makeWriter()*writer{return &writer{}}
 var Writer=makeWriter()
 type Saver interface{Save()}
 var Other Saver = &writer{}
 `})
	o.Func = "Transfer"
	g, err := Trace(roots, o)
	if err != nil || len(g.Edges) != 3 || len(g.Gaps) != 1 {
		t.Fatal(err, g)
	}
	for i, e := range g.Edges {
		want := []string{"(*reader).Fetch", "(*writer).Save", "(*writer).Save"}[i]
		if g.Nodes[e.To].Name != want || e.Candidate != (i != 1) {
			t.Fatal(e, g.Nodes)
		}
	}
	if gap := g.Gaps[0]; gap.Name != "Read" || gap.Reason != "工作区外 · example.org/outside.Client" {
		t.Fatal(gap)
	}
	o.Func = "(*reader).Fetch"
	report, err := Callers(roots, "", o)
	if err != nil || len(report.Matches) != 1 || report.Matches[0].Path != "/transfer" || !report.Matches[0].Candidate {
		t.Fatal(err, report)
	}
}
