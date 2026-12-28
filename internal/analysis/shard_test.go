package analysis

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestShardModelUsesReturnedMapAndLocalConditions(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module example.org/orders",
		"settings/settings.go": `package settings
 import "strings"
 type Entry struct {Zone int ` + "\u0060json:\"zone\"\u0060" + `; Relation string ` + "\u0060json:\"relation\"\u0060" + `}
 func Decode(config map[string]string)map[int]Entry{
 result:=make(map[int]Entry)
 for key,v:=range config{
 if !strings.HasPrefix(key,"routing."){continue}
 row:=Entry{};json.Unmarshal([]byte(v),&row)
 result[row.Zone]=row
 };return result
 }`,
		"store.go": `package orders
 import("example.org/orders/settings";"fmt";"strconv")
 type ServiceContext struct{Cfg map[string]string;Routes map[int]settings.Entry}
 func NewServiceContext()*ServiceContext{
 s:=&ServiceContext{Cfg:provider.GetConfig("eu")}
 s.Routes=settings.Decode(s.Cfg)
 return s
 }
 func(s *ServiceContext)Lookup(id int)(string,error){return s.Routes[id].Relation,nil}
 func bucket(input string)int{
 n,err:=strconv.Atoi(input[:3])
 if err!=nil{return 0}
 return n-200
 }
 func group(values []string)(map[int][]string,error){
 result:=make(map[int][]string)
 for _,input:=range values{
 id:=bucket(input)
 result[id]=append(result[id],input)
 }
 return result,nil
 }
 func Browse(s *ServiceContext){
 groups,err:=group(req.Numbers)
 for id,items:=range groups{
 table,err:=s.Lookup(id)
 m:=New(table)
 unrelated:=Condition{FieldName:"secret",Value:x}
 where:=&SelectFromWhere{Size:len(items),Condition:[]Condition{{FieldName:"order_no",Operator:in,Value:items}}}
 m.Fetch(where)
 }
 }
 type repository struct{relation string}
 func New(name string)*repository{return &repository{relation:name}}
 const in="IN"
 type SelectFromWhere struct{From string;Size int;Condition []Condition}
 func (r *repository)Fetch(o *SelectFromWhere){o.From=r.relation;load(o)}
 func load(opts *SelectFromWhere){
 q:=fmt.Sprintf("select * from %s",opts.From)
 if opts.Size>0{q+=fmt.Sprintf(" limit %d",opts.Size)}
 db.Select(&rows,q)
 }`,
		"map.json": `{"sources":[{"module":"example.org/orders","namespace":"eu","configurations":{"routing.a":"{\"zone\":1,\"relation\":\"orders_1\"}","routing.b":"{\"zone\":2,\"relation\":\"orders_2\"}"}},{"module":"example.org/orders","namespace":"other","configurations":{"routing.a":"{\"zone\":1,\"relation\":\"wrong\"}"}}]}`,
	})
	g, err := Trace([]string{root}, TraceOptions{Root: -1, Func: "Browse", Depth: 16, ShardValues: "20143,20211,20125", ShardConfig: filepath.Join(root, "map.json")})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Flow.Nodes {
		if q := n.Database; q != nil {
			for _, want := range []string{"eu / routing.*", "order_no 前 3 位", "减 200", "按 zone 取 relation", "order_no IN (items)"} {
				if !strings.Contains(strings.Join(q.FlowLines, " "), want) {
					t.Fatalf("missing %s: %v", want, q.FlowLines)
				}
			}
			if !q.Shard || strings.Join(q.Tables, ",") != "orders_1,orders_2" || !strings.Contains(strings.Join(q.Rules, " "), "zone=1 → orders_1 · order_no IN (20143, 20125)") || len(q.Filters) != 1 || !strings.Contains(q.Pagination, "items") {
				t.Fatalf("%+v", q)
			}
			return
		}
	}
	t.Fatal("no model query")
}

func TestShardConflicts(t *testing.T) {
	s := shardRule{prefix: "cfg.", idField: "region", tableField: "table"}
	rows := []shardRow{{"cfg.a", `{"region":3,"table":"logs_a"}`}, {"cfg.b", `{"region":3,"table":"logs_b"}`}, {"cfg.c", `{"region":7,"table":"bad;drop"}`}, {"other", `{"region":8,"table":"wrong"}`}}
	if s.table(rows, "3") != "配置冲突" || s.table(rows, "7") != "表名无效" || s.table(rows, "8") != "" {
		t.Fatal("unsafe routing")
	}
	for _, bad := range []string{"12x", "1,,2", strings.Repeat("1", 20)} {
		o := TraceOptions{ShardValues: bad}
		if o.initShards() == nil {
			t.Fatal(bad)
		}
	}
}
