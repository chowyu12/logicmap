package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCachedRPC(t *testing.T) {
	roots, o := traceFixture(t)
	base := t.TempDir()
	t.Setenv("GOMODCACHE", base)
	const dep = "example.org/contract/v2"
	const mod = "module example.org/web\nrequire " + dep + " v2.0.1\n"
	cache := filepath.Join(base, dep+"@v2.0.1")
	if err := os.MkdirAll(filepath.Dir(cache), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(roots[1], cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cache, "generated.go"), filepath.Join(cache, "service_grpc.pb.go")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, cache, map[string]string{"helper.go": "package transport; func Prepare(){}", "go.mod": "module " + dep + "\nrequire google.golang.org/grpc v1.60.0\n"})
	writeFixture(t, roots[0], map[string]string{"go.mod": mod, "mount.go": `package web
 import pb "example.org/contract/v2"
 func Show(){pb.Prepare();Direct()}
 func mount(r Router){r.GET("/catalog",Show)}`})
	paths := []string{roots[0], roots[2]}
	o.Func = ""
	o.HTTPMethod = "GET"
	o.URL = "/catalog"
	o.Repo = -1
	o.CacheSource = true
	g, err := Trace(paths, o)
	if err != nil || len(g.Roots) != 3 || len(g.CacheSource) == 0 {
		t.Fatal(err, g)
	}
	var matched bool
	for _, e := range g.Edges {
		if e.RPC == "demo.Catalog.Read" && e.Client != nil && e.Client.Root == 2 && e.Registration != nil {
			matched = true
		}
	}
	if !matched {
		t.Fatal(g)
	}
	result, err := Callers(paths, "demo.Catalog.Read", TraceOptions{Root: -1})
	if err != nil || len(result.Matches) != 1 {
		t.Fatal(err, result)
	}
	o.CacheSource = false
	g, err = Trace(paths, o)
	if err != nil || len(g.CacheSource) != 0 {
		t.Fatal(err, g)
	}
	for _, s := range []string{strings.ReplaceAll(mod, "v2.0.1", "v2.0.2"), mod + "replace " + dep + " => ../local\n"} {
		writeFixture(t, roots[0], map[string]string{"go.mod": s})
		g, err = Trace(paths, o)
		if err != nil || len(g.Roots) != 2 {
			t.Fatal(err, g)
		}
	}
	writeFixture(t, roots[0], map[string]string{"go.mod": mod})
	writeFixture(t, roots[1], map[string]string{"helper.go": "package transport; func Prepare(){}", "go.mod": "module " + dep, "contract.go": "package transport"})
	g, err = Trace(roots, o)
	if err != nil || len(g.Roots) != 3 {
		t.Fatal(err, g)
	}
}

func TestCacheVersionPerCaller(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	t.Setenv("GOMODCACHE", cache)
	for _, v := range []string{"v1.0.0", "v1.1.0"} {
		writeFixture(t, filepath.Join(cache, "example.org/rpc@"+v), map[string]string{
			"go.mod": "module example.org/rpc\nrequire google.golang.org/grpc v1.60.0\n",
			"rpc.pb.go": `package rpc
 import "google.golang.org/grpc"
 var desc=grpc.ServiceDesc{}
 func Work(){}`})
	}
	for i, v := range []string{"v1.0.0", "v1.1.0", "v1.2.0"} {
		id := string(rune('A' + i))
		writeFixture(t, filepath.Join(root, id), map[string]string{
			"go.mod":  "module example.org/" + id + "\nrequire example.org/rpc " + v + "\n",
			"main.go": "package app\nimport \"example.org/rpc\"\nfunc Entry" + id + "(){rpc.Work()}",
		})
	}
	for i, v := range []string{"v1.0.0", "v1.1.0", "v1.2.0"} {
		g, err := Trace([]string{root}, TraceOptions{Root: -1, Depth: 4, Func: "Entry" + string(rune('A'+i))})
		if err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			if len(g.Nodes) != 1 {
				t.Fatal(g)
			}
			continue
		}
		if len(g.Nodes) != 2 || !strings.HasSuffix(g.Roots[g.Nodes[1].Root], "@"+v) {
			t.Fatal(g)
		}
	}
}

func TestTransitiveVersionSelection(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("GOMODCACHE", cache)
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module test.org/gateway\nrequire test.org/middle v1.0.1\nrequire test.org/ledger v1.1.0\n",
		"entry.go": `package gateway
 import "test.org/middle"
 import "test.org/ledger"
 func Entry(){middle.Forward()}
 func Other(){ledger.Read()}`})
	makeDep := func(dir, body, require string) {
		writeFixture(t, filepath.Join(cache, "test.org/"+dir), map[string]string{
			"go.mod":       "module test.org/" + strings.Split(dir, "@")[0] + "\nrequire google.golang.org/grpc v1.60.0\n" + require,
			"client.pb.go": body + "\n// ServiceDesc\n"})
	}
	middle := func(extra string) {
		makeDep("middle@v1.0.1", "package middle; import \"test.org/ledger\"; func Forward(){ledger.Read()}", "require test.org/ledger v1.0.0\n"+extra)
	}
	middle("")
	makeDep("ledger@v1.1.0", "package ledger; func Read(){}", "")
	trace := func() CallGraph {
		t.Helper()
		g, err := Trace([]string{root}, TraceOptions{Root: -1, Func: "Entry", Logic: true, Depth: 8})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	if g := trace(); len(g.Nodes) != 3 || !g.Edges[1].Candidate || !strings.Contains(g.Edges[1].VersionNote, "v1.0.0") {
		t.Fatalf("unlabelled alternative: %+v", g.Edges)
	}
	makeDep("ledger@v1.0.0", "package ledger; func Read(){}", "")
	if g := trace(); len(g.Nodes) != 3 || !strings.HasSuffix(g.Roots[g.Nodes[2].Root], "ledger@v1.0.0") || g.Edges[1].Candidate {
		t.Fatalf("wrong version: %+v", g.Edges)
	}
	middle("replace test.org/ledger => ../local\n")
	if g := trace(); len(g.Nodes) != 2 {
		t.Fatal("bypassed replace", g.Edges)
	}
}
