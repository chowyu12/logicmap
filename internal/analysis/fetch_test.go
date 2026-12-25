package analysis

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFetchExactTraceModules(t *testing.T) {
	roots, o := traceFixture(t)
	const key = "example.org/contract/v2@v2.0.1"
	const mod = "module example.org/web\nrequire example.org/contract/v2 v2.0.1\n"
	writeFixture(t, roots[0], map[string]string{"go.mod": mod, "use.go": `package web
 import api "example.org/contract/v2"
 type Service struct { Reader api.CatalogClient }
 func Request(s *Service){
 g.Go(func(){s.Reader.Read(ctx,&api.ReadRequest{})})
 g.Go(func(){s.Reader.Read(ctx,&api.ReadRequest{})})
 g.Wait()
 }`})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 type Executor struct{}
 func New()*Executor{return &Executor{}}
 func (e *Executor) Read(){db.Query("select id from ledger");Send("/orders?private=data")}
 func Send(url string){client.Get(url)}
 func (e *Executor) Watch(){}
 `})
	proxy := t.TempDir()
	cache := t.TempDir()
	t.Setenv("GOMODCACHE", cache)
	// Go extracts dependency directories read-only.
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(cache, key), 0755) })
	t.Setenv("GOPROXY", (&url.URL{Scheme: "file", Path: filepath.ToSlash(proxy)}).String())
	t.Setenv("GONOPROXY", "none")
	t.Setenv("GONOSUMDB", "example.org")
	paths := []string{roots[0], roots[2]}
	o.Func = "Request"
	o.Logic = true
	g, err := Trace(paths, o)
	if err != nil || len(g.Downloads) != 0 || len(g.MissingModules) != 1 || g.MissingModules[0] != key {
		t.Fatalf("offline %v %+v", err, g.MissingModules)
	}
	attempted := 0
	g, err = traceWithDownloads(paths, o, func(ctx context.Context, k string) error { attempted++; return errors.New("offline") })
	if err != nil || attempted != 1 || g.Downloads[0].Error == "" || g.ServiceFlow == nil {
		t.Fatal("failure must retain client evidence")
	}
	const dep = "module example.org/contract/v2\nrequire google.golang.org/grpc v1.60.0\n"
	src, err := os.ReadFile(filepath.Join(roots[1], "generated.go"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"go.mod": dep, "catalog.pb.go": string(src)} {
		file, err := zw.Create(key + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = file.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(proxy, "example.org/contract/v2/@v"), map[string]string{
		"v2.0.1.info": `{"Version":"v2.0.1","Time":"2024-01-01T00:00:00Z"}`, "v2.0.1.mod": dep, "v2.0.1.zip": buf.String()})
	o.FetchDeps = true
	g, err = Trace(paths, o)
	if err != nil || len(g.Downloads) != 1 || g.Downloads[0].Error != "" || len(g.MissingModules) != 0 {
		t.Fatalf("fetch %v %+v %+v", err, g.Downloads, g.MissingModules)
	}
	hits := 0
	for _, n := range g.ServiceFlow.Nodes {
		if n.Kind != "下游处理" {
			continue
		}
		hits++
		if len(n.Accesses) != 2 || n.Accesses[0].Database == nil || n.Accesses[0].Database.Tables[0] != "ledger" || n.Accesses[1].Resource.Key != "/orders" {
			t.Fatalf("evidence %+v", n.Accesses)
		}
	}
	if hits != 2 {
		t.Fatalf("lost repeat calls %d", hits)
	}
	g, err = Trace(paths, o)
	if err != nil || len(g.Downloads) != 0 {
		t.Fatal("repeated download")
	}
	if data, err := os.ReadFile(filepath.Join(roots[0], "go.mod")); err != nil || string(data) != mod {
		t.Fatal("changed go.mod")
	}
	if _, err := os.Stat(filepath.Join(roots[0], "go.sum")); !os.IsNotExist(err) {
		t.Fatal("wrote go.sum")
	}
}

func TestRejectInvalidModuleKey(t *testing.T) {
	for _, key := range []string{"example.org/mod@latest", "../local@v1.0.0", "-json@v1.0.0", "example.org/a@v1.0.0 " + strings.Repeat("x", 10)} {
		if _, err := moduleDir(key); err == nil {
			t.Fatal(key)
		}
	}
}
