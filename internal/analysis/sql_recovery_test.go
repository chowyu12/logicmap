package analysis

import (
	"slices"
	"strings"
	"testing"
)

func testRecovery(t *testing.T, body string) CallerReport {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module inventory", "main.go": `package inventory
 import ("fmt"; "strings")
 func load(query string){db.QueryContext(ctx,query)}
 func setup(r Router){r.GET("/items",items)}
 ` + body})
	g, err := Callers([]string{root}, "", TraceOptions{Func: "load", Root: -1})
	if err != nil || len(g.Matches) == 0 {
		t.Fatalf("%v %+v", err, g)
	}
	return g
}

func TestSQLSwitchBranches(t *testing.T) {
	g := testRecovery(t, `func items(){
 var q string
 switch view{
 case "current":q="SELECT id,COALESCE(a,b) AS title FROM active_rows"
 case "archive":q="SELECT id,title FROM archived_rows"
 default:return
 }
 q+=" WHERE owner=?"
 if enabled{q+=" AND enabled=?"}
 load(q)
 }`)
	q := g.Matches[0].Query
	if len(q.Branches) != 2 || len(q.Tables) != 2 {
		t.Fatal(q)
	}
	for i, table := range []string{"active_rows", "archived_rows"} {
		b := q.Branches[i]
		if !slices.Equal(b.Tables, []string{table}) || len(b.Columns) != 2 || !strings.Contains(b.SQL, "owner=?") || !strings.Contains(b.SQL, "enabled") || !strings.Contains(b.Guard, "view") {
			t.Fatal(b)
		}
	}
}
func TestSQLSecondReturn(t *testing.T) {
	g := testRecovery(t, `func build()(string,string,error){
 count:="SELECT COUNT(*) FROM unrelated"
 list:="SELECT code FROM parts WHERE 1=1"
 for _,v:=range []struct{field string}{{"category"},{"site"}}{
 if ready{list+=" AND "+v.field+"=?"}
 }
 return count,list,nil
 }
 func items(){_,q,err:=build();if err!=nil{return};load(q)}`)
	q := g.Matches[0].Query
	if !slices.Equal(q.Tables, []string{"parts"}) || !strings.Contains(q.SQL, "category=?") || !strings.Contains(q.SQL, "site=?") {
		t.Fatal(q)
	}
}

func TestSQLDerivedBranches(t *testing.T) {
	g := testRecovery(t, `func sources()(string,[]any){
 a:="SELECT r.id FROM reports r"
 if old{return a,nil}
 b:="SELECT id FROM history"
 return a+" UNION ALL "+b,nil
 }
 func items(){sub,args:=sources();query:="SELECT x.id FROM ("+sub+") x WHERE x.id>?";load(query)}`)
	q := g.Matches[0].Query
	if len(q.Branches) != 2 || !slices.Equal(q.Branches[0].Tables, []string{"reports"}) || !slices.Equal(q.Branches[1].Tables, []string{"reports", "history"}) {
		t.Fatal(q)
	}
}
func TestSQLShapeIgnoresFakeRelations(t *testing.T) {
	q := shapeSQL("SELECT 'FROM fake', COALESCE(user_id,0) AS uid FROM users /* JOIN log */ CROSS JOIN JSON_TABLE(meta,'$[*]') x WHERE x.k=?")
	if q == nil || !slices.Equal(q.Tables, []string{"users"}) || len(q.Columns) != 2 {
		t.Fatal(q)
	}
	for _, text := range []string{"SELECT * FROM {{动态片段}}", "SELECT 1 FROM events_{{动态片段}}", "SELECT 'from invalid'"} {
		if got := shapeSQL(text); got != nil {
			t.Fatal(got)
		}
	}
}
func TestSQLLoopTables(t *testing.T) {
	g := testRecovery(t, `type Options struct{tableName,SelectRows,OrderBy string;Size int}
 func makeSQL(name string,o *Options)(*string,error){o.tableName=name;q:="SELECT "+o.SelectRows+" FROM "+o.tableName;return &q,nil}
 func items(){for _,name:=range []string{"current_items","archived_items"}{
  statement,err:=makeSQL(name,&Options{SelectRows:"id",OrderBy:"id DESC",Size:1})
  if err!=nil{return}
  load(*statement)
 }}
 `)
	q := g.Matches[0].Query
	if len(q.Branches) != 2 || len(g.TableGroups) != 2 || !strings.Contains(q.Branches[1].SQL, "FROM archived_items ORDER BY id DESC LIMIT 1") {
		t.Fatal(q)
	}
}
