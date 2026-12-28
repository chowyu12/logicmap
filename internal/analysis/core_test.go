package analysis

import (
	"strings"
	"testing"
)

func TestCoreErrorContinuations(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		keep       bool
	}{
		{"lazy log", "log.ErrorLazy(ctx, func()any{return err});return", false},
		{"error writer", "http.Error(w,err.Error(),500);return", false},
		{"nested error types", "if e,ok:=err.(CustomError);ok{if e.GetType()==InternalErrorType{log.Warnf(\"invalid\")}else{log.Errorf(\"failed\")}};return", false},
		{"wrapped error", "wrapped:=errors.Wrapf(err, \"failed\");log.Warnf(wrapped);return", false},
		{"retry", "RetrySave()", true},
		{"fallback", "return CachedResponse()", true},
		{"rejection", "return \"库存不足\"", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, map[string]string{"main.go": "package demo\nimport \"example.org/errors\"\nfunc Process(){if err:=Save();err!=nil{" + tc.body + "};Publish()}"})
			g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 16, Logic: true})
			if err != nil {
				t.Fatal(err)
			}
			core := g.Flow.CoreFlow()
			shown, hidden := false, false
			for _, n := range core.Nodes {
				shown = shown || n.Text == "上一步是否出错"
				for _, d := range n.Details {
					hidden = hidden || d.Text == "上一步是否出错"
				}
			}
			if shown != tc.keep || shown == hidden {
				t.Fatalf("visible=%v hidden=%v %+v", shown, hidden, core.Nodes)
			}
			for _, n := range core.StageFlow(nil).Nodes {
				if !tc.keep && strings.Contains(n.Text, "上一步是否出错") {
					t.Fatal(n)
				}
			}
		})
	}
}
func TestCoreErrorAfterRPC(t *testing.T) {
	full := BusinessFlow{Entry: 1, Nodes: []FlowNode{
		{ID: 1, Kind: "入口", ServiceLane: "web"},
		{ID: 2, Kind: "gRPC", ServiceLane: "web", Callee: "catalog", RPC: "Catalog.Lookup"},
		{ID: 3, Kind: "判断", ServiceLane: "catalog", Text: "上一步是否出错", Function: 1},
		{ID: 4, Kind: "业务处理", Text: "WithContext", Function: 1, resume: 6},
		{ID: 5, Kind: "处理", Text: "提取日志上下文", Function: 2},
		{ID: 6, Kind: "日志", Function: 1},
		{ID: 7, Kind: "异常", Text: "错误", Function: 1},
		{ID: 8, Kind: "数据库查询", ServiceLane: "catalog", Function: 1, Database: &DatabaseQuery{}},
		{ID: 9, Kind: "结束", ServiceLane: "web"},
	}, Edges: []FlowLink{{From: 1, To: 2}, {From: 2, To: 3}, {From: 3, To: 4, Label: "是"}, {From: 3, To: 8, Label: "否"}, {From: 4, To: 5}, {From: 5, To: 6}, {From: 6, To: 7}, {From: 7, To: 9}, {From: 8, To: 9}}}
	core := full.CoreFlow()
	if len(core.Nodes) != 4 || core.Nodes[2].Database == nil || len(core.Nodes[1].Details) != 5 || core.Edges[1].Transfer != "call" || core.Edges[2].Transfer != "return" || len(full.Nodes) != 9 {
		t.Fatal(core)
	}
}
