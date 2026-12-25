package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedRPCSpellingAndStages(t *testing.T) {
	roots, o := traceFixture(t)
	// Simulate a generator capitalizing a proto letter after a digit.
	for _, file := range []string{filepath.Join(roots[0], "start.go"), filepath.Join(roots[1], "generated.go"), filepath.Join(roots[2], "deep/impl.go")} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		code := strings.ReplaceAll(string(data), "Read()", "Read2D()")
		code = strings.Replace(code, `MethodName:"Read"`, `MethodName:"Read2d",Handler:_Catalog_Read2D_Handler`, 1)
		if err := os.WriteFile(file, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
func mount(r Router){r.GET("/reports",Direct)}`})
	o.Func = "Direct"
	o.Logic = true
	g, err := Trace(roots, o)
	if err != nil {
		t.Fatal(err)
	}
	hit := false
	for _, e := range g.Edges {
		if e.RPC == "demo.Catalog.Read2d" && strings.HasSuffix(g.Nodes[e.To].Name, ".Read2D") {
			hit = true
		}
	}
	if !hit {
		t.Fatal(g.Edges)
	}
	report, err := Callers(roots, "demo.Catalog.Read2d", TraceOptions{Root: -1})
	if err != nil || len(report.Matches) != 1 {
		t.Fatal(err, report)
	}
	core := g.Flow.CoreFlow()
	stages := core.StageFlow(nil)
	for _, s := range stages.Nodes {
		if s.Kind == "gRPC" {
			return
		}
	}
	t.Fatal(stages)
}

func TestLoopStage(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"main.go": `package app
func Reports(){
 for _,r:=range records {items=append(items,toItem(r))}
 return
}`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Reports", Logic: true, Depth: 16, Root: -1})
	if err != nil {
		t.Fatal(err)
	}
	core := g.Flow.CoreFlow()
	f := core.StageFlow(nil)
	if len(f.Nodes) != 3 || len(f.Nodes[1].Steps) != 2 || !strings.Contains(f.Nodes[1].Text, "逐条转换") || len(f.Edges) != 2 || f.Edges[1].Label != "" {
		t.Fatal(f)
	}
}

func TestStageBranches(t *testing.T) {
	f := BusinessFlow{Entry: 1, Partial: true, Nodes: []FlowNode{
		{ID: 1, Kind: "入口"}, {ID: 2, Kind: "处理", Text: "查询"}, {ID: 3, Kind: "判断", Text: "有库存"},
		{ID: 4, Kind: "返回", Text: "订单"}, {ID: 5, Kind: "返回", Text: "库存不足"}},
		Edges: []FlowLink{{From: 1, To: 2}, {From: 2, To: 3}, {From: 3, To: 4, Label: "是"}, {From: 3, To: 5, Label: "否"}}}
	s := f.StageFlow(nil)
	if !s.Partial || len(s.Nodes) != 4 || len(s.Edges) != 3 || s.Edges[1].Label != "是" || s.Edges[2].Label != "否" {
		t.Fatal(s)
	}
}

func TestPaginationMetadata(t *testing.T) {
	api := &API{Description: "【功能】报告；按条件分页查询报告列表，并返回结果。", RequestFields: []APIField{{Name: "page"}}, ResponseFields: []APIField{{Name: "total", Type: "int64", Comment: "总记录数"}, {Name: "list", Type: "[]Report"}}}
	if purpose(api) != "按条件分页查询报告列表" {
		t.Fatal(purpose(api))
	}
	if paged, count := listContract(api); !paged || !count {
		t.Fatal(api)
	}
	api.ResponseFields[0].Comment = "销售总额"
	if _, count := listContract(api); count {
		t.Fatal(api)
	}
}
