package analysis

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApolloServiceRead(t *testing.T) {
	t.Setenv("TEST_APOLLO_KEY", "test-secret")
	scope := shardScope{"shop", "demo", "blue", "routing", "part."}
	rule := shardRule{prefix: "part.", idField: "id", tableField: "table"}
	client := apolloConsumer{Namespaces: []string{"routing"}, IP: "192.0.2.1", Label: "canary +1", SecretEnv: "TEST_APOLLO_KEY"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/configs/shop/blue/routing" || q.Get("ip") != client.IP || q.Get("label") != client.Label || !q.Has("releaseKey") || q.Get("releaseKey") != "" || len(q) != 3 {
			t.Error("wrong consumer scope")
		}
		mac := hmac.New(sha1.New, []byte("test-secret"))
		mac.Write([]byte(r.Header.Get("Timestamp") + "\n" + r.RequestURI))
		if r.Header.Get("Timestamp") == "" || r.Header.Get("Authorization") != "Apollo shop:"+base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
			t.Error("invalid signature")
		}
		json.NewEncoder(w).Encode(map[string]any{"appId": "shop", "cluster": "blue", "namespaceName": "routing", "releaseKey": "private", "configurations": map[string]string{"other": "private", "part.1": `{"id":4,"table":"orders_east","secret":"private"}`}})
	}))
	defer server.Close()
	svc := &apolloService{URL: server.URL + "/api", Apps: map[string]apolloConsumer{"shop": client}}
	if err := svc.validate("blue"); err != nil {
		t.Fatal(err)
	}
	res := scope.lookup(liveProfile{ConfigService: svc})
	if len(res.rows) != 1 || rule.table(res.rows, "4") != "orders_east" || strings.Contains(strings.Join(res.notes, " "), "private") {
		t.Fatal(res.notes)
	}
	scope.Namespace = "other"
	if !strings.Contains(strings.Join(svc.lookup(scope).notes, " "), "未授权") {
		t.Fatal("namespace not blocked")
	}
}

func TestApolloServiceReject(t *testing.T) {
	scope := shardScope{"shop", "demo", "blue", "routing", "part."}
	for _, tc := range []struct {
		code int
		body string
		want string
	}{
		{302, "private", "302"}, {403, "private", "403"}, {200, "private", "无效"},
		{200, `{"appId":"other","cluster":"blue","namespaceName":"routing","releaseKey":"private","configurations":{}}`, "不匹配"},
		{200, `{"appId":"shop","cluster":"blue","namespaceName":"routing","releaseKey":"private","configurations":{"part.1":"{}","part.2":"***"}}`, "无法解析"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirect" {
				t.Error("redirect followed")
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(tc.code)
			w.Write([]byte(tc.body))
		}))
		svc := apolloService{URL: server.URL, Apps: map[string]apolloConsumer{"shop": {Namespaces: []string{"routing"}}}}
		res := svc.lookup(scope)
		server.Close()
		notes := strings.Join(res.notes, " ")
		if len(res.rows) > 0 || strings.Contains(notes, "private") || !strings.Contains(notes, tc.want) {
			t.Fatal(notes)
		}
	}
}

func TestStandaloneApolloProfile(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(key, home)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "com.chowyu12.logicmap", "live")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "isolated.json")
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	opts := TraceOptions{ShardProfile: "direct:isolated"}
	write(`{"environment":"test","shardCluster":"main","configService":{"url":"https://config.example.org","apps":{"shop":{"namespaces":["routing"]}}}}`)
	if err := opts.initShards(); err != nil {
		t.Fatal(err)
	}
	if opts.shards.profile.Discovery != nil || len(opts.shards.profile.ConfigService.AppKeys) == 0 {
		t.Fatal("expected standalone app identity rules")
	}
	write(`{"environment":"test","shards":{"command":["unused"]}}`)
	if err := opts.initShards(); err == nil || !strings.Contains(err.Error(), "configService") {
		t.Fatal("direct mode must reject legacy providers")
	}
}
