package analysis

import (
	"slices"
	"strings"
	"testing"
)

func TestResourceTrace(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 func mount(r Router){r.POST("/checkout",Direct)}`})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 import cache "github.com/redis/go-redis/v9"
 type Executor struct{*Store; kv *cache.Client}
 type Store struct{table string}
 func New()*Executor{return &Executor{Store:&Store{table:"orders"}}}
 const key="receipt:latest"
 func(e *Executor)Read(){
 e.kv.Get(ctx,key)
 e.Store.Save()
 e.kv.Set(ctx,key,payload,60)
 headers.Get("content-type")
 }
 func(s *Store)Save(){
 db.Transaction(func(tx DB) error{
 tx.Exec("delete from "+s.table+" where id=?",id)
 tx.Exec("insert into orders(id, amount) values (?,?)",
 id,amount)
 return nil
 })
 }
 `})
	g, err := Trace(roots, TraceOptions{HTTPMethod: "POST", URL: "/checkout", Logic: true, Repo: -1, Depth: 16})
	if err != nil {
		t.Fatal(err)
	}
	core := g.Flow.CoreFlow()
	stage := core.StageFlow(g.API)
	for _, f := range []*BusinessFlow{g.Flow, core, stage} {
		var hits []string
		for _, n := range f.Nodes {
			if n.Resource != nil {
				if n.Service != "demo.Catalog" {
					t.Fatalf("missing service: %+v", n)
				}
				if n.Resource.Key != "receipt:latest" || !strings.Contains(strings.Join(n.Resource.Path, " "), "demo.Catalog.Read") {
					t.Fatal(n.Resource)
				}
				hits = append(hits, n.Resource.Operation)
			}
			if n.Database != nil {
				if n.Database.Tables[0] != "orders" {
					t.Fatal(n.Database)
				}
				if n.Database.Operation == "写入" && n.EndLine != n.Line+1 {
					t.Fatal(n)
				}
				hits = append(hits, n.Database.Operation)
			}
		}
		slices.Sort(hits)
		if strings.Join(hits, ",") != "GET,SET,写入,删除" {
			t.Fatalf("resource loss %v", hits)
		}
	}
	seen := map[int]bool{}
	for _, n := range stage.Nodes {
		for _, id := range n.Steps {
			if seen[id] {
				t.Fatal("duplicate", id)
			}
			seen[id] = true
		}
	}
	if len(seen) != len(core.Nodes) {
		t.Fatal("missing steps")
	}
}

func TestBatchWrapperAndSingleRecord(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"store.go": `package billing
 type repo struct{relation string}
 func New()*repo{return &repo{relation:"bill"}}
 func(r *repo)Load(){
 q:=fmt.Sprintf("select id from %s where id=? limit 1",r.relation)
 db.Get(&row,q,id)
 }
 func push(table string){db.PrepareBatch(ctx,fmt.Sprintf("insert into %s",table))}
 func Execute(){
 New().Load()
 push("archive")
 push("events")
 }
 `})
	g, err := Trace([]string{root}, TraceOptions{Func: "Execute", Logic: true, Root: -1, Depth: 16})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range g.Flow.CoreFlow().StageFlow(nil).Nodes {
		if q := n.Database; q != nil {
			names = append(names, q.Tables...)
			if q.Tables[0] == "bill" && !strings.Contains(n.Text, "仅取一条") {
				t.Fatal(n)
			}
		}
	}
	if strings.Join(names, ",") != "bill,archive,events" {
		t.Fatal(names)
	}
}
