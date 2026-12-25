package analysis

import (
	"strings"
	"testing"
)

func TestDatabaseAcrossRPC(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
func mount(r Router){r.GET("/catalog",Direct)}`})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
type Executor struct{}
func New()*Executor{return &Executor{}}
func(e *Executor)Read(){
 log.Printf("select secret from unrelated")
 stmt:="SELECT a.code, b.price FROM catalog a JOIN prices b ON a.id=b.id WHERE a.code=? ORDER BY b.price DESC LIMIT 25 OFFSET 0"
 db.QueryContext(ctx,stmt,code)
}
`})
	g, err := Trace(roots, TraceOptions{HTTPMethod: "GET", URL: "/catalog", Repo: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, graph := range []*BusinessFlow{g.Flow, g.Flow.CoreFlow(), g.Flow.CoreFlow().StageFlow(g.API)} {
		count := 0
		for _, n := range graph.Nodes {
			q := n.Database
			if q == nil {
				continue
			}
			count++
			if strings.Join(q.Tables, ",") != "catalog,prices" || q.Order != "按 b.price 降序" || len(q.Filters) != 1 || len(q.Columns) != 2 || !strings.Contains(q.Pagination, "25") || !strings.Contains(strings.Join(q.Path, " "), "demo.Catalog.Read") {
				t.Fatal(q)
			}
		}
		if count != 1 {
			t.Fatal(graph.Nodes)
		}
	}
}

func TestModelQueryBindings(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"store.go": `package shop
 import "fmt"
 type repository struct{relation string}
 func New()*repository{return &repository{relation:"orders"}}
 type other struct{relation string}
 func Another()*other{return &other{relation:"unrelated"}}
 type Options struct{From,Sort string;Limit,Page int;Pred []any}
 func Browse(r *repository){r.Fetch(&Options{Limit:req.Size,Page:req.Page,Pred:filters()})}
 func (r *repository)Fetch(o *Options){o.From=r.relation;if o.Sort==""{o.Sort="created_at desc"};load(o)}
 func load(opts *Options){
   var count int
   db.Get(&count,fmt.Sprintf("select count(*) from %s",opts.From))
   q:=fmt.Sprintf("select * from %s",opts.From)
   q+=fmt.Sprintf(" order by %s",opts.Sort)
   if opts.Limit>0{q+=fmt.Sprintf(" limit %d",opts.Limit);if opts.Page>0{q+=fmt.Sprintf(" offset %d",(opts.Page-1)*opts.Limit)}}
   db.Select(&rows,q)
 }
 const same="="
 type clause struct{Op,Key string;Val any}
 func filters()[]any{return []any{match("customer_id",x)}}
 func match(name string,x any)clause{return clause{Key:name,Op:same,Val:x}}
`})
	g, err := Trace([]string{root}, TraceOptions{Func: "Browse", Root: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Flow.Nodes {
		if q := n.Database; q != nil {
			if !q.Count || strings.Join(q.Tables, ",") != "orders" || !strings.Contains(q.Order, "created_at 降序") || !strings.Contains(q.Pagination, "偏移量") || len(q.Filters) != 1 || !strings.Contains(q.Filters[0], "customer_id") {
				t.Fatal(q)
			}
			return
		}
	}
	t.Fatal(g.Flow)
}
