package analysis

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestSKUParserFromSource(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module example.org/warehouse", "id.go": `package warehouse
 import "strconv"
 func Vendor(code string)(int,error){
  n,err:=strconv.Atoi(code[:3])
  return n-200,err
 }
 func Unsupported(code string)(int,error){return other(code)}
 `})
	r := newResolver(TraceOptions{Logic: true})
	if _, err := indexScope([]string{root}, r.collect, &r.config); err != nil {
		t.Fatal(err)
	}
	for _, u := range r.dirs {
		r.load(u)
		s := skuRule{}
		if !s.parser(skuFunction(u, "Vendor")) || s.parser(skuFunction(u, "Unsupported")) {
			t.Fatal(s)
		}
		got := s.resolve(TraceOptions{SKU: "2180001"}, nil)
		if got.SupplierID != "18" || s.resolve(TraceOptions{SKU: "12"}, nil).SupplierID != "" {
			t.Fatal(got)
		}
		return
	}
	t.Fatal("no package")
}

func TestSKUConfiguration(t *testing.T) {
	rule := &skuRule{module: "example.org/catalog", namespace: "inventory", prefix: "partition.", idField: "vendor", tableField: "relation", keyItem: "cachePrefix", sep1: "/", sep2: "-", fallback: "fallback", width: 3, offset: -200, bits: 32, examples: map[string]string{"18": "doc_only"}}
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"config.json": `{"sources":[{"namespace":"inventory","configurations":{"partition.west":"{\"vendor\":18,\"relation\":\"west_goods\"}"}},{"namespace":"other","configurations":{"partition.west":"{\"vendor\":18,\"relation\":\"wrong\"}"}},{"configurations":{"cachePrefix":"demo"}}]}`})
	o := TraceOptions{SKU: "2180001", SKUConfig: filepath.Join(root, "config.json")}
	q := &DatabaseQuery{sku: rule, Path: []string{"POST /order", "gRPC · store.Get", "Find"}}
	g := CallGraph{ServiceFlow: &BusinessFlow{Nodes: []FlowNode{{Accesses: []FlowNode{{Database: q}}}}}}
	if err := g.resolveSKU(o); err != nil {
		t.Fatal(err)
	}
	got := g.SKU[0]
	if got.RedisKey != "demo/18-2180001" || got.Table != "west_goods" || got.Candidate != "" || q.Tables[0] != got.Table || len(got.Paths) != 1 || q.Filters[0] != "sku IN ('2180001')" {
		t.Fatalf("%+v", got)
	}
	doc := configDoc{values: map[string]string{"partition.a": `{"vendor":18,"relation":"a"}`, "partition.b": `{"vendor":18,"relation":"b"}`}}
	if conflict := rule.resolve(o, []configDoc{doc}); conflict.Table != "" || conflict.Candidate != "" || conflict.Issue == "" {
		t.Fatal(conflict)
	}
}

func TestSKULiveMaskedAndResolved(t *testing.T) {
	s := skuRule{module: "example.org/site", namespace: "inventory", prefix: "shard.", idField: "vendor", tableField: "data", keyItem: "cache", sep1: ":", sep2: ":", width: 2, bits: 32, examples: map[string]string{"12": "doc_only"}}
	run := &liveRun{summary: &LiveSummary{Mappings: map[string]*ServiceMapping{s.module: {Application: "shop"}}}, snapshot: &routeSnapshot{docs: []configDoc{{module: s.module, skuPrefixes: map[string]string{"cache": "active"}}}}}
	o := TraceOptions{SKU: "120088", live: run}
	p := testProvider(t, `{"data":{"rows":[{"key":"shard.test","value":"***"}]}}`)
	run.profile.Shards = &p
	a := s.resolve(o, nil)
	if a.Table != "" || a.Candidate != "doc_only" || a.RedisKey != "active:12:120088" || !strings.Contains(a.Issue, "脱敏") {
		t.Fatal(a)
	}
	p = testProvider(t, `{"data":{"rows":[{"key":"shard.test","value":"{\"vendor\":12,\"data\":\"live_table\"}"}]}}`)
	b := s.resolve(o, nil)
	if b.Table != "live_table" || b.Candidate != "" || b.Issue != "" {
		t.Fatal(b)
	}
	if _, err := Trace(nil, TraceOptions{SKU: "9' OR 1=1"}); err == nil {
		t.Fatal("accepted non-digits")
	}
}

func TestSKUBatch(t *testing.T) {
	rule := &skuRule{width: 3, bits: 32, offset: -200, cacheMethod: "readBatch", keyItem: "prefix", namespace: "stock", prefix: "part.", idField: "seller", tableField: "name", sep1: ":", sep2: "/"}
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"config.json": `{"namespace":"stock","configurations":{"part.a":"{\"seller\":18,\"name\":\"goods_a\"}","part.b":"{\"seller\":19,\"name\":\"goods_b\"}","prefix":"cache"}}`})
	run := func(hit string) ([]SKUTrace, *DatabaseQuery) {
		q := &DatabaseQuery{sku: rule, Path: []string{"GET /items", "gRPC · Stock.Get", "Lookup", "Find"}}
		g := CallGraph{Flow: &BusinessFlow{Nodes: []FlowNode{{Database: q}, {Database: q}}}}
		if err := g.resolveSKU(TraceOptions{SKU: "21801，21901\n21802 21802", SKUHit: hit, SKUConfig: filepath.Join(root, "config.json")}); err != nil {
			t.Fatal(err)
		}
		if len(g.SKU) != 2 || len(g.SKU[0].Paths) != 1 {
			t.Fatal(g.SKU)
		}
		return g.SKU, q
	}
	groups, q := run("")
	a, b := groups[0], groups[1]
	if a.Table != "goods_a" || b.Table != "goods_b" || a.Items[1].RedisKey != "cache:18/21802" || b.RedisKey != "cache:19/21901" || a.Filter != "sku IN ('21801', '21802', '21802')" || len(q.Filters) != 2 || len(a.Paths[0].Branches()) != 2 {
		t.Fatal(groups, q)
	}
	groups, q = run("21801,21901")
	a, b = groups[0], groups[1]
	if len(q.Tables) != 1 || q.Tables[0] != "goods_a" || strings.Contains(q.Filters[0], "21801") || b.Filter != "" || len(b.Paths[0].MissSteps) > 0 || strings.Contains(strings.Join(a.Paths[0].HitSteps, " "), "Find") || !strings.Contains(strings.Join(a.Paths[0].MissSteps, " "), "Find") {
		t.Fatal(groups, q)
	}
	_, q = run("21801,21901,21802")
	if len(q.Tables)+len(q.Filters) != 0 || !strings.Contains(q.summary(), "跳过") {
		t.Fatal(q)
	}
	rule.cacheMethod = ""
	groups, q = run("21801,21901")
	if groups[0].Simulated || len(q.Tables) != 2 || len(groups[0].Paths[0].HitSteps) > 0 {
		t.Fatal(groups, q)
	}
}

func TestSKUInputValidation(t *testing.T) {
	for _, o := range []TraceOptions{{SKU: "123,4x"}, {SKU: "123", SKUHit: "124"}, {SKUHit: "123"}, {SKU: strings.Repeat("1,", 1001)}, {SKU: "， "}} {
		if _, _, err := skuInputs(o); err == nil {
			t.Fatal(o)
		}
	}
}

func TestCacheMissGuardBindsQuery(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module example.org/catalog", "store.go": `package catalog
 func Query(items []string) {
  _, pending := read(items)
  if len(pending)==0 { return }
  where:=build(pending)
  find(where)
  unrelated(items)
 }`})
	r := newResolver(TraceOptions{Logic: true})
	if _, err := indexScope([]string{root}, r.collect, &r.config); err != nil {
		t.Fatal(err)
	}
	for _, u := range r.dirs {
		r.load(u)
		m := skuFunction(u, "Query")
		if m == nil {
			continue
		}
		pos := map[string]token.Pos{}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				pos[ident(c.Fun)] = c.Lparen
			}
			return true
		})
		if !cacheMissGuard(m, pos["read"], pos["find"]) || cacheMissGuard(m, pos["read"], pos["unrelated"]) {
			t.Fatal(pos)
		}
		return
	}
	t.Fatal("missing method")
}
