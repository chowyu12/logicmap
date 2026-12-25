package analysis

import (
	"strings"
	"testing"
)

func TestImplementationLogic(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module example.org/calendar", "rules.go": `package calendar
import "time"
var blocked,extra map[string]bool
func allowed(t time.Time)bool{
 key:=t.Format(time.DateOnly)
 if _,ok:=blocked[key];ok{ // 黑名单
 return false
 }
 if _,ok:=extra[key];ok{ // 特许
 return true
 }
 return false
}
// 本月累计
func Count(t time.Time)int{
 if allowed(t){
 n:=t.Day()
 count:=0
 for k:=0;k<n;k++{
 if allowed(t.AddDate(0,0,-k)){count++}
 }
 return count
 }
 return 0
}
func Alternate(n int){for i:=0;i<=n;i++{if i>0{n++}}}
`})
	o := TraceOptions{Func: "Count", Root: -1, Depth: 10, Logic: true}
	g, err := Trace([]string{root}, o)
	if err != nil || len(g.Overview) != 2 || len(g.Logic) != len(g.Nodes) {
		t.Fatal(err, g)
	}
	impl := g.Logic[0]
	if impl.Purpose != "本月累计" || len(impl.Decisions) != 0 || len(impl.Steps) != 4 || impl.Steps[1].Depth != 1 || !strings.Contains(impl.Steps[1].Text, "月初") {
		t.Fatal(impl)
	}
	d := g.Logic[g.Overview[1]].Decisions
	if len(d) != 3 || d[0].Line != 6 || !strings.Contains(d[0].Kind, "黑名单") || d[0].Text != "否" || d[1].Text != "是" || d[2].Kind != "其余情况" {
		t.Fatal(d)
	}
	o.Func = "Alternate"
	g, err = Trace([]string{root}, o)
	if err != nil || g.Logic[0].Steps[0].Kind != "循环" {
		t.Fatal(err, g)
	}
	o.Logic = false
	g, err = Trace([]string{root}, o)
	if err != nil || g.Logic != nil || g.Overview != nil {
		t.Fatal(err, g)
	}
}
