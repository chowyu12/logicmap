package analysis

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
)

func TestUpstreamIdentity(t *testing.T) {
	d := discoveryRules{ModulePrefix: "example.org/", TagPattern: "^build-([a-f0-9]+)$"}
	var row serviceCandidate
	if err := json.Unmarshal([]byte(`{"name":"public","namespace":"shop","cluster_ip":"10.1.2.3","ports":[{"port":80,"protocol":"TCP"}],"selector":{"role":"app","track":""},"module":"example.org/shop/web","workload":{"name":"web-v2","namespace":"shop","labels":{"role":"app","track":""},"replicas":1,"updated_replicas":1,"available_replicas":1,"images":["registry/site:build-1234abc"]}}`), &row); err != nil {
		t.Fatal(err)
	}
	addr := netip.MustParseAddrPort("10.1.2.3:80")
	u := d.bindUpstream(addr, []serviceCandidate{row})
	if u.Revision != "1234abc" || u.Module != row.Module || u.Service != "public" {
		t.Fatal(u)
	}
	for _, alter := range []func(*serviceCandidate){
		func(r *serviceCandidate) { r.ClusterIP = "10.1.2.4" },
		func(r *serviceCandidate) { r.Ports = nil },
		func(r *serviceCandidate) { r.Workload.Namespace = "other" },
		func(r *serviceCandidate) { r.Workload.Labels = map[string]string{"role": "app"} },
		func(r *serviceCandidate) { r.Workload.Updated = 0 },
		func(r *serviceCandidate) { r.Module = "example.org.other/shop/web" },
	} {
		copy := row
		alter(&copy)
		if got := d.bindUpstream(addr, []serviceCandidate{copy}); got.Issue == "" || got.Module != "" {
			t.Fatal(got)
		}
	}
	if got := d.bindUpstream(addr, []serviceCandidate{row, row}); got.Module != "" || got.Issue == "" {
		t.Fatal(got)
	}
}

func TestDeployedHTTPImplementation(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("GOMODCACHE", cache)
	const mod = "example.org/shop/web"
	const v = "v0.0.0-20260101120000-1234abcd1234"
	writeFixture(t, cache, map[string]string{
		"cache/download/" + mod + "/@v/" + v + ".info": `{"Version":"` + v + `","Origin":{"Hash":"1234abcd12345678901234567890123456789012"}}`,
		mod + "@" + v + "/go.mod":                      "module example.org/shop/web",
		mod + "@" + v + "/web.go": `package shop
 import "strings"
 type Reader interface{Read();Check()}
 type Live struct{}
 type Other struct{}
 func(*Other) Read(){}
 func(*Live) Check(){}
 func mount(r Router,x Reader){g:=r.Group("");g.POST("/actual",x.Read)}
 func(*Live) Read(){if len(codes)>0{lookup()}}
 func lookup(){parts:=[]string{"SELECT a.id","FROM orders a, items b","WHERE a.id=b.id"};db.GetAll(conn,strings.Join(parts," "))}
 `})
	run := &liveRun{profile: liveProfile{Discovery: &discoveryRules{}}}
	h := httpIndex{r: newResolver(TraceOptions{Depth: 12, live: run, routes: &routeSnapshot{}}), resolved: map[string]*HTTPResolution{}}
	u := UpstreamEvidence{Module: mod, Revision: "1234abc", Service: "public", Backend: "/actual"}
	result := h.upstreamRoute("POST", "/public", &u)
	if result.Handler != "(*Live).Read" || len(result.Queries) != 1 || strings.Join(result.Queries[0].Tables, ",") != "orders,items" || len(result.Queries[0].Rules) == 0 {
		t.Fatalf("%+v", result)
	}
	if h.upstreamRoute("GET", "/public", &u).Handler != "" {
		t.Fatal("method mismatch")
	}
}

func TestHTTPGuardBinding(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module example.org/shop", "main.go": `package shop
 import "net/http"
 func register(r Router){r.POST("/start",Start)}
 func Start(){if v,ok:=cfg["enabled"];ok&&v=="on"{url:=cfg["dest"];http.Get(url)}}
 `})
	o := TraceOptions{Logic: true, HTTPMethod: "POST", URL: "/start", Depth: 8, Root: -1}
	r := newResolver(o)
	ws, err := indexScope([]string{root}, r.collect, &o)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range r.dirs {
		r.load(u)
		for _, methods := range u.funcs {
			for _, m := range methods {
				if m.decl.Name.Name == "Start" {
					pos := m.decl.Body.List[0].End() - 2
					k, v := requestSwitch(m, pos, "dest")
					if k != "enabled" || v != "on" {
						t.Fatal(k, v)
					}
					if k, _ := requestSwitch(m, pos, "other"); k != "" {
						t.Fatal(k)
					}
					return
				}
			}
		}
	}
	t.Fatal(ws.APIs)
}
