package analysis

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRoutingSnapshot(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"front/.git/config": "", "front/go.mod": "module demo.org/front",
		"front/config/app-prod.yaml": "endpoint: https://api.example.org",
		"front/main.go": `package front
 import "net/http"
 func mount(r Router){r.POST("/begin",Begin)}
 func Begin(){http.Get(settings["endpoint"]+"/orders")}`,
	})
	for _, name := range []string{"east", "west"} {
		writeFixture(t, root, map[string]string{name + "/.git/config": "", name + "/go.mod": "module demo.org/" + name, name + "/server.go": `package app
 func mount(r Router){r.GET("/orders",Read)}
 func Read(){db.Query("SELECT id FROM ` + name + `")}`})
	}
	base := `environment: prod
routes:
 - {host: api.example.org, method: POST, path: /orders, service: west}
 - {host: api.example.org, method: GET, path: /orders, service: east, hits: 9}
 - {host: other.example.org, method: GET, path: /orders, service: west}
`
	for _, tc := range []struct{ extra, want, status string }{
		{"", "east", "网关已观测"},
		{" - {host: api.example.org, method: GET, path: /orders, service: west}", "", "网关多目标"},
		{"sources:\n - {module: demo.org/front, configurations: {endpoint: https://other.example.org}}", "west", "网关路由"},
		{"sources:\n - {module: demo.org/front, configurations: {endpoint: https://unknown.example.org}}", "", "仅其他主机命中"},
		{"sources:\n - {module: demo.org/front, configurations: {endpoint: 'https://user:secret@api.example.org'}}", "", "基址不可用"},
	} {
		writeFixture(t, root, map[string]string{"snapshot.yaml": base + tc.extra})
		g, err := Trace([]string{root}, TraceOptions{HTTPMethod: "POST", URL: "/begin", Repo: -1, Root: -1, Depth: 12, HTTPConfig: filepath.Join(root, "snapshot.yaml")})
		if err != nil {
			t.Fatal(err)
		}
		var h *HTTPResolution
		for _, n := range g.Flow.Nodes {
			if n.Resource != nil {
				h = n.Resource.HTTP
			}
		}
		if h == nil || h.Route == nil || h.Service != tc.want || h.Route.Status != tc.status || strings.Contains(h.Note, "secret") {
			t.Fatalf("%v %+v", tc, h)
		}
		if tc.want == "" && len(h.Queries) > 0 || tc.want != "" && (len(h.Queries) != 1 || h.Queries[0].Tables[0] != tc.want) {
			t.Fatal(h)
		}
	}
}
func TestDeploymentRequiresSameWireMethod(t *testing.T) {
	r := newResolver(TraceOptions{routes: &routeSnapshot{Deployments: map[string]string{"example.org/api": "v1.2.0"}}})
	client := named{&unit{cacheKey: "example.org/api@v1.0.0"}, "Client"}
	svc := service{wire: "catalog.Stock", methods: map[string]string{"Read": "Read"}}
	server := named{&unit{cacheKey: "example.org/api@v1.2.0"}, "Client"}
	r.services[server] = service{wire: "other.Stock", methods: svc.methods}
	if _, _, ok := r.deployedServer(client, svc, "Read"); ok {
		t.Fatal("crossed service boundary")
	}
	impl := svc
	impl.loc.Line = 9
	r.services[server] = impl
	if got, note, ok := r.deployedServer(client, svc, "Read"); !ok || got.loc.Line != 9 || !strings.Contains(note, "v1.0.0") {
		t.Fatal(note)
	}
}
