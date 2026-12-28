package analysis

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestApolloDiscoveryFromStartup(t *testing.T) {
	src := &source{set: token.NewFileSet(), imports: map[string]string{"flags": "flag"}}
	var err error
	src.tree, err = parser.ParseFile(src.set, "main.go", `package main
 var ignored=flags.String("other","etc/other.yml","")
 var settings=flags.String("path","./etc/app_stage.yml","")
 func main(){cfg.MustLoad(*settings,&conf)}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	call := src.tree.Decls[2].(*ast.FuncDecl).Body.List[0].(*ast.ExprStmt).X.(*ast.CallExpr)
	rule := &shardRule{startupFile: apolloStartupFile(src, call.Args[0]), namespace: "routing", prefix: "zone.", idField: "id", tableField: "table"}
	if rule.startupFile != "etc/app_stage.yml" {
		t.Fatal(rule.startupFile)
	}
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.URL.Path != "/configs/shop/blue/routing" || !strings.HasPrefix(r.Header.Get("Authorization"), "Apollo shop:") {
			t.Error("consumer scope or signature missing")
		}
		json.NewEncoder(w).Encode(map[string]any{"appId": "shop", "cluster": "blue", "namespaceName": "routing", "releaseKey": "hidden", "configurations": map[string]string{"zone.a": `{"id":5,"table":"orders_5"}`}})
	}))
	defer server.Close()
	docs, err := decodeConfig(strings.NewReader("Name: shop\nApollo:\n  AppID: ignored\n  Ip: "+server.URL+"\n  Namespace: other, routing\n  Cluster: blue\n  Secret: hidden\n"), rule.startupFile, ".yml")
	if err != nil {
		t.Fatal(err)
	}
	docs[0].env = "stage"
	docs = append(docs, configDoc{source: "etc/app_prod.yml", env: "prod", values: map[string]string{"Name": "shop", "Apollo.IP": "http://config.internal.svc.cluster.local", "Apollo.Cluster": "blue", "Apollo.Namespace": "routing"}})
	var o = TraceOptions{ShardProfile: "auto"}
	if err := o.initShards(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		result := o.shards.auto.resolve(rule, docs)
		if !result.published || rule.table(result.rows, "5") != "orders_5" || strings.Contains(strings.Join(result.notes, " "), "hidden") {
			t.Fatal(result.notes)
		}
	}
	if hits.Load() != 1 {
		t.Fatal("expected one lookup")
	}
	o.shards.auto.env = "prod"
	result := o.shards.auto.resolve(rule, docs)
	if result.published || !strings.Contains(strings.Join(result.notes, " "), "集群内部") {
		t.Fatal(result.notes)
	}
}
func TestApolloAutoStopsOnAmbiguity(t *testing.T) {
	d := &apolloDiscovery{cache: map[apolloTarget]shardResult{}}
	rule := &shardRule{namespace: "routing", prefix: "zone."}
	doc := configDoc{values: map[string]string{"APP_ID": "billing", "APOLLO_CLUSTER": "blue", "APOLLO_NAMESPACE": "other", "APOLLO_META": "https://config.example.org"}}
	for _, docs := range [][]configDoc{{doc}, {doc, doc}, nil} {
		out := d.resolve(rule, docs)
		if !strings.Contains(strings.Join(out.notes, " "), "未发送请求") || len(d.cache) != 0 {
			t.Fatal(out.notes)
		}
	}
	doc.values["APOLLO_NAMESPACE"] = "routing"
	doc.values["APOLLO_META"] = "https://config.example.org?token=hidden"
	if notes := strings.Join(d.resolve(rule, []configDoc{doc}).notes, " "); strings.Contains(notes, "hidden") || len(d.cache) > 0 {
		t.Fatal(notes)
	}
}
