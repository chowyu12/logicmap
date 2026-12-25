package analysis

import "testing"

func TestRedisReverse(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 import kv "github.com/redis/go-redis/v9"
 func mount(r Router){r.GET("/catalog",Direct);r.POST("/write",Save);r.GET("/other",Other)}
 func Save(){store("orders:latest",7 * 24 * time.Hour);headers.Get("orders:latest")}
 func Other(){store("other",0)}
 func store(k string,t time.Duration){put(k,t)}
 func put(k string,t time.Duration){cache:=kv.NewClient(options);cache.Set(context.Background(),k,payload,t)}
 `})
	writeFixture(t, roots[2], map[string]string{"deep/keys.go": `package business
 const prefix string="orders:"`, "deep/impl.go": `package business
 import cache "github.com/redis/go-redis/v9"
 type Executor struct{kv *cache.Client}
 func New()*Executor{return &Executor{}}
 func(e *Executor)Read(){
 key:=prefix+"latest"
 e.kv.Get(ctx,key)
 e.kv.MGet(ctx,"unrelated","orders:extra")
 e.kv.MSet(ctx,"unrelated","orders:payload","orders:last",value)
 e.kv.Get(ctx,fmt.Sprintf("item:%s:end",req.ID))
 e.kv.Expire(ctx,key,30*time.Minute)
 }
 `})
	query := func(key, prefix, access string, n int) CallerReport {
		t.Helper()
		g, err := RedisCallers(roots, RedisTarget{Key: key, Prefix: prefix, Access: access})
		if err != nil || len(g.Matches) != n {
			t.Fatalf("%s %s %s: %v, matches %d, expected %d", key, prefix, access, err, len(g.Matches), n)
		}
		return g
	}
	g := query("orders:latest", "", "", 3)
	if g.MatchedAPIs != 2 {
		t.Fatal(g.MatchedAPIs)
	}
	for _, p := range g.Matches {
		a := p.Redis
		if a.Key != "orders:latest" || a.Candidate {
			t.Fatal(a)
		}
		switch a.Operation {
		case "SET":
			if p.Path != "/write" || a.Expiry != "7 天" || len(p.Nodes) != 3 {
				t.Fatal(p, a)
			}
		case "GET", "EXPIRE":
			rpc := false
			for _, e := range p.Edges {
				if e.RPC == "demo.Catalog.Read" {
					rpc = true
				}
			}
			if !rpc || p.Path != "/catalog" || a.Operation == "EXPIRE" && a.Expiry != "30 分钟" {
				t.Fatal(p, a)
			}
		default:
			t.Fatal(a)
		}
	}
	query("", "orders:", "read", 2)
	query("", "orders:", "write", 3)
	query("orders:payload", "", "", 0)
	query("Orders:latest", "", "", 0)
	query("item:123", "", "", 0)
	if !query("item:123:end", "", "", 1).Matches[0].Candidate {
		t.Fatal("dynamic key")
	}
	if query("other", "", "", 1).Matches[0].Redis.Expiry != "不过期" {
		t.Fatal("zero TTL")
	}
	for _, bad := range []RedisTarget{{}, {Key: "a", Prefix: "b"}, {Prefix: "a", Access: "bad"}} {
		if _, err := RedisCallers(roots, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestRedisRequestBinding(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 import api "example.org/contract/v2"
 func mount(r Router){r.GET("/red",Red);r.GET("/blue",Blue)}
 func Red(){request:=&api.Request{Key:"red"};api.NewCatalogClient(nil).Read(ctx,request)}
 func Blue(){api.NewCatalogClient(nil).Read(ctx,&api.Request{Key:"blue"})}
 `})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 type Executor struct{}
 func New()*Executor{return &Executor{}}
 func (e *Executor)Read(ctx context.Context,req *Request){fetch(req)}
 func fetch(req *Request){redis.Get(ctx,makeKey(req.GetKey()))}
 func makeKey(name string)string{return fmt.Sprintf("tenant:%s",name)}
 `})
	for _, color := range []string{"red", "blue"} {
		g, err := RedisCallers(roots, RedisTarget{Key: "tenant:" + color})
		if err != nil || len(g.Matches) != 1 || g.Matches[0].Path != "/"+color || g.Matches[0].Redis.Candidate || len(g.Matches[0].Nodes) != 3 {
			t.Fatalf("%v: %+v", err, g.Matches)
		}
	}
}

func TestRedisConstructors(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 import "strconv"
 import "strings"
 import worker "example.org/worker/deep"
 func mount(r Router){r.GET("/find",Find)}
 func Find(){
 keys:=make([]string,0)
 for _,v:=range ids{key:=worker.Build(v);keys=append(keys,key)}
 redis.MGet(ctx,keys...)
 redis.Get(ctx,worker.Build(42))
 redis.Get(ctx,config["service.cache"])
 redis.Get(ctx,defaultKey()+":item")
 redis.Get(ctx,fmt.Sprintf("%s:%s",req.Group,req.ID))
 k:=""
 if req.ID!=""{k="guard:"+req.ID}
 if k!=""{redis.Set(ctx,k,payload,0)}
 redis.Get(ctx,fmt.Sprintf("sku:%d",123))
 }
 func defaultKey()string{
 k,ok:=config["product.prefix"]
 if !ok{k="fallback"}
 return k
 }
 `})
	writeFixture(t, roots[2], map[string]string{"deep/impl.go": `package business
 import "strings"
 import "strconv"
 func Build(id int)string{
 b:=strings.Builder{}
 b.WriteString("stock:")
 b.WriteString(strconv.Itoa(id))
 return b.String()
 }
 `})
	for key, n := range map[string]int{"stock:42": 2, "fallback:item": 1, "service.cache": 0, "sku:124": 0, "sku:123": 1, "guard:5": 1, "other:thing": 0} {
		g, err := RedisCallers(roots, RedisTarget{Key: key})
		if err != nil || len(g.Matches) != n || g.UnknownKeys != 2 {
			t.Fatalf("%s: %v: matches=%+v issues=%+v", key, err, g.Matches, g.RedisIssues)
		}
		if key == "fallback:item" && (!g.Matches[0].Redis.Candidate || g.Matches[0].Redis.Evidence == "") {
			t.Fatal("default must remain conditional")
		}
	}
}

func TestRedisBoundDefaults(t *testing.T) {
	roots, _ := traceFixture(t)
	writeFixture(t, roots[0], map[string]string{"routes.go": `package web
 func mount(r Router){r.GET("/default",Default);r.GET("/specific",Specific);r.GET("/unknown",UnknownSource)}
 func Default(){read("")}
 func Specific(){read("other")}
 func UnknownSource(){read(req.Source)}
 func read(prefix string){
 if prefix==""{prefix="default"}
 redis.Get(ctx, prefix+"_"+req.ID)
 }
 `})
	g, err := RedisCallers(roots, RedisTarget{Prefix: "default_"})
	if err != nil || g.MatchedAPIs != 2 {
		t.Fatal(err, g.Matches)
	}
	for _, p := range g.Matches {
		if p.Path == "/specific" || p.Path == "/unknown" && p.Redis.Evidence == "" {
			t.Fatal(p.Redis)
		}
	}
}
