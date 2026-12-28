package analysis

import (
	"slices"
	"strings"
	"testing"
)

func contextForQuery(q *DatabaseQuery) AIContext {
	return AIContext{Evidence: []AIEvidence{{ID: 1, Kind: "SQL 模板", Text: q.SQL}}, local: &sqlLocal{path: CallerPath{Query: q}, id: 1, proof: "store.go:42"}}
}

func TestAIContextSelectsOnlyMatchingTableArgument(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, map[string]string{"go.mod": "module store", "main.go": `package store
 const recent = "new_rows"
 const archive = "old_rows"
 type Options struct{tableName,SelectRows string}
 func makeSQL(name string,o *Options)(*string,error){o.tableName=name;q:="SELECT "+o.SelectRows+" FROM "+o.tableName;return &q,nil}
 func load(query string){db.QueryContext(ctx,query)}
 func read(name string){
  statement,err:=makeSQL(name,&Options{SelectRows:"id"})
  if err!=nil{return}
  load(*statement)
 }
 func setup(r Router){r.GET("/items",items)}
 func items(){
  read(recent)
  read(archive)
 }`})
	g, err := Callers([]string{dir}, "", TraceOptions{Func: "load", Root: -1})
	if err != nil || len(g.Matches) != 2 {
		t.Fatalf("%v %+v", err, g.Matches)
	}
	index := 1
	if g.Matches[0].Query.Tables[0] == "old_rows" {
		index = 2
	}
	c, err := SQLContext([]string{dir}, g, index)
	if err != nil {
		t.Fatal(err)
	}
	frag := "SELECT id FROM {{archive}}"
	got := c.RecoverSQL(frag, []int{1})
	if got == nil || got.Kind != "同链另一调用点" || len(got.Paths) != 1 || got.Paths[0].Index == index || !slices.Equal(got.Paths[0].Tables, []string{"old_rows"}) {
		t.Fatalf("binding: %+v", got)
	}
	for _, bad := range []string{"SELECT name FROM {{archive}}", "SELECT id FROM {{missing}}", "SELECT id FROM {{archive}}; DELETE FROM xx"} {
		if c.RecoverSQL(bad, []int{1}) != nil {
			t.Fatal(bad)
		}
	}
	g.Matches[2-index].Path = "/other"
	c, err = SQLContext([]string{dir}, g, index)
	if err != nil || c.RecoverSQL(frag, []int{1}) != nil {
		t.Fatal("mixed routes")
	}
}

func TestAIFilterContext(t *testing.T) {
	q := &DatabaseQuery{SQL: "SELECT a.id FROM active a WHERE a.id = ?", Tables: []string{"active"}, Filters: []string{"a.id · 等于req.ID", "a.id · 等于0"}, filterGuard: map[string]string{"a.id · 等于req.ID": "req.ID > 0", "a.id · 等于0": "unassigned"}}
	c := contextForQuery(q)
	got := c.RecoverSQL("a.id = ?", []int{1})
	if got == nil || !strings.Contains(got.Paths[0].Guard, "unassigned") || !strings.Contains(got.Paths[0].Guard, "req.ID > 0") {
		t.Fatalf("%+v", got)
	}
	for _, s := range []string{"a.unknown = ?", "LEFT JOIN unrelated u ON u.id = a.id", "WHERE other.id = ?", "SELECT a.id FROM alien", "WHERE a.id = ?; DROP TABLE active", "LIMIT ?", "{{片段}}"} {
		if c.RecoverSQL(s, []int{1}) != nil {
			t.Fatal(s)
		}
	}
	if c.RecoverSQL("a.id = ?", nil) != nil {
		t.Fatal("no refs")
	}
	q.Shard = true
	if c.RecoverSQL("a.id = ?", []int{1}) != nil {
		t.Fatal("dynamic shard")
	}
}
func TestAIQueryBranchIsolation(t *testing.T) {
	q := &DatabaseQuery{Tables: []string{"current", "archive"}, SQL: "-- branches", Alternatives: true, Filters: []string{"a.id · 大于min"}, Branches: []SQLBranch{
		{Guard: "!archive", SQL: "SELECT a.id FROM current a{{动态片段}} ORDER BY a.id"},
		{Guard: "archive", SQL: "SELECT a.id FROM archive a{{动态片段}} ORDER BY a.id"},
	}}
	c := contextForQuery(q)
	c.local.builder = "SELECT %s FROM %s a%s ORDER BY a.id"
	got := c.RecoverSQL("a.id > ?", []int{1})
	if got == nil || len(got.Paths) != 2 {
		t.Fatal(got)
	}
	for i, p := range got.Paths {
		if !slices.Equal(p.Tables, []string{q.Tables[i]}) || !strings.Contains(p.SQL, "[WHERE a.id > ?]\nORDER BY") || p.Guard != q.Branches[i].Guard {
			t.Fatal(p)
		}
	}
}
func TestAIGroupedCountUsesInnerQuery(t *testing.T) {
	q := &DatabaseQuery{SQL: "SELECT a.id\nFROM accounts a\n[WHERE a.id > ?]", Tables: []string{"accounts"}}
	c := contextForQuery(q)
	c.local.builder = "SELECT COUNT(*) FROM %s; SELECT COUNT(*) FROM (%s) AS t LIMIT 1"
	c.local.countSite = "store.go:33"
	got := c.RecoverSQL("SELECT COUNT(*) FROM ({{查询主体}} {{分组}}) AS t LIMIT 1", []int{1})
	if got == nil || len(got.Paths) != 1 || !strings.Contains(got.Paths[0].SQL, "SELECT COUNT(*) FROM (\nSELECT a.id") || !strings.Contains(got.Paths[0].Site, "store.go:33") {
		t.Fatal(got)
	}
}
