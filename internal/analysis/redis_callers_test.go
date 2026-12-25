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
		g, err := RedisCallers(roots, RedisTarget{key, prefix, access})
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
