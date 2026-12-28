package analysis

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestApolloCallersRPC(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 func mount(r Router){
 r.GET("/one",Direct)
 r.POST("/two",Direct)
 r.GET("/different",Stream)
 r.GET("/unrelated",Other)
 }
 func Other(){plain:=map[string]string{};_=plain["region.east"]}
 `})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 import "strings"
 type Executor struct{}
 func New()*Executor{return &Executor{}}
 func(e *Executor) Read(){
 const option="region.east"
 data:=apollo.GetConfig("routing")
 _=data[option]
 _=data[option]
 }
 func(e *Executor) Watch(){
 for key:=range apollo.GetConfig("other"){
 if strings.HasPrefix(key,"region."){use(key)}
 }
 }
 func dead(){_=apollo.GetConfig("routing")["region.east"]}
 `, "etc/app_stage.yaml": "Name: catalog\nApollo:\n  Namespace: routing,other\n  Secret: PRIVATE_TEST_VALUE\n"})
	for _, tc := range []struct {
		key, ns string
		count   int
	}{
		{"region.*", "", 3}, {"region.east", "routing", 2}, {"region.west", "routing", 0}, {"region.east", "other", 1}, {"region.*", "unused", 0},
	} {
		out, err := ApolloCallers(roots, ApolloTarget{Key: tc.key, Namespace: tc.ns, Env: "stage"})
		if err != nil || out.MatchedAPIs != tc.count || len(out.Matches) != tc.count {
			t.Fatalf("%+v: %v %+v", tc, err, out.Matches)
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), "PRIVATE_TEST_VALUE") {
			t.Fatal("configuration leaked")
		}
		for _, p := range out.Matches {
			if p.Apollo.Source != "catalog · etc/app_stage.yaml" || p.Apollo.Before != len(p.Nodes)-1 || p.Edges[len(p.Edges)-1].RPC == "" {
				t.Fatal(p, p.Apollo)
			}
			if tc.key == "region.east" && tc.ns == "other" && !p.Candidate {
				t.Fatal("prefix alone cannot prove exact key")
			}
		}
	}
}

func TestApolloTableArgument(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module example.org/warehouse",
		"rules/decode.go": `package rules
 import "strings"
 type Rule struct { ID int ` + "\x60json:\"zone\"\x60" + `; Table string ` + "\x60json:\"relation\"\x60" + ` }
 func Decode(data map[string]string)map[int]Rule{
 out:=make(map[int]Rule)
 for k,v:=range data{
 if !strings.HasPrefix(k,"partition."){continue}
 item:=Rule{};json.Unmarshal([]byte(v),&item);out[item.ID]=item
 }
 return out
 }`,
		"api.go": `package api
 import "example.org/warehouse/rules"
 type Service struct{Config map[string]string; Tables map[int]rules.Rule}
 func New()*Service{
 s:=&Service{Config:client.GetConfig("orders")}
 s.load()
 return s
 }
 func(s *Service)load(){s.Tables=rules.Decode(s.Config)}
 func(s *Service)lookup(zone int)(string,error){return s.Tables[zone].Table,nil}
 func mount(r Router){r.POST("/edit",Edit)}
 func Edit(s *Service){table,err:=s.lookup(1);if err==nil{save("audit",table)}}
 func save(log,table string){
 tx.Get(ctx,row,"SELECT state FROM "+table+" WHERE id = ? FOR UPDATE",1)
 tx.Exec(ctx,"UPDATE "+table+" SET state = ? WHERE id = ?",2,1)
 tx.Exec(ctx,"UPDATE "+log+" SET status = ?",1)
 }`,
	})
	out, err := ApolloCallers([]string{root}, ApolloTarget{Key: "partition.*"})
	if err != nil || out.MatchedAPIs != 1 || len(out.Matches) != 2 {
		t.Fatalf("%v %+v", err, out.Matches)
	}
	for i, p := range out.Matches {
		db := p.Apollo.Query
		if db == nil || !db.Shard || len(db.Filters) != 1 || p.Nodes[p.Apollo.Before].Name != "Edit" || i == 1 && (db.Operation != "UPDATE" || strings.Join(db.Writes, ",") != "state") {
			t.Fatalf("%+v %+v", p, db)
		}
	}
}
