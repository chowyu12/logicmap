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

func TestHTTPTransportBindings(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeFixture(t, a, map[string]string{"go.mod": "module demo.org/front\nrequire demo.org/transport v1.0.0", ".git/config": "", "main.go": `package front
 import("demo.org/transport";"fmt";"net/http";"net/url")
 func mount(r Router){r.POST("/start",Start)}
 func address(base,path string)string{return fmt.Sprintf("%s/%s",base,path)}
 func Start(){
 base,ok:=cfg["orders.url"]
 transport.Send(address(base,transport.Path)+"?token=secret")
 transport.Send(cfg["full.url"])
 transport.Send("https://host.test/"+runtimeID)
 http.NewRequest("GET","https://unused.test/no",nil)
 u,_:=url.Parse("https://static.test/check")
 u.RawQuery="token=secret"
 http.DefaultClient.Get(u.String())
 cache.Get("/ignore")
 }`})
	writeFixture(t, b, map[string]string{"go.mod": "module demo.org/transport", ".git/config": "", "http.go": `package transport
 import "net/http"
 const Path="search"
 func Send(endpoint string){send(http.MethodPost,endpoint)}
 func send(verb,url string){
 req,_:=http.NewRequestWithContext(ctx,verb,url,nil)
 http.DefaultClient.Do(req)
 }`})
	g := traceHTTP(t, a, b)
	found := map[string]bool{}
	for _, n := range g.Flow.Nodes {
		if r := n.Resource; r != nil && r.System == "HTTP" {
			found[r.Operation+" "+r.BaseKey+r.Host+r.Key] = r.Dynamic
		}
	}
	if len(found) != 4 || !found["POST "] {
		t.Fatal(found)
	}
	for _, v := range []string{"POST orders.url/search", "POST full.url", "GET static.test/check"} {
		if dynamic, ok := found[v]; !ok || dynamic {
			t.Fatal(v, found)
		}
	}
}

func TestClientOrigin(t *testing.T) {
	a := t.TempDir()
	writeFixture(t, a, map[string]string{"go.mod": "module demo.org/front", ".git/config": "", "request.go": `package front
 const host="https://example.test"
 type Worker struct{client *Client}
 func New()*Worker{w:=&Worker{};w.client=NewClient().SetBaseURL(host);return w}
 func mount(r Router){r.POST("/start",Start)}
 func Start(){w:=New();w.Send()}
 func (w *Worker) makeRequest()(*Request,error){r:=w.client.R();return r,nil}
 func (w *Worker) Send(){r,err:=w.makeRequest();r.SetQueryParam("token",secret).Get("/orders")}
 `})
	for _, n := range traceHTTP(t, a).Flow.Nodes {
		if r := n.Resource; r != nil && r.Host == "example.test" && r.Key == "/orders" {
			return
		}
	}
	t.Fatal("missing request host")
}

func TestHTTPFieldBaseAndVerbWrapper(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod": "module demo.org/shop", ".git/config": "",
		"transport/request.go": `package transport
 import "net/http"
 type Method string
 const Read Method="GET"
 const Route="/products"
 func Request(method Method, url string){
 if method==""{method="GET"}
 if method==Read{http.Get(url)}else{http.Post(url,"",nil)}
 }`,
		"web.go": `package shop
 import "demo.org/shop/transport"
 func register(r Router){r.POST("/start",Start)}
 func Start(){
 url:=settings.ServiceURL+transport.Route
 transport.Request(transport.Read,url)
 transport.Request("POST",url)
 }`})
	g := traceHTTP(t, root)
	var ops []string
	for _, n := range g.Flow.Nodes {
		if r := n.Resource; r != nil && r.System == "HTTP" {
			if r.Key != "/products" || r.Host != "" || r.BaseKey != "" || r.BaseField != "ServiceURL" {
				t.Fatal(r)
			}
			ops = append(ops, r.Operation)
		}
	}
	if !slices.Equal(ops, []string{"GET", "POST"}) {
		t.Fatal(ops)
	}
}

func TestHTTPDynamicURLPreservesSiblingRPC(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"route.go": `package web
 import "net/http"
 func register(r Router){r.POST("/start",Handler)}
 func Handler(){Process(req)}
 func Process(input *Payload){download(input.URL);Direct()}
 func download(url string){http.Get(url)}
 `})
	g, err := Trace(roots, TraceOptions{Func: "Handler", Root: -1, Depth: 16, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	rpc, http := false, false
	for _, v := range g.Flow.Nodes {
		rpc = rpc || v.RPC != ""
		http = http || v.Kind == "HTTP"
	}
	if !rpc || !http {
		t.Fatal(g.Flow.Nodes)
	}
}

func TestHTTPAddressesOnly(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"go.mod":                  "module demo.org/client",
		"config/application.yaml": "api:\n  base: https://example.org/v1\n",
		"web.go": `package client
 import "net/http"
 type Config struct{Endpoint string;Settings map[string]string}
 func initConfig(c *Config){
 c.Settings=client.GetConfig("application")
 c.Endpoint,ok=c.Settings["api.base"]
 }
 func Process(){
 http.Get(c.Endpoint+"/orders?token=private")
 http.Get(c.Endpoint+"/orders")
 http.Post(c.Endpoint+"/orders","",nil)
 http.Get("https://cdn.example.org/file#example")
 }
 func register(r Router){r.GET("/orders",Downstream)}
 func Downstream(){db.Query("select id from orders")}
 `})
	g, err := Trace([]string{root}, TraceOptions{Root: -1, Depth: 16, Logic: true, HTTPAddressesOnly: true, Func: "Process"})
	if err != nil {
		t.Fatal(err)
	}
	expected := []HTTPAddress{{"GET", "https://example.org/v1/orders", 2}, {"POST", "https://example.org/v1/orders", 1}, {"GET", "https://cdn.example.org/file", 1}}
	if !slices.Equal(g.HTTPAddresses, expected) {
		t.Fatal(g.HTTPAddresses)
	}
	for _, n := range g.Flow.Nodes {
		if n.HTTP != nil || n.Database != nil || n.Resource != nil && n.Resource.HTTP != nil {
			t.Fatal(n)
		}
	}
}

func TestHTTPBaseExcludesCredentials(t *testing.T) {
	for _, raw := range []string{"https://guest:password@example.org", "https://example.org?secret=value", "https://example.org#private", "https://${HOST}"} {
		if httpBase(raw) != "" {
			t.Fatal("unsafe HTTP base")
		}
	}
}
