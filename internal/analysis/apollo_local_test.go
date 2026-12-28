package analysis

import (
	"strings"
	"testing"
)

func TestLocalApolloOnly(t *testing.T) {
	docs := []configDoc{
		{env: "test", source: "etc/app_test.yaml", values: map[string]string{"Name": "shop", "Apollo.IP": "https://other.example.org"}},
		{env: "prd", source: "etc/app_prd.yaml", values: map[string]string{"Name": "shop", "Apollo.IP": "https://config.example.org/private?token=hidden", "Apollo.Secret": "hidden", "Apollo.Namespace": "orders,routes", "Apollo.Cluster": "hidden"}},
	}
	o := TraceOptions{ShardProfile: "config:prd"}
	if err := o.initShards(); err != nil {
		t.Fatal(err)
	}
	if !o.shards.configOnly || o.shards.auto != nil {
		t.Fatal("unexpected remote lookup")
	}
	res := localApolloInfo(docs, &shardRule{namespace: "routes"}, o.shards.configEnv)
	text := strings.Join(res.notes, " ")
	if !strings.Contains(text, "app_prd.yaml · 应用 shop · 地址 https://config.example.org · 已订阅 routes") || strings.Contains(text, "hidden") || strings.Contains(text, "private") || strings.Contains(text, "other") || res.published {
		t.Fatal(text)
	}
	for _, opt := range []TraceOptions{{FetchDeps: true}, {LiveProfile: "default"}, {ShardConfig: "file"}} {
		opt.ShardProfile = "config:"
		if opt.initShards() == nil {
			t.Fatal("expected offline mode conflict")
		}
	}
}

func TestFlowSubscriptionFollowsSelectedFile(t *testing.T) {
	rule := &shardRule{startupFile: "etc/app_local.yaml", namespace: "eu"}
	docs := []configDoc{
		{env: "local", source: rule.startupFile, values: map[string]string{"Name": "demo", "Apollo.Namespace": "eu"}},
		{env: "stage", source: "etc/app_stage.yaml", values: map[string]string{"Name": "billing", "Apollo.Namespace": "common, eu"}},
	}
	if got := shardOrigin(docs, rule, ""); got != "demo · etc/app_local.yaml" {
		t.Fatal(got)
	}
	if got := shardOrigin(docs, rule, "stage"); got != "billing · etc/app_stage.yaml" {
		t.Fatal(got)
	}
	if got := shardOrigin(docs, rule, "other"); got != "未找到匹配的本地订阅" {
		t.Fatal(got)
	}
	if got := shardOrigin(append(docs, docs[1]), rule, "stage"); !strings.Contains(got, "多份") {
		t.Fatal(got)
	}
}
