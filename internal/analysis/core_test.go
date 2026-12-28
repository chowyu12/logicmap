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
				shown = shown || n.Guard == "failure"
				for _, d := range n.Details {
					hidden = hidden || d.Guard == "failure"
				}
			}
			if shown != tc.keep || shown == hidden {
				t.Fatalf("visible=%v hidden=%v %+v", shown, hidden, core.Nodes)
			}
			for _, n := range core.StageFlow(nil).Nodes {
				if strings.Contains(n.Text, "上一步是否出错") {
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

func TestGuardBusinessMeaning(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`for i:=0;i<3;i++{err:=SaveOrder();if err==nil{break}};Publish()`, "保存订单是否成功，成功则停止重试"},
		{`if err:=Load();err!=nil{return CachedResponse()};Publish()`, "加载是否失败，失败则使用缓存结果"},
		{`if err:=Fetch();err!=nil{log.Errorf("查询余额失败: %v",err);return resp};Publish()`, "查询余额是否失败，失败则返回已获取的数据"},
		{`for _, item:=range items {err:=Save(item);if err!=nil{continue};Publish()}`, "保存是否失败，失败则跳过当前项"},
		{`if err:=Save();err!=nil{resp.Status="请稍后再试";return resp};Publish()`, "失败则设置状态为「请稍后再试」"},
		{`cached,err:=db.Redis.Get(ctx,key);if err==nil{if value:=Parse(cached);value!=nil{return value}};Publish()`, "读取 Redis 缓存是否成功，检查能否复用缓存结果"},
		{`if err:=Load();err!=nil{log.Errorf("failed")}else{resp.Name=user.Name};Publish()`, "加载成功后，填充名称"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, map[string]string{"main.go": "package demo\nfunc Process(){" + tc.body + "}"})
			g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 16, Logic: true})
			if err != nil {
				t.Fatal(err)
			}
			core := g.Flow.CoreFlow()
			var labels []string
			for _, n := range core.Nodes {
				labels = append(labels, n.Text)
			}
			if !strings.Contains(strings.Join(labels, "/"), tc.want) {
				t.Fatal(labels)
			}
			for _, flow := range []*BusinessFlow{g.Flow, core, core.StageFlow(nil)} {
				for _, v := range flow.Nodes {
					if strings.Contains(v.Text, "上一步是否") {
						t.Fatal(v.Text)
					}
				}
			}
		})
	}
}

func TestGuardCompoundPaths(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"main.go": `package demo
 import "errors"
 func Process(){
  data, readErr := io.ReadAll(reader)
  closeErr := reader.Close()
  if readErr!=nil || closeErr!=nil{return "error",""}
  item,err:=repo.FindOne(data)
  if err!=nil && !errors.Is(err, model.ErrNotFound){log.Errorf("failed")}else{if item!=nil{resp.Name=item.Name}}
  return resp,nil
 }`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	core := g.Flow.CoreFlow()
	var labels []string
	hidden := false
	for _, v := range core.Nodes {
		labels = append(labels, v.Text)
		for _, d := range v.Details {
			if d.Guard == "failure" && strings.Contains(d.Text, "单条记录") {
				hidden = true
			}
		}
	}
	if !hidden {
		t.Fatal(labels)
	}
	for _, want := range []string{"读取完整内容是否失败", "关闭数据流是否失败", "没有其他错误且结果不为空", "名称"} {
		if !strings.Contains(strings.Join(labels, "/"), want) {
			t.Fatal(want, labels)
		}
	}
}

func TestOptionalUpdateSurvivesStageGrouping(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"main.go": `package demo
 func Process(){
  user,err:=GetUser()
  if err!=nil{log.Warnf("获取用户资料失败")}else{mobile=user.Phone}
  name:=GetName()
  if mobile!=""{contact=mobile}
  return name,contact
 }`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	stages := g.Flow.CoreFlow().StageFlow(nil)
	for _, v := range stages.Nodes {
		if strings.Contains(v.Text, "获取用户资料成功后，填充手机号") {
			return
		}
	}
	t.Fatal(stages.Nodes)
}
