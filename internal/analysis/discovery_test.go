package analysis

import (
	"strings"
	"testing"
)

func TestDiscoveryIdentity(t *testing.T) {
	d := discoveryRules{ModulePrefix: "example.org/", Workload: "prod-{{module}}", TagPattern: "^build-([a-f0-9]+)$", AppKeys: []string{"app.id"}, Apollo: liveQuery{Command: []string{"/bin/read", "{{app}}"}}}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	rows := []workload{
		{Name: "canary-stock", Images: []string{"host/stock:build-aaaaaaa"}},
		{Name: "prod-stock", Namespace: "sales", Images: []string{"host/sidecar:2", "host/stock:build-1234abc"}, Replicas: 1, Updated: 1, Available: 1},
	}
	s, err := d.bind("example.org/order/stock/v2", rows)
	if err != nil || s.Namespace != "sales" || s.Image != "host/stock" {
		t.Fatal(s, err)
	}
	if rev, err := s.revision(rows); err != nil || rev != "1234abc" {
		t.Fatal(rev, err)
	}
	if _, err = d.bind("example.org/order/stock", append(rows, rows[1])); err == nil {
		t.Fatal("ambiguous deployment")
	}
	if _, err = d.bind("example.org/order/stock", rows[:1]); err == nil {
		t.Fatal("canary substituted")
	}
	docs := []configDoc{{values: map[string]string{"app.id": "generic"}}, {env: "prod", source: "config.yaml", values: map[string]string{"app.id": "sales.stock"}}}
	if app, _ := appIdentity(docs, d.AppKeys, "prod"); app != "sales.stock" {
		t.Fatal(app)
	}
	docs = append(docs, configDoc{env: "prod", values: map[string]string{"app.id": "other"}})
	if app, _ := appIdentity(docs, d.AppKeys, "prod"); app != "" {
		t.Fatal("conflicting identity")
	}
	if app, _ := appIdentity([]configDoc{{values: map[string]string{"app.id": "bad --flag"}}}, d.AppKeys, "prod"); app != "" {
		t.Fatal("invalid identifier")
	}
}

func TestAutomaticLiveTrace(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeFixture(t, a, map[string]string{
		".git/config": "", "go.mod": "module example.org/shop",
		"etc/app_prod.yaml": "identity: &id shop.api\napp:\n  id: *id\n",
		"front.go": `package front
 import "net/http"
 func mount(r Router){r.POST("/begin",Begin)}
 func Begin(){http.Get(config["ledger.base"]+"/read")}`})
	writeFixture(t, b, map[string]string{
		"ledger/.git/config": "", "ledger/go.mod": "module example.org/ledger",
		"ledger/server.go": `package ledger
 func mount(r Router){r.GET("/read",Read)}
 func Read(){db.Query("select id from orders")}`})
	d := &discoveryRules{ModulePrefix: "example.org/", Workload: "prod-{{module}}", TagPattern: "^build-([a-f0-9]+)$", AppKeys: []string{"app.id"}, Apollo: testProvider(t, `{"data":{"rows":[{"release_id":1,"configurations":{"ledger.base":"https://{{app}}.test","other":"private"}}]}}`)}
	p := liveProfile{Environment: "prod", Hours: 1, Discovery: d, Kubernetes: testProvider(t, `{"data":{"rows":[{"name":"prod-{{modules}}","replicas":1,"updated_replicas":1,"available_replicas":1,"images":["host/shop:build-1234abc"]}]}}`), Gateway: testProvider(t, `{"data":{"rows":[{"host":"shop.api.test","method":"GET","path":"/read","service":"ledger","hits":"6"}]}}`)}
	run := &liveRun{profile: p, summary: &LiveSummary{Mappings: map[string]*ServiceMapping{}, Releases: map[string]string{}}, snapshot: &routeSnapshot{Environment: "prod", Deployments: map[string]string{}}}
	g, err := traceLocal([]string{a, b}, TraceOptions{live: run, Logic: true, HTTPMethod: "POST", URL: "/begin", Depth: 12, Repo: -1, Root: -1})
	if err != nil {
		t.Fatal(err)
	}
	m := g.Live.Mappings["example.org/shop"]
	if m == nil || m.Application != "shop.api" || m.Issue != "" || !strings.Contains(m.Source, "etc/app_prod.yaml") || len(m.Keys) != 1 || g.Live.Routes != 1 {
		t.Fatal(m, g.Live)
	}
	if g.ServiceFlow != nil {
		for _, n := range g.ServiceFlow.Nodes {
			if n.HTTP != nil && n.HTTP.Route.Hits == 6 && len(n.Accesses) == 1 {
				return
			}
		}
	}
	t.Fatal("missing HTTP route")
}
