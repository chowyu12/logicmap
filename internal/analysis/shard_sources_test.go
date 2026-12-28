package analysis

import (
	"strings"
	"testing"
)

func TestShardDiagnosticsPublicSources(t *testing.T) {
	ns := testProvider(t, `{"data":{"app_id":"shop","env":"PRD","cluster":"blue","rows":[{"name":"routing","is_public":true}]}}`)
	usage := testProvider(t, `{"data":{"rows":[
 {"env":"PRD","cluster":"blue","app_id":"shared","namespace":"routing","key":"part.a","value":"private"},
 {"env":"prd","cluster":"blue","app_id":"shared","namespace":"routing","key":"part.a"},
 {"env":"test","cluster":"blue","app_id":"testApp","namespace":"routing","key":"part.b"},
 {"env":"prd","cluster":"green","app_id":"greenApp","namespace":"routing","key":"part.c"},
 {"env":"prd","cluster":"blue","app_id":"otherApp","namespace":"other","key":"part.a"}
 ]}}`)
	scope := shardScope{"shop", "prd", "blue", "routing", "part."}
	for _, tc := range []struct{ data, want string }{
		{`{"data":{"rows":[]}}`, "当前应用下无匹配项"},
		{`{"data":{"rows":[{"key":"part.a","value":"private"}]}}`, "前缀匹配 1 条"},
		{`{"data":{"rows":[{"key":"part.a","value":"{\"id\":4,\"table\":\"not_authoritative\"}"}]}}`, "前缀匹配 1 条"},
	} {
		q := testProvider(t, tc.data)
		res := scope.lookup(liveProfile{Shards: &q, ShardUsage: &usage, ShardNamespaces: &ns, PublicValuesHidden: true})
		notes := strings.Join(res.notes, " ")
		if len(res.rows) != 0 || !strings.Contains(notes, tc.want) || !strings.Contains(notes, "shared（1 个键）") || !strings.Contains(notes, "公共来源候选 · shared → shop") || !strings.Contains(notes, "隐藏公共配置值") || strings.Contains(notes, "private") || strings.Contains(notes, "App") {
			t.Fatal(notes)
		}
	}
}
func TestShardScopeAndPrivateConfig(t *testing.T) {
	scope := shardScope{"shop", "prd", "blue", "routing", "part."}
	for _, env := range []string{"test", "prd"} {
		q := testProvider(t, `{"data":{"env":"`+env+`","cluster":"blue","namespace":"routing","app_id":"shop","rows":[{"key":"part.a","value":"{\"id\":4,\"table\":\"east\"}"}]}}`)
		r := scope.lookup(liveProfile{Shards: &q})
		if env == "test" && (len(r.rows) > 0 || !strings.Contains(strings.Join(r.notes, " "), "范围与请求不符")) || env == "prd" && len(r.rows) != 1 {
			t.Fatal(r.notes)
		}
	}
}

func TestShardLocalEvidence(t *testing.T) {
	sourceFile := &source{unit: &unit{repo: 0}, path: "logic/read.go"}
	cfg := &redisConfigs{repos: []Repository{{Modules: []Module{{Path: ".", Name: "example.org/shop"}}}}, local: map[configScope][]configDoc{}}
	app := configDoc{env: "prod", source: "config/app_prod.yaml", values: map[string]string{"Name": "orders", "Apollo.Cluster": "east", "Apollo.Namespace": "other, routing"}}
	snapshot := configDoc{env: "prod", app: "orders", cluster: "east", namespace: "routing", values: map[string]string{"part.a": `{"id":1,"table":"orders_a"}`}}
	unrelated := snapshot
	unrelated.env = "test"
	unrelated.values = map[string]string{"part.a": `{"id":1,"table":"wrong"}`}
	cfg.local[cfg.scope(sourceFile)] = []configDoc{app, snapshot, unrelated}
	s := &shardRule{namespace: "routing", prefix: "part.", idField: "id", tableField: "table"}
	query := testProvider(t, `{"data":{"rows":[]}}`)
	l := shardLookup{profile: liveProfile{Discovery: &discoveryRules{AppKeys: []string{"Name"}}, Shards: &query, Environment: "prod", ShardCluster: "east"}, cache: map[shardScope]shardResult{}}
	hit := l.resolve(s, cfg, sourceFile)
	if len(hit.local) != 1 || s.table(hit.local, "1") != "orders_a" || len(hit.rows) > 0 || !strings.Contains(strings.Join(hit.notes, " "), "本地订阅包含 routing") {
		t.Fatal(hit.notes)
	}
	l.profile.ShardCluster = "west"
	hit = l.resolve(s, cfg, sourceFile)
	if len(hit.local) != 0 || len(l.cache) != 1 || !strings.Contains(strings.Join(hit.notes, " "), "不一致") {
		t.Fatal(hit.notes)
	}
}

func TestClientSnapshotScope(t *testing.T) {
	f := &source{unit: &unit{repo: 0}, path: "reader.go"}
	cfg := &redisConfigs{repos: []Repository{{Modules: []Module{{Path: ".", Name: "example.org/shop"}}}}, local: map[configScope][]configDoc{}}
	cfg.local[cfg.scope(f)] = []configDoc{{env: "prod", source: "app.yaml", values: map[string]string{"Name": "shop"}}}
	docs, err := decodeConfig(strings.NewReader(`{"sources":[
 {"appId":"shop","namespaceName":"orders","cluster":"main","configurations":{"route.a":"{\"id\":3,\"table\":\"orders_a\"}"}},
 {"appId":"shared","namespaceName":"orders","cluster":"main","configurations":{"route.a":"{\"id\":3,\"table\":\"wrong_owner\"}"}},
 {"appId":"shop","namespaceName":"orders","cluster":"main","env":"dev","configurations":{"route.a":"{\"id\":3,\"table\":\"wrong_environment\"}"}}
 ]}`), "client", ".json")
	if err != nil {
		t.Fatal(err)
	}
	q := testProvider(t, `{"data":{"rows":[]}}`)
	l := shardLookup{docs: docs, profile: liveProfile{Discovery: &discoveryRules{AppKeys: []string{"Name"}}, Shards: &q, Environment: "prod", ShardCluster: "main"}, cache: map[shardScope]shardResult{}}
	rule := &shardRule{prefix: "route.", namespace: "orders", idField: "id", tableField: "table"}
	res := l.resolve(rule, cfg, f)
	if len(res.local) != 1 || len(res.rows) != 0 || rule.table(res.local, "3") != "orders_a" || !strings.Contains(strings.Join(res.notes, " "), "未标环境") {
		t.Fatal(res.notes)
	}
}
