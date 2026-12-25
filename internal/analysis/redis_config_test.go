package analysis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguredRedis(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{
		"routes.go": `package web
 import "os"
 func mount(r Router){r.GET("/direct",Direct);r.GET("/local",Local)}
 func Local(){redis.Get(ctx,os.Getenv("CACHE_KEY"))}
 `,
		".env.test":   "CACHE_KEY=local:1\n",
		"config.yaml": "jobs:\n  key: unrelated:wrong\n",
	})
	writeFixture(t, roots[2], map[string]string{
		"deep/impl.go": `package business
 type Executor struct{Options map[string]string}
 func New()*Executor{return &Executor{Options:center.GetConfig("orders")}}
 func(e *Executor)Read(){
 k:=e.Options["jobs.key"]
 redis.Get(ctx,k)
 redis.Set(ctx,e.prefix()+":"+req.ID,value,0)
 redis.HGetAll(ctx,e.Options["other.key"])
 }
 func(e *Executor)prefix()string{
 v,ok:=e.Options["jobs.prefix"]
 if !ok{v="fallback"}
 return v
 }`,
		"etc/app_test.yaml":   "jobs:\n  key: 'jobs:1'\npassword: unused-secret\n",
		"etc/app_prod.yaml":   "jobs.key: 'jobs:2'\n",
		"etc/base.properties": "other.key=common:jobs\n",
	})
	query := func(target RedisTarget, n int) CallerReport {
		t.Helper()
		g, err := RedisCallers(roots, target)
		if err != nil || len(g.Matches) != n {
			t.Fatalf("%+v err=%v matches=%+v issues=%+v", target, err, g.Matches, g.RedisIssues)
		}
		raw, _ := json.Marshal(g)
		if strings.Contains(string(raw), "unused-secret") {
			t.Fatal("unrelated value leaked")
		}
		return g
	}
	query(RedisTarget{Key: "unrelated:wrong", Env: "test"}, 0)
	query(RedisTarget{Key: "local:1", Env: "test"}, 1)
	query(RedisTarget{Key: "common:jobs", Env: "test"}, 1)
	query(RedisTarget{Key: "jobs:2", Env: "test"}, 0)
	query(RedisTarget{Key: "jobs:2", Env: "prod"}, 1)
	g := query(RedisTarget{ConfigKey: "jobs.key", Env: "test"}, 1)
	a := g.Matches[0].Redis
	if a.Candidate || a.Key != "jobs:1" || a.Configs[0].Namespace != "orders" || !strings.Contains(a.Evidence, "app_test.yaml") {
		t.Fatal(a)
	}
	g = query(RedisTarget{ConfigKey: "jobs.key"}, 1)
	if g.UnknownKeys != 1 || !strings.Contains(g.Matches[0].Redis.Evidence, "冲突") {
		t.Fatal(g)
	}
	dir := t.TempDir()
	writeFixture(t, dir, map[string]string{"snap.json": `{"sources":[
 {"module":"example.org/worker","namespace":"orders","env":"test","configurations":{"jobs.prefix":"batch","jobs.key":"online:1"}},
 {"module":"example.org/web","namespace":"orders","env":"test","configurations":{"jobs.prefix":"wrong"}},
 {"module":"example.org/worker","namespace":"other","env":"test","configurations":{"jobs.prefix":"other"}}]}`,
		"masked.json": `{"namespaceName":"orders","configurations":{"jobs.prefix":"***","secret":"unused-secret"}}`})
	file := filepath.Join(dir, "snap.json")
	g = query(RedisTarget{Key: "batch:42", Env: "test", Source: file}, 1)
	if !g.Matches[0].Redis.Candidate || g.Matches[0].Redis.Key != "batch:{…}" {
		t.Fatal(g)
	}
	query(RedisTarget{Key: "online:1", Env: "test", Source: file}, 1)
	query(RedisTarget{Key: "fallback:42", Env: "test", Source: file}, 0)
	query(RedisTarget{Key: "fallback:42", Source: filepath.Join(dir, "masked.json")}, 0)
}

func TestConfigEndpoint(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/other", 302)
			return
		}
		if r.URL.Path != "/snapshot" || r.Method != "GET" {
			t.Error(r.URL.Path)
		}
		w.Write([]byte(`{"namespace":"blue","env":"test","list":[{"key":"cache","value":"a:b"}]}`))
	}))
	defer server.Close()
	saved := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = saved }()
	docs, err := readConfigSource(server.URL + "/snapshot")
	if err != nil || len(docs) != 1 || docs[0].values["cache"] != "a:b" {
		t.Fatal(err)
	}
	for _, addr := range []string{server.URL + "/redirect", "http://example.org", "https://user:pass@example.org"} {
		if _, err := readConfigSource(addr); err == nil {
			t.Fatal(addr)
		}
	}
}
