package analysis

import (
	"slices"
	"testing"
)

func TestDatabaseCallers(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 func mount(r Router){r.GET("/catalog",Direct);r.POST("/change",Change);r.DELETE("/remove",Remove)}
 func Change(){
 db.Exec("INSERT INTO catalog (code, price) VALUES (?, ?)", code, price)
 db.ExecContext(ctx,"UPDATE catalog SET price=price+1 WHERE id=?",id)
 }
 func Remove(){db.Exec("DELETE FROM catalog WHERE id=?",id)}
 func dead(){db.Exec("update catalog set code='x'")}
 `})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 type Executor struct{}
 func New()*Executor{return &Executor{}}
 func (*Executor)Read(){
 log.Info("delete from catalog")
 const query="select c.code, p.price from catalog c join prices p on c.id=p.id where c.code=? order by p.price"
 db.Query(query,code)
 db.Query("select code from catalog_history")
 }`})
	for _, tc := range []struct {
		table, col, mode string
		apis, paths      int
	}{
		{"catalog", "", "", 3, 4}, {"catalog", "", "write", 2, 3}, {"catalog", "code", "write", 1, 1}, {"catalog", "price", "read", 1, 1}, {"catalog", "price", "write", 1, 2}, {"catalog", "id", "write", 0, 0}, {"catalog", "id", "read", 3, 3}, {"prices", "price", "read", 1, 1}, {"catalog", "ice", "", 0, 0},
	} {
		g, err := DatabaseCallers(roots, DatabaseTarget{tc.table, tc.col, tc.mode})
		if err != nil || g.MatchedAPIs != tc.apis || len(g.Matches) != tc.paths {
			t.Fatalf("%+v: %v %+v", tc, err, g.Matches)
		}
		for _, p := range g.Matches {
			if p.Access.Site.Line == 0 || len(p.Nodes) != len(p.Edges)+1 {
				t.Fatal(p)
			}
			if p.Path == "/catalog" && !slices.ContainsFunc(p.Edges, func(e CallEdge) bool { return e.RPC == "demo.Catalog.Read" }) {
				t.Fatal(p)
			}
		}
	}
}
func TestDBSharedHelper(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"db.go": `package shop
 func mount(r Router){r.GET("/orders",Orders);r.GET("/returns",Returns);r.GET("/single",Single)}
 type store struct{relation string}
 type other struct{relation string}
 type options struct{From,Sort string}
 func Orders(){s:=&store{relation:"orders"};s.List(&options{})}
 func Returns(){s:=&other{relation:"returns"};s.List(&options{})}
 func(s *store)List(o *options){o.From=s.relation;o.Sort="amount desc";load(o)}
 func(s *other)List(o *options){o.From=s.relation;load(o)}
 func load(o *options){
 query:=fmt.Sprintf("select * from %s",o.From)
 query+=fmt.Sprintf(" order by %s",o.Sort)
 db.Select(&rows,query)
 }
 func Single(){s:=&store{relation:"orders"};s.One()}
 func(s *store)One(){
 query:=fmt.Sprintf("select %s from %s where id=?",cols,s.relation)
 db.Get(&row,query,id)
 }
 var cols=strings.Join(Fields(&row{}),",")
 type row struct{Amount int "db:\"amount\""; Other int}
 `})
	g, err := DatabaseCallers([]string{root}, DatabaseTarget{Table: "orders", Column: "amount"})
	if err != nil || g.MatchedAPIs != 2 {
		t.Fatalf("%v %+v", err, g.Matches)
	}
	for _, p := range g.Matches {
		if p.Path == "/returns" || p.Path == "/orders" && p.Nodes[len(p.Nodes)-1].Name != "load" {
			t.Fatal(p)
		}
	}
}
