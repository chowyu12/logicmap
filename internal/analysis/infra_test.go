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
