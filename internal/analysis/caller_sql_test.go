package analysis

import (
	"slices"
	"strings"
	"testing"
)

func TestCallerSQLBoundBySite(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, map[string]string{"go.mod": "module shops", "main.go": `package shop
 import "fmt"
 import "github.com/jmoiron/sqlx"
 type Store struct{}
 func(s *Store) Load(ctx Context,dst any,statement string,args ...any){s.db.SelectContext(ctx,dst,statement,args...)}
 func run(query string){s:=&Store{};s.Load(ctx,&rows,query)}
 func first(){run("SELECT a.id, b.title FROM items a LEFT JOIN brands b ON b.id=a.brand_id WHERE a.id=?")
 run("SELECT email FROM buyers WHERE active=1")}
 func second(){q, args, err:=sqlx.In("SELECT code FROM parts WHERE id IN (?)", ids);run(q)}
 func third(){run(fmt.Sprintf("SELECT id FROM %s WHERE user_id=?", input.Table))}
 func fourth(){s:=&Store{};s.Load(ctx,&rows,"SELECT qty FROM stock WHERE ref=?","SELECT * FROM unrelated")}
 func dynamic(table string){query:=fmt.Sprintf("SELECT id FROM %s WHERE tag=?",table);run(query)}
 func fifth(){dynamic("labels")}
 func mount(r Router){r.GET("/a",first);r.GET("/b",second);r.GET("/c",third);r.GET("/d",fourth);r.GET("/e",fifth)}
 `})
	g, err := Callers([]string{dir}, "", TraceOptions{Func: "(*Store).Load", Root: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Matches) != 6 || g.DistinctRoutes != 5 {
		t.Fatalf("got %d paths for %d routes", len(g.Matches), g.DistinctRoutes)
	}
	want := map[string]string{"items": "/a", "brands": "/a", "buyers": "/a", "parts": "/b", "表名未确认": "/c", "stock": "/d", "labels": "/e"}
	for _, group := range g.TableGroups {
		if len(group.Paths) != 1 || group.Routes != 1 {
			t.Fatal(group)
		}
		p := g.Matches[group.Paths[0]]
		q := p.Query
		if p.Path != want[group.Table] {
			t.Fatalf("%s: %s %+v", p.Path, group.Table, q)
		}
		delete(want, group.Table)
		if group.Table == "表名未确认" {
			continue
		}
		if len(q.Filters) == 0 || len(q.Columns) == 0 || q.SQL == "" || strings.Contains(q.SQL, "unrelated") {
			t.Fatal(q)
		}
		if p.Path == "/d" && q.SQLKind != "源码 SQL" {
			t.Fatal(q)
		}
		if group.Table == "items" && (!slices.Contains(q.Tables, "brands") || len(q.Columns) != 2 || len(q.Rules) == 0) {
			t.Fatal(q)
		}
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
}
func TestCallerSQLAfterRPC(t *testing.T) {
	roots, o := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 func mount(r Router){r.GET("/one",Direct)}`})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 import "strings"
 type Executor struct{}
 func New()*Executor{return &Executor{}}
 func (e *Executor) Read(){ var b strings.Builder; b.WriteString("SELECT amount FROM invoices ");b.WriteString("WHERE id = ?");fetch(b.String())}
 func fetch(sql string){db.QueryContext(ctx,sql,id)}`})
	o.Func = "fetch"
	g, err := Callers(roots, "", o)
	if err != nil || len(g.TableGroups) != 1 || g.TableGroups[0].Table != "invoices" || !slices.ContainsFunc(g.Matches[0].Edges, func(e CallEdge) bool { return e.RPC != "" }) {
		t.Fatalf("%v %+v", err, g.TableGroups)
	}
}

func TestSQLTemplateAndFiltering(t *testing.T) {
	q := &DatabaseQuery{Tables: []string{"events"}, Columns: []string{"id", "created"}, Filters: []string{"id · 等于传入值", "created · 第 1 项为起点，第 2 项为终点，包含边界"}, defaultAnd: true, Order: "默认按 id 降序", Pagination: "偏移"}
	queryTemplate(q)
	if !strings.Contains(q.SQL, "WHERE id = ?\n  AND created BETWEEN ? AND ?\nORDER BY id DESC\nLIMIT ? OFFSET ?") || !strings.Contains(q.SQLKind, "示例") {
		t.Fatal(q.SQL)
	}
	g := CallerReport{Matches: []CallerPath{{Path: "/x", Query: &DatabaseQuery{}}, {Path: "/events", Query: q}}}
	g.groupSQL()
	if !g.SelectTableGroup("events") || g.Matches[0].Path != "/events" || g.TableGroups[0].Paths[0] != 0 || g.DistinctRoutes != 1 {
		t.Fatal(g)
	}
}
