package analysis

import (
	"fmt"
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

type RedisTarget struct {
	Key, Prefix, Access string
	ConfigKey           string `json:",omitempty"`
	Env                 string `json:",omitempty"`
	Source              string `json:"-"`
	configs             *redisConfigs
}
type RedisAccess struct {
	Configs                     []ConfigRef `json:",omitempty"`
	Evidence                    string      `json:",omitempty"`
	Key, Operation, TTL, Expiry string
	Read, Write, Candidate      bool
	Site                        Location
	Clients                     []Location
}

func RedisCallers(paths []string, t RedisTarget) (CallerReport, error) {
	count := 0
	for _, v := range []string{t.Key, t.Prefix, t.ConfigKey} {
		if v != "" {
			count++
		}
	}
	if count != 1 || (t.Access != "" && t.Access != "read" && t.Access != "write") {
		return CallerReport{}, fmt.Errorf("请指定一个非空 -redis-key、-redis-prefix 或 -redis-config，-access 仅支持 read 或 write")
	}
	configs, err := newRedisConfigs(paths, t)
	if err != nil {
		return CallerReport{}, err
	}
	t.configs = configs
	return callers(paths, "", TraceOptions{Root: -1, Repo: -1}, nil, &t, nil)
}

var redisOps = func() map[string]string {
	ops := map[string]string{}
	for mode, names := range map[string]string{
		"r":  "GET MGET EXISTS TTL PTTL TYPE STRLEN HGET HMGET HGETALL HEXISTS HLEN HKEYS HVALS LLEN LRANGE LINDEX SMEMBERS SISMEMBER SCARD ZRANGE ZREVRANGE ZRANGEBYSCORE ZSCORE ZCARD ZCOUNT XRANGE XLEN",
		"w":  "SET SETEX SETNX SETXX MSET MSETNX DEL UNLINK EXPIRE EXPIREAT PEXPIRE PEXPIREAT PERSIST HSET HMSET HSETNX HDEL LPUSH RPUSH LTRIM LSET SADD SREM ZADD ZREM XADD XDEL",
		"rw": "GETSET GETDEL GETEX INCR INCRBY INCRBYFLOAT DECR DECRBY APPEND HINCRBY HINCRBYFLOAT LPOP RPOP SPOP ZINCRBY",
	} {
		for _, n := range strings.Fields(names) {
			ops[n] = mode
		}
	}
	return ops
}()

// Each gap between literal chunks represents one unknown substring.
type keyPattern []string

func (p keyPattern) display() string { return strings.Join(p, "{…}") }
func (p keyPattern) join(q keyPattern) keyPattern {
	result := append(keyPattern{}, p...)
	result[len(result)-1] += q[0]
	return append(result, q[1:]...)
}
func (p keyPattern) matches(t RedisTarget) bool {
	if len(p) == 1 {
		return t.Key != "" && p[0] == t.Key || t.Prefix != "" && strings.HasPrefix(p[0], t.Prefix)
	}
	if t.Prefix != "" {
		return p[0] != "" && (strings.HasPrefix(p[0], t.Prefix) || strings.HasPrefix(t.Prefix, p[0]))
	}
	parts := make([]string, len(p))
	for i, x := range p {
		parts[i] = regexp.QuoteMeta(x)
	}
	ok, _ := regexp.MatchString("(?s)^"+strings.Join(parts, ".*")+"$", t.Key)
	return ok
}

type redisScope struct {
	state   *keyEval
	m       *method
	r       *resolver
	parent  *redisScope
	args    []ast.Expr
	pending *bool
}

func (s redisScope) resolve(e ast.Expr) (redisScope, ast.Expr) {
	f := s.m.src
	var v typeExpr
	switch x := e.(type) {
	case *ast.ParenExpr:
		return s, x.X
	case *ast.SelectorExpr:
		if s.r != nil && f.imports[ident(x.X)] != "" {
			if units := s.r.imports(f, ident(x.X)); len(units) == 1 {
				s.r.load(units[0])
				v = units[0].globals[x.Sel.Name]
			}
		}
	case *ast.Ident:
		if d := s.m.decl; d != nil {
			var local ast.Expr
			ast.Inspect(d.Body, func(n ast.Node) bool {
				if n == nil || n.Pos() >= e.Pos() {
					return false
				}
				switch a := n.(type) {
				case *ast.BlockStmt:
					return a.End() >= e.Pos()
				case *ast.FuncLit:
					return a.End() >= e.Pos()
				case *ast.AssignStmt:
					if s.state != nil && s.state.http && a.End() < e.Pos() && len(a.Lhs) == 2 && len(a.Rhs) == 1 && ident(a.Lhs[0]) == x.Name {
						switch a.Rhs[0].(type) {
						case *ast.IndexExpr, *ast.CallExpr:
							local = a.Rhs[0]
						}
					}
					if a.End() < e.Pos() && len(a.Lhs) == len(a.Rhs) {
						for i, l := range a.Lhs {
							if id, ok := l.(*ast.Ident); ok && id.Name == x.Name {
								local = a.Rhs[i]
							}
						}
					}
				case *ast.ValueSpec:
					for i, id := range a.Names {
						if id.Name == x.Name && i < len(a.Values) && a.End() < e.Pos() {
							local = a.Values[i]
						}
					}
				}
				return true
			})
			if local != nil {
				return s, local
			}
			i := 0
			for _, p := range d.Type.Params.List {
				for _, id := range p.Names {
					if id.Name == x.Name {
						if s.parent != nil && i < len(s.args) {
							return *s.parent, s.args[i]
						}
						if s.pending != nil {
							*s.pending = true
						}
						return s, nil
					}
					i++
				}
			}
		}
		v = f.globals[x.Name]
	}
	if v.expr != nil {
		return redisScope{m: &method{src: v.file}, r: s.r, state: s.state}, v.expr
	}
	return s, nil
}

var redisFormat = regexp.MustCompile("%[-+# 0-9.]*[a-zA-Z%]")

func (s redisScope) key(e ast.Expr, d int) keyPattern {
	unknown := keyPattern{"", ""}
	if d > 16 {
		return unknown
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			return keyPattern{lit(x)}
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			left, right := s.key(x.X, d+1), s.key(x.Y, d+1)
			// A runtime base field does not make a separately known route dynamic.
			if s.state != nil && s.state.http && len(left) == 2 && left[0] == "" && left[1] == "" && len(right) > 0 && strings.HasPrefix(right[0], "/") {
				if field, ok := x.X.(*ast.SelectorExpr); ok && (strings.HasSuffix(strings.ToLower(field.Sel.Name), "url") || strings.HasSuffix(strings.ToLower(field.Sel.Name), "endpoint")) && s.m.src.imports[ident(field.X)] == "" {
					left = keyPattern{baseMarker + "field:" + field.Sel.Name + "\x00"}
				}
			}
			return left.join(right)
		}
	case *ast.Ident:
		if s.state != nil {
			if fallback := s.emptyDefault(x); fallback != nil {
				if next, val := s.resolve(x); val != nil {
					original := next.key(val, d+1)
					if original[0] != "" {
						return original
					}
					if len(original) > 1 {
						s.state.conditional = true
						s.state.reason = "仅匹配参数为空时的默认值"
					}
				} else {
					s.state.conditional = true
					s.state.reason = "仅匹配参数为空时的默认值"
				}
				return s.key(fallback, d+1)
			}
			if value, config := s.guarded(x); value != nil {
				if config != "" {
					if result, handled := s.configuration(s.state.field, config); handled {
						return result
					}
				}
				s.state.conditional = true
				s.state.config = config
				return s.key(value, d+1)
			}
		}
		if next, val := s.resolve(x); val != nil {
			return next.key(val, d+1)
		}
	case *ast.IndexExpr:
		if s.state != nil {
			item := lit(x.Index)
			if item == "" {
				if _, val := s.resolve(x.Index); val != nil {
					item = lit(val)
				}
			}
			if item != "" {
				result, _ := s.configuration(shortName(x.X), item)
				return result
			}
		}
	case *ast.SelectorExpr:
		if next, val := s.resolve(x); val != nil {
			return next.key(val, d+1)
		}
		return s.field(x.X, x.Sel.Name, d+1)
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
			if len(x.Args) == 1 && lit(x.Args[0]) != "" && s.state != nil && (sel.Sel.Name == "GetString" || sel.Sel.Name == "Getenv" && s.m.src.imports[ident(sel.X)] == "os") {
				result, _ := s.configuration(shortName(sel.X), lit(x.Args[0]))
				return result
			}
			if len(x.Args) == 0 && sel.Sel.Name == "String" {
				return s.builder(ident(sel.X), x, d)
			}
			if len(x.Args) == 0 && strings.HasPrefix(sel.Sel.Name, "Get") && len(sel.Sel.Name) > 3 {
				var targets []*method
				if s.state != nil {
					targets = s.state.index.targets(s.m, x.Lparen)
				}
				if len(targets) == 0 || len(targets) == 1 && strings.HasSuffix(targets[0].src.path, ".pb.go") {
					return s.field(sel.X, sel.Sel.Name[3:], d+1)
				}
			}
			if s.m.src.imports[ident(sel.X)] == "strconv" {
				if sel.Sel.Name == "Itoa" && len(x.Args) == 1 || sel.Sel.Name == "FormatInt" && len(x.Args) == 2 && s.m.src.text(x.Args[1]) == "10" {
					return s.number(x.Args[0], d+1)
				}
			}
		}
		if shortName(x.Fun) == "Sprintf" && len(x.Args) > 0 {
			if fun, ok := x.Fun.(*ast.SelectorExpr); ok {
				if pkg := s.m.src.imports[ident(fun.X)]; pkg != "" && pkg != "fmt" {
					return s.helper(x, d)
				}
			}
			format := s.key(x.Args[0], d+1)
			if len(format) != 1 {
				return unknown
			}
			str := format[0]
			pos, i := 0, 1
			out := keyPattern{""}
			for _, idx := range redisFormat.FindAllStringIndex(str, -1) {
				out = out.join(keyPattern{str[pos:idx[0]]})
				spec := str[idx[0]:idx[1]]
				pos = idx[1]
				if spec == "%%" {
					out = out.join(keyPattern{"%"})
					continue
				}
				if i >= len(x.Args) {
					return unknown
				}
				part := unknown
				if spec == "%d" {
					part = s.number(x.Args[i], d+1)
				}
				if spec == "%s" || spec == "%v" {
					part = s.key(x.Args[i], d+1)
				}
				out = out.join(part)
				i++
			}
			if i != len(x.Args) {
				return unknown
			}
			return out.join(keyPattern{str[pos:]})
		}
		return s.helper(x, d)
	default:
		if next, val := s.resolve(e); val != nil {
			return next.key(val, d+1)
		}
	}
	return unknown
}

func (out *CallerReport) redisPaths(apis []API, entries map[Location]*method, incoming map[*method][]arc, queue []*method, r *resolver) {
	b, ids := callerGraph(queue, incoming)
	t := *out.Redis
	index := &redisIndex{graph: &b, ids: ids, args: map[*method]map[token.Pos][]ast.Expr{}}
	for i, m := range queue {
		if m.decl.Body == nil {
			continue
		}
		ast.Inspect(m.decl.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			op := strings.ToUpper(shortName(c.Fun))
			mode := redisOps[op]
			if mode == "" || t.Access == "read" && mode == "w" || t.Access == "write" && mode == "r" {
				return true
			}
			resource := b.clientAt(i, c)
			if resource == nil || resource.System != "Redis" {
				return true
			}
			args := c.Args[keyOffset(m, c):]
			base := RedisAccess{Operation: op, Read: strings.Contains(mode, "r"), Write: strings.Contains(mode, "w"), Site: resource.Site}
			for _, edge := range b.calls[i][c.Lparen] {
				base.Clients = append(base.Clients, queue[edge.To].loc)
			}
			stride := len(args)
			switch op {
			case "DEL", "UNLINK", "EXISTS", "MGET":
				stride = 1
			case "MSET", "MSETNX":
				stride = 2
			}
			var keys []ast.Expr
			for k := 0; k < len(args); k += stride {
				if stride == 1 && (op == "MGET" || op == "DEL" || op == "UNLINK" || op == "EXISTS") {
					keys = append(keys, batchKeys(m, args[k])...)
				} else {
					keys = append(keys, args[k])
				}
			}
			for _, expr := range keys {
				// Bind wrapper parameters along a specific caller path. Never propagate a
				// key from one invocation to all other callers of the same helper.
				var visit func(*method, []arc, [][]ast.Expr)
				visit = func(outer *method, tail []arc, arguments [][]ast.Expr) {
					pending := false
					state := &keyEval{index: index, configs: t.configs}
					scope := &redisScope{m: outer, r: r, pending: &pending, state: state}
					for j, a := range tail {
						scope = &redisScope{m: a.to, r: r, state: state, parent: scope, args: arguments[j], pending: &pending}
					}
					key := scope.key(expr, 0)
					a := base
					if ttl := expiryArg(op, args); ttl != nil {
						a.TTL = scope.expiry(ttl, 0)
					}
					if pending && len(tail) < 10 && len(incoming[outer]) > 0 {
						bound := false
						for _, step := range incoming[outer] {
							if step.from == outer {
								continue
							}
							cycle := false
							for _, hop := range tail {
								if hop.to == step.from {
									cycle = true
									break
								}
							}
							if cycle {
								continue
							}
							argsAtCall := index.arguments(step)
							if argsAtCall != nil {
								bound = true
								visit(step.from, append([]arc{step}, tail...), append([][]ast.Expr{argsAtCall}, arguments...))
							}
						}
						if bound {
							return
						}
					}
					a.Key = key.display()
					a.Candidate = len(key) > 1 || state.conditional
					a.Expiry = expiryLabel(op, a.TTL)
					a.Evidence = state.note()
					a.Configs = state.refs
					byConfig := t.ConfigKey != ""
					if byConfig && !slices.ContainsFunc(a.Configs, func(ref ConfigRef) bool { return ref.Item == t.ConfigKey }) {
						return
					}
					if (len(key) > 1 && strings.Trim(strings.Join(key, ""), ":_-/ .") == "") || a.Key == "" {
						if a.Evidence == "" {
							a.Evidence = "运行时变量或未解析的表达式"
						}
						out.RedisIssues = append(out.RedisIssues, a)
						out.UnknownKeys++
						if !byConfig {
							return
						}
						a.Candidate = true
					}
					if !byConfig && !key.matches(t) {
						return
					}
					start := len(out.Matches)
					out.paths(apis, entries, incoming, outer, nil, tail, nil)
					for j := start; j < len(out.Matches); j++ {
						p := &out.Matches[j]
						p.Redis = &a
						p.Candidate = p.Candidate || a.Candidate
					}
				}
				visit(m, nil, nil)
			}
			return true
		})
	}
}
