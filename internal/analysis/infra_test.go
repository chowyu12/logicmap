package analysis

import (
	"strings"
	"testing"
)

func TestInfraContextBindings(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module test.org/shop",
		"service.go": `package shop
 import (
   kv "example.org/infra/utils/v2/redis"
   sql "example.org/infra/utils/db"
   rpc "example.org/infra/utils/v2/grpc"
   unrelated "example.org/other/redis"
 )
 const reader = "orders-read"
 type ServiceContext struct {
  Clients map[string]Client
  Billing, Cached, Orders, Unused, Other, Conflict, Dynamic Client
 }
 func checked() map[string]Client { m:=sql.GetDBMap();return m }
 func NewServiceContext(dynamic string)*ServiceContext{
  s:=&ServiceContext{
   Clients:rpc.GetGRPCMap(),
   Orders:NewModel(checked()[reader]),
   Unused:kv.GetRedisMap()["unused"],
   Other:unrelated.GetRedisMap()["other"],
   Dynamic:kv.GetRedisMap()[dynamic],
  }
  client,ok:=s.Clients["ledger"]
  if !ok {panic("missing")}
  s.Billing=NewBilling(client)
  cache,ok:=kv.GetRedisMap()["cache-a"]
  s.Cached=cache
  if ok {s.Conflict=kv.GetRedisMap()["one"]}else{s.Conflict=kv.GetRedisMap()["two"]}
  return s
 }
 func Entry(s *ServiceContext){
  s.Billing.Read()
  s.Clients["shipping"].Send()
  s.Orders.Find()
  s.Cached.MGetReturnMap(ctx,"item:1")
  s.Cached.MSetEXLimit1000(ctx,map[string]string{"item:1":"private-value"},90)
  s.Other.Get(ctx,"unrelated")
  s.Dynamic.Get(ctx,"dynamic")
  s.Conflict.Get(ctx,"conditional")
 }`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Entry", Root: -1, Repo: -1, Depth: 10, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"gRPC:ledger": 1, "gRPC:shipping": 1, "数据库:orders-read": 1, "Redis:cache-a": 2, "Redis:one": 1, "Redis:two": 1}
	for _, d := range g.Framework {
		want[d.Kind+":"+d.Instance]--
		if d.Init.Line < 1 || d.Use.Line < 1 || d.Candidate != (d.Field == "Conflict") {
			t.Fatal(d)
		}
	}
	for k, count := range want {
		if count != 0 {
			t.Fatalf("%s %+v", k, g.Framework)
		}
	}
	ops := map[string]bool{}
	for _, n := range g.Flow.Nodes {
		if x := n.Resource; x != nil && x.Instance == "cache-a" {
			ops[x.Operation] = true
			if strings.Contains(x.Key, "private-value") || x.Operation == "MSETEX" && x.TTL != "90 秒" {
				t.Fatal(x)
			}
		}
	}
	if !ops["MGET"] || !ops["MSETEX"] {
		t.Fatal(ops)
	}
}

func TestInfraThreading(t *testing.T) {
	for _, tc := range []struct {
		body   string
		joined bool
	}{
		{`w.Add(2);th.AsyncRunWithWg(ctx,"one",func(ctx Context){Direct()},&w);th.AsyncRunWithWg(ctx,"two",func(ctx Context){Direct()},&w);w.Wait()`, true},
		{`th.AsyncRunWithEg(ctx,"one",func(ctx Context)error{Direct();return nil},eg);eg.Wait()`, true},
		{`p:=th.NewPool(ctx,nil);p.Run(func(ctx Context){Direct()});p.Wait()`, true},
		{`th.AsyncRunSafe(ctx,"one",func(ctx Context){Direct()})`, false},
		{`th.AsyncRunWithWg(ctx,"one",func(ctx Context){Direct()},&w);other.Wait()`, false},
	} {
		roots, o := traceFixture(t)
		writeFixture(t, roots[0], map[string]string{"parallel.go": `package web
 import th "test.org/infra/utils/v2/threading"
 func Tasks(){` + tc.body + `}`})
		o.Func = "Tasks"
		o.Logic = true
		g, err := Trace(roots, o)
		if err != nil || g.ServiceFlow == nil {
			t.Fatal(err)
		}
		count := map[string]int{}
		for _, n := range g.ServiceFlow.Nodes {
			count[n.Kind]++
		}
		if count["gRPC"] != strings.Count(tc.body, "Direct()") || (count["汇合"] > 0) != tc.joined || (count["异步"] > 0) == tc.joined {
			t.Fatal(tc, count)
		}
	}
}

func TestInfraTraceStorageAndClientBoundary(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GOMODCACHE", t.TempDir())
	writeFixture(t, root, map[string]string{
		"go.mod": "module example.org/shop\nrequire example.org/ledger v1.2.3\n",
		"shop.go": `package shop
 import (
  db "example.org/infra/utils/db"
  kv "example.org/infra/utils/redis"
  rpc "example.org/infra/utils/grpc"
  api "example.org/ledger"
  "fmt"
 )
 type Store struct{table string}
 func NewMain(c Client)*Store{return &Store{table:"orders"}}
 func NewArchive(c Client)*Store{return &Store{table:"orders_archive"}}
 func(m *Store) List(){conn.Select(ctx,&out,fmt.Sprintf("SELECT id FROM %s",m.table))}
 type ServiceContext struct{Current,Archive *Store; Cache Client; Reader api.LedgerClient; DB Client}
 func NewServiceContext()*ServiceContext{
  return &ServiceContext{
   Current:NewMain(db.GetDBMap()["read"]),
   Archive:NewArchive(db.GetDBMap()["read"]),
   DB:db.GetDBMap()["read"],
   Cache:kv.GetRedisMap()["cache"],
   Reader:api.NewLedgerClient(rpc.GetGRPCMap()["ledger"]),
  }
 }
 func buildSQL()(string,Args,error){return fmt.Sprintf("SELECT id FROM %s","shipments"),args,nil}
 func Entry(s *ServiceContext){
  query,args,err:=buildSQL()
  s.DB.Select(ctx,&out,query,args...)
  s.Reader.Load(ctx,&api.Filter{})
  s.Cache.Eval(ctx,"secret-script",[]string{"key"},args)
  reader:=s.Current
  if in.History{reader=s.Archive}
  reader.List()
  if in.History || skip {return}
  reader.List()
  JoinQueryList(ctx,s.DB,JoinSelectFromWhere{BaseTable:"products",Joins:[]Join{{Table:"brands"}}})
 }
 func JoinQueryList(ctx Context,conn Client,p JoinSelectFromWhere){q:=p.BaseTable;for _,j:=range p.Joins{q+=j.Table};conn.Select(ctx,&out,q)}
 `})
	g, err := Trace([]string{root}, TraceOptions{Func: "Entry", Root: -1, Repo: -1, Depth: 10, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.MissingModules) != 1 || g.MissingModules[0] != "example.org/ledger@v1.2.3" {
		t.Errorf("missing modules %v", g.MissingModules)
	}
	var eval, choices, main, joins, helper bool
	for _, n := range g.Flow.Nodes {
		if r := n.Resource; r != nil {
			eval = r.Operation == "EVAL" && r.Key == "key" && r.Instance == "cache"
		}
		if q := n.Database; q != nil {
			if q.Instance != "read" {
				t.Errorf("instance %s", q.Instance)
			}
			switch strings.Join(q.Tables, ",") {
			case "shipments":
				helper = true
			case "orders,orders_archive":
				choices = q.Alternatives && strings.Contains(strings.Join(q.Rules, " "), "in.History")
			case "orders":
				main = !q.Alternatives
			case "products,brands":
				joins = !q.Alternatives
			}
		}
	}
	if !helper {
		t.Error("missing table from SQL helper")
	}
	if !eval || !choices || !main || !joins {
		t.Fatalf("eval=%v choices=%v main=%v joins=%v", eval, choices, main, joins)
	}
}

func TestInfraRedisWrapperUsesRealOperation(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module example.org/cache",
		"cache.go": `package cache
 import kv "example.org/infra/utils/v2/redis"
 type Stamp struct{c kv.Client}
 func NewStamp(c kv.Client)*Stamp{return &Stamp{c:c}}
 func(s *Stamp)Get(ctx Context,k string){s.c.Eval(ctx,script,[]string{"stamp:"+k},nil)}
 func(s *Stamp)Set(ctx Context,k string){s.c.Incr(ctx,"stamp:"+k)}
 type ServiceContext struct{Stamp *Stamp}
 func NewServiceContext()*ServiceContext{return &ServiceContext{Stamp:NewStamp(kv.GetRedisMap()["versions"])}}
 func Entry(s *ServiceContext){
 s.Stamp.Get(ctx,"order")
 s.Stamp.Set(ctx,"order")
 }`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Entry", Root: -1, Repo: -1, Depth: 10, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]int{}
	for _, n := range g.Flow.Nodes {
		if r := n.Resource; r != nil {
			if r.Instance != "versions" || r.Key != "stamp:order" {
				t.Errorf("wrong binding %+v", r)
			}
			ops[r.Operation]++
		}
	}
	if len(ops) != 2 || ops["EVAL"] != 1 || ops["INCR"] != 1 {
		t.Fatal(ops)
	}
}
