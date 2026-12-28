package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/chowyu12/logicmap/internal/analysis"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAICompatiblePreviewAndCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var input struct {
			Model    string
			Messages []struct{ Content string }
		}
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" || json.NewDecoder(r.Body).Decode(&input) != nil || input.Model != "test" || len(input.Messages) != 1 || strings.Contains(input.Messages[0].Content, "private-data") {
			t.Error("unexpected model request")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": `{"summary":"业务摘要","items":[{"title":"入口","detail":"校验请求","refs":[1]}]}`}}}})
	}))
	defer srv.Close()
	t.Setenv("LOGICMAP_AI_BASE_URL", srv.URL+"/v1")
	t.Setenv("LOGICMAP_AI_API_KEY", "test-key")
	t.Setenv("LOGICMAP_AI_MODEL", "test")
	dir := t.TempDir()
	for file, data := range map[string]string{"go.mod": "module app", "orders.go": "package app\nfunc setup(r Router){r.POST(\"/test\",handler)}\nfunc handler(){password:=\"private-data\";store.Save(password)}"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := func(extra ...string) aiResult {
		var b bytes.Buffer
		args := []string{"api", "trace", "POST", "/test", "-ai", "ask", "-question", "为什么 password=private-data", "-ai-provider", "openai", "-json"}
		if err := run(append(append(args, extra...), dir), &b); err != nil {
			t.Fatal(err)
		}
		var v aiResult
		if json.Unmarshal(b.Bytes(), &v) != nil || strings.Contains(b.String(), "private-data") || strings.Contains(b.String(), "test-key") {
			t.Fatal("invalid output or leaked sensitive input")
		}
		return v
	}
	p := command("-ai-preview")
	if p.Answer != nil || calls.Load() != 0 || len(p.Input.Evidence) < 2 {
		t.Fatal(p)
	}
	if command("-ai-check", p.Key).Cached || !command().Cached || calls.Load() != 1 {
		t.Fatal("cache mismatch")
	}
	if err := os.WriteFile(filepath.Join(dir, "orders.go"), []byte("package app\nfunc setup(r Router){r.POST(\"/test\",handler)}\nfunc handler(){store.Check()}"), 0600); err != nil {
		t.Fatal(err)
	}
	if command("-ai-preview").Key == p.Key || command().Cached || calls.Load() != 2 {
		t.Fatal("stale cache")
	}
	if command("-ai-refresh").Cached || calls.Load() != 3 {
		t.Fatal("refresh skipped")
	}
}
func TestAIRejectUnverified(t *testing.T) {
	c := analysis.AIContext{Evidence: []analysis.AIEvidence{{ID: 1, Kind: "数据操作", Text: "orders"}}}
	if _, e := checkAnswer([]byte(`{"summary":"A","items":[{"title":"B","detail":"C","refs":[2]}]}`), c); e == nil {
		t.Fatal("accepted invalid ref")
	}
	if c.SQLWarning("SELECT id FROM orders") != "" || c.SQLWarning("SELECT id FROM unrelated") == "" {
		t.Fatal("table verification")
	}
	a := aiOptions{mode: "flow", check: "stale", provider: "codex", preview: true}
	if e := a.run(&bytes.Buffer{}, c, true); e == nil {
		t.Fatal("stale preview")
	}
	for _, args := range [][]string{{"api", "trace", "GET", "/", "-ai", "flow", "-fetch-deps"}, {"api", "trace", "GET", "/", "-ai", "flow", "-live", "abc"}, {"api", "callers", "-ai", "sql", "-redis-key", "k"}} {
		if err := run(args, &bytes.Buffer{}); err == nil {
			t.Fatal(args)
		}
	}
}
func TestAIRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("redirect followed")
		}
		http.Redirect(w, r, "/other", 307)
	}))
	defer srv.Close()
	if _, err := compatibleAI(context.Background(), srv.URL, "key", "m", "p"); err == nil {
		t.Fatal("redirect accepted")
	}
}
