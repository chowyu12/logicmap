package main

import (
	"bytes"
	"encoding/json"
	"github.com/chowyu12/logicmap/internal/analysis"
	"strings"
	"testing"
)

func TestAPICommands(t *testing.T) {
	var b bytes.Buffer
	for _, args := range [][]string{nil, {"api", "list", "."}, {"api", "search", "创建订单", "."}, {"api", "show", "POST", "/orders", "."}} {
		b.Reset()
		if err := run(args, &b); err != nil || !strings.Contains(b.String(), "POST /orders") {
			t.Fatal(args, b.String(), err)
		}
	}
	if !strings.Contains(b.String(), "OrderResult") {
		t.Fatal(b.String())
	}
	for _, args := range [][]string{{"api", "trace", "POST", "/orders", "-json", "."}, {"api", "trace", "-json", "-repo", "0", "POST", "/orders", "--", "."}} {
		b.Reset()
		if err := run(args, &b); err != nil {
			t.Fatal(err)
		}
		var g analysis.CallGraph
		if err := json.Unmarshal(b.Bytes(), &g); err != nil || g.API == nil || len(g.Nodes) < 2 || g.Nodes[1].Name != "CreateOrder" {
			t.Fatal(err, g)
		}
	}
}

func TestAPICallers(t *testing.T) {
	var b bytes.Buffer
	if err := run([]string{"api", "callers", "-func", "CreateOrder", "-file", "sample/order.go", "-json", "."}, &b); err != nil {
		t.Fatal(err)
	}
	var g analysis.CallerReport
	if err := json.Unmarshal(b.Bytes(), &g); err != nil || len(g.Matches) != 1 || g.Matches[0].Path != "/orders" {
		t.Fatal(err, b.String())
	}
}

func TestFlowExport(t *testing.T) {
	for _, op := range [][]string{{"api", "trace", "POST", "/orders"}, {"trace", "-func", "CreateOrder"}} {
		var b bytes.Buffer
		if err := run(append(op, "-flow", "."), &b); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(b.String(), "flowchart TD\n") || !strings.Contains(b.String(), "库存不足") || !strings.Contains(b.String(), "发布事件") {
			t.Fatal(b.String())
		}
	}
	if strings.ContainsAny(flowEscape("a\"\n<>]|`#"), "\"\n<>]|`") {
		t.Fatal("unescaped Mermaid label")
	}
}

func TestFlowModes(t *testing.T) {
	for _, op := range [][]string{{"api", "trace", "POST", "/orders"}, {"trace", "-func", "CreateOrder"}} {
		var b bytes.Buffer
		if err := run(append(op, "-flow-html", "."), &b); err != nil || !strings.Contains(b.String(), "<details>") || !strings.Contains(b.String(), "库存不足") {
			t.Fatal(err, b.String())
		}
		var sizes []int
		for _, mode := range []string{"-flow", "-flow-full"} {
			b.Reset()
			if err := run(append(op, mode, "-json", "."), &b); err != nil {
				t.Fatal(err)
			}
			var g analysis.CallGraph
			if err := json.Unmarshal(b.Bytes(), &g); err != nil || g.Flow == nil {
				t.Fatal(err)
			}
			sizes = append(sizes, len(g.Flow.Nodes))
		}
		if sizes[0] >= sizes[1] {
			t.Fatal(sizes)
		}
	}
}

func TestStageExport(t *testing.T) {
	for _, op := range [][]string{{"api", "trace", "POST", "/orders"}, {"trace", "-func", "CreateOrder"}} {
		var b bytes.Buffer
		if err := run(append(op, "-flow", "-json", "."), &b); err != nil {
			t.Fatal(err)
		}
		var g analysis.CallGraph
		if err := json.Unmarshal(b.Bytes(), &g); err != nil || g.Flow == nil || g.CoreFlow == nil {
			t.Fatal(err)
		}
		seen := map[int]bool{}
		for _, s := range g.Flow.Nodes {
			if !strings.HasSuffix(s.Text, "。") {
				t.Fatal(s)
			}
			for _, id := range s.Steps {
				if id < 1 || id > len(g.CoreFlow.Nodes) || seen[id] {
					t.Fatal(id)
				}
				seen[id] = true
			}
		}
		if len(seen) != len(g.CoreFlow.Nodes) {
			t.Fatal(seen)
		}
		b.Reset()
		if err := run(append(op, "-flow-core", "."), &b); err != nil || strings.Contains(b.String(), "阶段 1") {
			t.Fatal(err, b.String())
		}
	}
}

func TestQueryFactsInFlowExports(t *testing.T) {
	q := &analysis.DatabaseQuery{FlowLines: []string{"配置 · routes / partition.*", "筛选 · region IN (items)", "来源 · <unsafe>"}}
	for _, node := range []analysis.FlowNode{{ID: 1, Database: q}, {ID: 1, Accesses: []analysis.FlowNode{{Database: q}}}} {
		f := &analysis.BusinessFlow{Entry: 1, Nodes: []analysis.FlowNode{node}}
		var b bytes.Buffer
		if err := writeFlow(&b, analysis.CallGraph{Flow: f}); err != nil || !strings.Contains(b.String(), "<br/>配置 · routes / partition.*") || strings.Contains(b.String(), "<unsafe>") {
			t.Fatal(err, b.String())
		}
		b.Reset()
		if err := writeFlowHTML(&b, f, f, nil, nil); err != nil || !strings.Contains(b.String(), `<div class="queryFacts"><div>配置 · routes / partition.*</div>`) || strings.Contains(b.String(), "<unsafe>") {
			t.Fatalf("missing or unsafe query facts: %v", err)
		}
	}
}

func TestApolloCLI(t *testing.T) {
	for _, args := range [][]string{{"-apollo", "bad*key"}, {"-apollo", "orders.*", "-rpc", "Test.Lookup"}, {"-apollo", "orders.*", "-config", "https://example.org/config"}, {"-apollo", "orders.*", "-access", "read"}} {
		if err := run(append([]string{"api", "callers"}, args...), &bytes.Buffer{}); err == nil {
			t.Fatal(args)
		}
	}
}
