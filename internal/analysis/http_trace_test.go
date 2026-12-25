package analysis

import (
	"slices"
	"strings"
	"testing"
)

func httpCaller(t *testing.T, route string) string {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module demo.org/front", ".git/config": "", "web.go": `package front
 import "net/http"
 func register(router Router){router.POST("/start", Start)}
 func Start(){http.Get("https://demo.invalid` + route + `?secret=omit")}
 `})
	return root
}
func traceHTTP(t *testing.T, roots ...string) CallGraph {
	t.Helper()
	g, err := Trace(roots, TraceOptions{Logic: true, HTTPMethod: "POST", URL: "/start", Repo: 0, Root: -1, Depth: 12})
	if err != nil {
		t.Fatal(err)
	}
	return g
}
func TestHTTPGoRegistration(t *testing.T) {
	a := httpCaller(t, "/stock")
	b := t.TempDir()
	files := map[string]string{"go.mod": "module demo.org/back", ".git/config": "", "server.go": `package back
 func mount(r Router){r.GET("/stock", Stock);r.POST("/stock", Add)}
 func Stock(){read()}
 func read(){db.Query("select id from inventory")}
 func Add(){db.Query("select id from unrelated")}`}
	writeFixture(t, b, files)
	g := traceHTTP(t, a, b)
	if g.ServiceFlow == nil {
		t.Fatal(g.Flow)
	}
	hits := 0
	for _, node := range g.ServiceFlow.Nodes {
		if node.HTTP != nil {
			hits++
			if node.HTTP.Handler != "Stock" || len(node.Accesses) != 1 || node.Accesses[0].Database.Tables[0] != "inventory" {
				t.Fatal(node.HTTP)
			}
		}
	}
	if hits != 1 {
		t.Fatal(hits)
	}
	c := t.TempDir()
	writeFixture(t, c, files)
	g = traceHTTP(t, a, b, c)
	for _, n := range g.Flow.Nodes {
		if n.Resource != nil && n.Resource.HTTP != nil {
			if n.Resource.HTTP.Handler != "" || !strings.Contains(n.Resource.HTTP.Note, "多个") {
				t.Fatal(n)
			}
			return
		}
	}
	t.Fatal("expected ambiguous HTTP path")
}
func TestPHPControllerChain(t *testing.T) {
	a := httpCaller(t, "/mobile/catalog/lookup-item")
	b, c := t.TempDir(), t.TempDir()
	writeFixture(t, b, map[string]string{
		".git/config":     "",
		"config/main.php": `<?php return ['mobile'=>['class'=>'app\modules\catalog\Module']];`,
		"controllers/CatalogController.php": `<?php namespace app\modules\catalog\controllers;
 use domain\Store as Repo;
 class CatalogController {
 function actionLookupItem(){ $repo=new Repo();return $repo->read();}
 function actionOther(){ db()->query("select id from unrelated"); }
 }`,
	})
	writeFixture(t, c, map[string]string{
		".git/config":        "",
		"config/db/shop.php": `<?php return ['tablePrefix'=>'z_'];`,
		"Store.php":          `<?php namespace domain; class Store extends BaseStore {}`,
		"BaseStore.php": `<?php namespace domain;
 class BaseStore {
 function read(){ $sql='select x from products left join prices on prices.id=products.id';
 db()->createCommand($sql)->queryAll();
 return Stock::find()->leftJoin('depots','depots.id=stock.id')->all(); }
 }`,
		"Stock.php": `<?php namespace domain;
 class Stock { static function tableName(){return '{{%items}}';}
 static function getDb(){return Service::app()->get('shop');} }`,
	})
	g := traceHTTP(t, a, b, c)
	if g.ServiceFlow == nil {
		t.Fatal("missing HTTP flow")
	}
	for _, node := range g.ServiceFlow.Nodes {
		if node.HTTP == nil {
			continue
		}
		var tables []string
		for _, n := range node.Accesses {
			tables = append(tables, n.Database.Tables...)
		}
		slices.Sort(tables)
		if !slices.Equal(tables, []string{"depots", "prices", "products", "z_items"}) || !node.Candidate {
			t.Fatal(tables, node.HTTP)
		}
		return
	}
	t.Fatal("no PHP implementation")
}

func TestHTTPConfiguredFallback(t *testing.T) {
	a, b, c := t.TempDir(), t.TempDir(), t.TempDir()
	writeFixture(t, a, map[string]string{".git/config": "", "go.mod": "module demo.org/front", "front.go": `package front
 import "net/http"
 func mount(r Router){r.POST("/start",Start)}
 func Start(){http.Get(config["gateway.base"]+"/mobile"+"/catalog/balance")}`})
	writeFixture(t, b, map[string]string{".git/config": "", "config/main.php": `<?php return ['mobile'=>['class'=>'app\modules\catalog\Module']];`,
		"CatalogController.php": `<?php namespace app\modules\catalog\controllers;
 class CatalogController {
 function actionBalance(){return self::send(self::path('balance'));}
 static function path($key){$routes=['balance'=>'/ledger'];return $routes[$key];}
 static function send($url){return $http->post($url);}
 }`})
	writeFixture(t, c, map[string]string{".git/config": "", "go.mod": "module demo.org/back", "ledger.go": `package ledger
 func mount(r Router){r.POST("/ledger",Ledger)}
 func Ledger(){db.Query("SELECT amount FROM payments")}`})
	g := traceHTTP(t, a, b, c)
	if g.ServiceFlow != nil {
		for _, n := range g.ServiceFlow.Nodes {
			if h := n.HTTP; h != nil && strings.Contains(h.Note, "gateway.base") && strings.Contains(h.Note, "POST /ledger") && len(h.Queries) == 1 && slices.Contains(h.Queries[0].Tables, "payments") {
				return
			}
		}
	}
	t.Fatal("missing configured PHP to Go trace")
}
