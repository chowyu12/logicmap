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
