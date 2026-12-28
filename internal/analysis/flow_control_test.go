package analysis

import (
	"strings"
	"testing"
)

func controlFixture(t *testing.T, src string) *BusinessFlow {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"main.go": "package demo\n" + src})
	g, err := Trace([]string{root}, TraceOptions{Func: "Process", Root: -1, Depth: 24, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	if g.Flow == nil {
		t.Fatal("no flow")
	}
	return g.Flow
}

func controlNode(t *testing.T, f *BusinessFlow, fragment string) int {
	t.Helper()
	for _, v := range f.Nodes {
		if strings.Contains(v.Text, fragment) {
			return v.ID
		}
	}
	t.Fatalf("missing %s in %+v", fragment, f.Nodes)
	return 0
}

func controlReachable(f *BusinessFlow, from, to int) bool {
	seen := map[int]bool{}
	queue := []int{from}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if id == to {
			return true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, e := range f.Edges {
			if e.From == id {
				queue = append(queue, e.To)
			}
		}
	}
	return false
}

func TestControlParallelWait(t *testing.T) {
	f := controlFixture(t, `import "sync"
 func Process(){
 var group sync.WaitGroup
 group.Add(1)
 go func(){defer group.Done();Alpha();return}()
 if enabled{group.Add(1);go func(){defer group.Done();Beta()}()}
 stamp:=PrepareStamp()
 group.Add(1)
 go func(){defer group.Done();Gamma(stamp)}()
 group.Wait()
 FinishAll()
 }`)
	if f.Partial {
		t.Fatal(f.Reasons)
	}
	fork := controlNode(t, f, "并发执行 3")
	join := controlNode(t, f, "等待全部")
	end := controlNode(t, f, "Finish")
	for _, name := range []string{"Alpha", "Beta", "Gamma"} {
		task := controlNode(t, f, name)
		if !controlReachable(f, fork, task) || !controlReachable(f, task, join) || !controlReachable(f, join, end) {
			t.Fatal(name, f.Edges)
		}
	}
	if controlReachable(f, controlNode(t, f, "Alpha"), controlNode(t, f, "Beta")) {
		t.Fatal("workers serialized")
	}
	if !controlReachable(f, controlNode(t, f, "Prepare"), controlNode(t, f, "Gamma")) {
		t.Fatal("lost prerequisites")
	}
}

func TestControlTypeSwitchAndChannel(t *testing.T) {
	f := controlFixture(t, `func Process(){
 go func(){defer close(ch);ch<-Fetch()}()
 select {case <-ctx.Done():return;case v:=<-ch:
 switch v.(type){case string,[]byte:Decode();default:Fallback()}
 default:Idle()}
 }`)
	if f.Partial {
		t.Fatal(f.Reasons)
	}
	for _, g := range []*BusinessFlow{f, f.CoreFlow().StageFlow(nil)} {
		labels := map[string]bool{}
		for _, e := range g.Edges {
			labels[e.Label] = true
		}
		for _, label := range []string{"字符串或字节数组", "其他类型", "收到结束信号", "无就绪通道", "后台任务", "继续"} {
			if !labels[label] {
				t.Fatal(labels)
			}
		}
	}
	if controlReachable(f, controlNode(t, f, "后台任务结束"), controlNode(t, f, "就绪的通道")) {
		t.Fatal("detached worker blocks caller")
	}
}

func TestControlDeferredCallback(t *testing.T) {
	f := controlFixture(t, `func Tx(fn func()error)(err error){
 tx,err:=db.BeginTx()
 if err!=nil{return err}
 defer func(){if err!=nil{tx.Rollback()}else{tx.Commit()}}()
 defer lock.Unlock()
 return fn()
 }
 func Process(){Tx(func()error{Persist();return nil});AfterTx()}`)
	if f.Partial {
		t.Fatal(f.Reasons)
	}
	for _, effect := range []string{"回滚事务", "提交事务"} {
		prev := f.Entry
		for _, name := range []string{"开启事务", "执行回调", "持久化", "释放锁", effect, "After"} {
			id := controlNode(t, f, name)
			if !controlReachable(f, prev, id) || controlReachable(f, id, prev) {
				t.Fatal(name, f.Edges)
			}
			prev = id
		}
	}
	for _, e := range f.Edges {
		if e.From == controlNode(t, f, "开启事务是否失败") && e.Label == "是" && controlReachable(f, e.To, controlNode(t, f, "执行回调")) {
			t.Fatal("early exit ran callback")
		}
	}
}

func TestControlLimits(t *testing.T) {
	for _, tc := range []struct{ body, reason string }{
		{"if enabled{defer cleanup()}", "条件或循环"},
		{"go func(){defer a.Done();Run()}();b.Wait()", "等待点未匹配"},
		{strings.Repeat("Work();", maxFlowNodes+2), "流程节点达到上限"},
	} {
		f := controlFixture(t, "func Process(){"+tc.body+"}")
		for _, g := range []*BusinessFlow{f, f.CoreFlow(), f.CoreFlow().StageFlow(nil)} {
			if !g.Partial || !strings.Contains(strings.Join(g.Reasons, " "), tc.reason) {
				t.Fatal(tc.reason, g.Reasons)
			}
		}
	}
}
