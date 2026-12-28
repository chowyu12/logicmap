package analysis

import (
	"go/ast"
	"regexp"
	"strings"

	sql "github.com/xwb1989/sqlparser"
)

// Resource is a source-backed client boundary. Key is an expression if its
// value depends on input. Never evaluate code or include a write payload.
type Resource struct {
	Address                     string `json:",omitempty"`
	origin                      string
	Instance                    string `json:",omitempty"`
	switchKey, switchWant       string
	Host                        string `json:",omitempty"`
	endpoint                    bool
	BaseField                   string          `json:",omitempty"`
	BaseKey                     string          `json:",omitempty"`
	HTTP                        *HTTPResolution `json:",omitempty"`
	Conditional                 bool            `json:",omitempty"`
	Client                      string          `json:",omitempty"`
	System, Operation, Key, TTL string
	Dynamic                     bool   `json:",omitempty"`
	Prefix                      string `json:",omitempty"`
	Path                        []string
	Site                        Location
}

func (r Resource) summary() string {
	action := map[string]string{"GET": "读取", "SET": "写入", "SETNX": "不存在时写入", "HGET": "读取哈希字段", "HSET": "写入哈希字段", "HGETALL": "读取哈希", "DEL": "删除", "EXISTS": "检查是否存在", "EXPIRE": "设置过期时间", "INCR": "递增", "MGET": "批量读取", "EVAL": "执行脚本", "EVALSHA": "按摘要执行脚本", "MSETEX": "批量写入", "MSET": "批量写入", "ZADD": "写入有序集合", "LPUSH": "写入队列", "SADD": "写入集合", "GetObject": "下载对象", "PutObject": "上传对象", "DeleteObject": "删除对象"}[r.Operation]
	if r.System == "对象存储" {
		return action + " · " + strings.TrimPrefix(r.Key, "&")
	}
	if r.System == "HTTP" {
		if r.Address != "" {
			return "请求外部 HTTP 服务 · " + r.Operation + " " + r.Address
		}
		address := r.Key
		if address == "" {
			address = r.BaseKey
		}
		if address == "" {
			address = "运行时地址未确定"
		}
		if r.BaseField != "" {
			address += " · 主机待确认（" + r.BaseField + "）"
		}
		return strings.TrimSpace("请求外部 HTTP 服务 · " + r.Operation + " " + address)
	}
	if action == "" {
		action = r.Operation
	}
	label := r.System
	if r.Instance != "" {
		label += " " + r.Instance + " ·"
	}
	text := action + " " + label + " " + r.Key
	if r.TTL != "" {
		text += "，过期参数 " + r.TTL
	}
	return strings.TrimSpace(text)
}
func (r *Resource) resolveKey(scope redisScope, c *ast.CallExpr) {
	m := scope.m
	k := keyOffset(m, c)
	if r.Operation == "EVAL" || r.Operation == "EVALSHA" {
		// Infra Utils accepts context, script, keys and arguments. Never include the script.
		r.Key = "动态键集合"
		r.Dynamic = true
		if keys := batchKeys(m, c.Args[2]); len(keys) > 0 {
			key := scope.key(keys[0], 0)
			if len(key) > 0 && key[0] != "" {
				r.Key = key.display()
				r.Prefix = key[0]
				r.Dynamic = len(key) > 1 || len(keys) > 1
				r.Conditional = scope.state.conditional
				if len(keys) > 1 {
					r.Key += "（首个键，另有动态参数）"
				}
			}
		}
		return
	}
	if r.Operation == "MSETEX" {
		r.Key = "批量动态键"
		r.Dynamic = true
		if len(c.Args) == 3 {
			r.TTL = scope.expiry(c.Args[2], 0) + " 秒"
		}
		return
	}
	expr := c.Args[k]
	switch r.Operation {
	case "MGET", "DEL", "UNLINK", "EXISTS":
		if keys := batchKeys(m, expr); len(keys) == 1 {
			expr = keys[0]
		}
	}
	key := scope.key(expr, 0)
	r.Conditional = scope.state.conditional
	r.Key = key.display()
	if len(key) > 1 {
		r.Dynamic = true
		r.Prefix = key[0]
	}
	if strings.Join(key, "") == "" {
		r.Key = m.src.text(c.Args[k])
	}
	if ttl := expiryArg(r.Operation, c.Args[k:]); ttl != nil {
		r.TTL = scope.expiry(ttl, 0)
	}
}

func (b *flowBuilder) clientAt(i int, c *ast.CallExpr) *Resource {

	m := b.methods[i]
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil
	}
	name := sel.Sel.Name
	receiver := strings.ToLower(shortName(sel.X))
	origin := strings.ToLower(m.src.imports[ident(sel.X)])
	infraRedis := false
	// A client alias can be arbitrary. Resolve typed parameters and receiver
	// fields even if the client package itself isn't in the workspace.
	addType := func(f *source, t ast.Expr) {
		if v, ok := bare(t).(*ast.SelectorExpr); ok {
			pkg := f.imports[ident(v.X)]
			origin += " " + strings.ToLower(pkg)
			if x := infraImport.FindStringSubmatch(pkg); x != nil && x[1] == "redis" {
				infraRedis = true
			}
		}
	}
	if id := ident(sel.X); id != "" {
		if _, ok := redisOps[strings.ToUpper(name)]; ok && !strings.Contains(receiver, "redis") {
			scope := redisScope{m: m}
			if at, val := scope.resolve(sel.X); val != nil {
				if ctor, ok := val.(*ast.CallExpr); ok {
					addType(at.m.src, ctor.Fun)
				} else {
					addType(at.m.src, val)
				}
			}
		}
		for _, p := range m.decl.Type.Params.List {
			for _, n := range p.Names {
				if n.Name == id {
					addType(m.src, p.Type)
				}
			}
		}
	}
	if field, ok := sel.X.(*ast.SelectorExpr); ok && m.decl.Recv != nil {
		recv := m.decl.Recv.List[0]
		if len(recv.Names) > 0 && ident(field.X) == recv.Names[0].Name {
			if v, ok := m.src.fields[ident(recv.Type)][field.Sel.Name]; ok {
				addType(v.file, v.expr)
			}
		}
	}
	for _, e := range b.calls[i][c.Lparen] {
		origin += " " + strings.ToLower(b.methods[e.To].src.name)
	}
	r := &Resource{Operation: name, Site: m.src.loc(c, name)}
	switch name {
	case "GetObject", "PutObject", "DeleteObject":
		evidence := strings.ToLower(m.src.name + " " + origin + " " + receiver)
		if !strings.Contains(evidence, "oss") && !strings.Contains(evidence, "s3") && !strings.Contains(evidence, "storage") {
			return nil
		}
		r.System = "对象存储"
		switch {
		case strings.Contains(origin, "aliyun/") && strings.Contains(origin, "oss"):
			r.Client = "阿里云 OSS"
		case strings.Contains(origin, "aws-sdk-go") && strings.Contains(origin, "/s3"):
			r.Client = "Amazon S3"
		default:
			if receiver != "client" && receiver != "" {
				r.Client = shortName(sel.X)
			}
		}
		for _, a := range c.Args {
			if obj, ok := bare(a).(*ast.CompositeLit); ok {
				for _, x := range obj.Elts {
					if kv, ok := x.(*ast.KeyValueExpr); ok && ident(kv.Key) == "Key" {
						r.Key = m.src.text(kv.Value)
					}
				}
			}
		}
		return r
	}
	if b.graph != nil {
		for _, dep := range b.graph.Framework {
			if dep.Function == i && dep.pos == c.Lparen && dep.Kind == "Redis" && !dep.Candidate {
				r.Instance = dep.Instance
				infraRedis = true
				switch name {
				case "HMGetReturnMap":
					name = "HMGet"
				case "MGetReturnMap":
					name = "MGet"
				case "MSetEXLimit1000":
					if len(c.Args) != 3 {
						return nil
					}
					r.System, r.Client, r.Operation = "Redis", dep.Field, "MSETEX"
					return r
				}
			}
		}
	}
	if infraRedis && (name == "Eval" || name == "EvalSha" || name == "EvalSHA") && len(c.Args) >= 3 {
		r.System, r.Client, r.Operation = "Redis", shortName(sel.X), strings.ToUpper(name)
		return r
	}
	if r.Instance == "" && !strings.Contains(receiver, "redis") && !strings.Contains(origin, "redis") {
		return nil
	}
	op := strings.ToUpper(name)
	if _, ok := redisOps[op]; !ok {
		return nil
	}
	k := keyOffset(m, c)
	if k >= len(c.Args) {
		return nil
	}
	r.System = "Redis"
	if receiver != "redis" {
		r.Client = shortName(sel.X)
	}
	r.Operation = op
	return r
}
func keyOffset(m *method, c *ast.CallExpr) int {
	k := 0
	if len(c.Args) > 1 {
		arg := strings.ToLower(shortName(c.Args[0]))
		ctx := false
		if call, ok := c.Args[0].(*ast.CallExpr); ok {
			arg = strings.ToLower(shortName(call.Fun))
		}
		for _, p := range m.decl.Type.Params.List {
			if shortName(p.Type) == "Context" {
				for _, n := range p.Names {
					if n.Name == ident(c.Args[0]) {
						ctx = true
					}
				}
			}
		}
		if ctx || arg == "ctx" || arg == "context" || arg == "background" || arg == "todo" {
			k++
		}
	}
	return k
}

var batchSQL = regexp.MustCompile("(?i)^insert\\s+into\\s+([`a-z0-9_.]+)\\s*$")

func queryFromSQL(s string, batch bool) *DatabaseQuery {
	if hit := infraUpdate.FindStringSubmatch(s); hit != nil {
		return &DatabaseQuery{Tables: []string{hit[1]}, Operation: "更新", Rules: []string{"更新列由传入的映射决定，筛选条件运行时拼接"}}
	}
	if q := literalQuery(s); q != nil {
		if st, err := sql.Parse(s); err == nil {
			if sel, ok := st.(*sql.Select); ok && len(sel.From) > 1 {
				for _, expr := range sel.From[1:] {
					if alias, ok := expr.(*sql.AliasedTableExpr); ok {
						if t, ok := alias.Expr.(sql.TableName); ok {
							q.Tables = append(q.Tables, sql.String(t))
						}
					}
				}
			}
		}
		return q
	}
	if batch {
		if v := batchSQL.FindStringSubmatch(s); v != nil {
			return &DatabaseQuery{Operation: "批量写入", Tables: []string{strings.ReplaceAll(v[1], "`", "")}}
		}
	}
	st, err := sql.Parse(s)
	if err != nil {
		return nil
	}
	q := &DatabaseQuery{}
	var table sql.TableName
	switch v := st.(type) {
	case *sql.Insert:
		table = v.Table
		q.Operation = "写入"
		for _, col := range v.Columns {
			q.Writes = append(q.Writes, col.String())
		}
	case *sql.Update:
		q.Operation = "更新"
		for _, x := range v.Exprs {
			q.Writes = append(q.Writes, x.Name.Name.String())
		}
		if v.Where != nil {
			q.Filters = []string{sql.String(v.Where.Expr)}
		}
	case *sql.Delete:
		q.Operation = "删除"
		if v.Where != nil {
			q.Filters = []string{sql.String(v.Where.Expr)}
		}
	default:
		return nil
	}
	if table.IsEmpty() {
		sql.Walk(func(n sql.SQLNode) (bool, error) {
			if a, ok := n.(*sql.AliasedTableExpr); ok && table.IsEmpty() {
				table, _ = a.Expr.(sql.TableName)
			}
			return table.IsEmpty(), nil
		}, st)
	}
	if table.IsEmpty() {
		return nil
	}
	q.Tables = []string{strings.ReplaceAll(sql.String(table), "`", "")}
	return q
}

func (b *flowBuilder) discoverResources(mark func(int)) {
	b.resources = map[dbSite]*Resource{}
	b.discoverHTTP(mark)
	cache := map[*unit]*dbBindings{}
	for i, m := range b.methods {
		if strings.HasSuffix(m.src.path, ".pb.go") {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				r := b.clientAt(i, c)
				if r != nil {
					b.resources[dbSite{i, c.Lparen}] = r
					mark(i)
				}
			}
			return true
		})
		body := m.src.text(m.decl.Body)
		if !strings.Contains(body, "Query") && !strings.Contains(body, "Get") && !strings.Contains(body, "Select") && !strings.Contains(body, "Exec") && !strings.Contains(body, "Prepare") && !strings.Contains(body, "Raw") {
			continue
		}
		u := m.src.unit
		if cache[u] == nil {
			cache[u] = bindings(u)
		}
		scan := func(params map[string]string, edge *CallEdge) {
			scanStatements(m, cache[u], params, func(c *ast.CallExpr, s string) {
				site := dbSite{i, c.Lparen}
				if b.queries[site] != nil {
					return
				}
				if edge != nil {
					site = dbSite{edge.From, edge.pos}
					if b.queries[site] != nil {
						return
					}
				}
				q := queryFromSQL(s, shortName(c.Fun) == "PrepareBatch")
				if q == nil {
					return
				}
				if strings.Contains(strings.ToLower(m.src.name), "clickhouse") {
					q.Engine = "ClickHouse"
				}
				q.evidence(m, c, "执行 SQL")
				q.response(b.graph.API)
				b.queries[site] = q
				mark(site.id)
			}, nil)
		}
		scan(nil, nil)
		// Bind parameterized SQL wrappers at the call site, never globally.
		if !strings.Contains(body, "%s") && !strings.Contains(body, "PrepareBatch") {
			continue
		}
		for _, e := range b.graph.Edges {
			if e.To != i || len(b.calls[e.From][e.pos]) != 1 {
				continue
			}
			caller := b.methods[e.From]
			ast.Inspect(caller.decl.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok || c.Lparen != e.pos {
					return true
				}
				args := map[string]string{}
				k := 0
				for _, p := range m.decl.Type.Params.List {
					for _, name := range p.Names {
						if k < len(c.Args) && ident(p.Type) == "string" {
							if val := sqlArgument(caller, c.Args[k]); val != "" {
								args[name.Name] = val
							}
						}
						k++
					}
				}
				if len(args) > 0 {
					scan(args, &e)
				}
				return false
			})
		}
	}
}
