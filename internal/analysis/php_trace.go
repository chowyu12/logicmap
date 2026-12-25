package analysis

import (
	"regexp"
	"slices"
	"strings"

	php "github.com/laytan/php-parser/pkg/ast"
)

func (m phpMethod) location() Location {
	loc := m.c.loc
	loc.Line = m.fn.GetPosition().StartLine
	loc.Name = m.c.name + "::" + m.c.text(m.fn.Name)
	return loc
}

var tableReturn = regexp.MustCompile(`(?i)\breturn\s*['"](?:\{\{(%?))?([\w.]+)(?:\}\})?['"]`)
var dbGetter = regexp.MustCompile(`->get\(\s*['"](\w+)['"]`)
var sqlRead = regexp.MustCompile("(?i)\\b(?:from|join)\\s+[`]?([a-z_][a-z_0-9.]*)")
var joinTable = regexp.MustCompile("^[`]?([a-zA-Z_][a-zA-Z_0-9.]*)[`]?($| )")
var httpPost = regexp.MustCompile(`(?i)->(post|get|put|patch|delete)\s*\(`)

func (p *phpIndex) table(c *phpClass) (string, Location) {
	m := p.method(c, "tableName")
	if m.fn == nil {
		return "", Location{}
	}
	hit := tableReturn.FindStringSubmatch(m.c.text(m.fn.Stmt))
	if hit == nil {
		return "", Location{}
	}
	table := hit[2]
	if hit[1] == "%" {
		db := p.method(c, "getDb")
		if db.fn == nil {
			return "{{%" + table + "}}", m.location()
		}
		key := dbGetter.FindStringSubmatch(db.c.text(db.fn.Stmt))
		if key == nil || p.prefixes[key[1]] == "" {
			return "{{%" + table + "}}", m.location()
		}
		table = p.prefixes[key[1]] + table
	}
	return table, m.location()
}
func phpArg(args []php.Vertex) php.Vertex {
	if len(args) > 0 {
		if a, ok := args[0].(*php.Argument); ok {
			return a.Expr
		}
	}
	return nil
}
func phpLiteral(c *phpClass, n php.Vertex) string {
	if _, ok := n.(*php.ScalarString); ok {
		return strings.Trim(c.text(n), "'\"")
	}
	return ""
}

func (p *phpIndex) analyze(entry phpMethod, h *httpIndex) *HTTPResolution {
	result := &HTTPResolution{Service: entry.c.service, Handler: entry.location().Name, Note: "按模块配置、控制器和动作推断，HTTP 方法与部署地址待核实"}
	type step struct {
		method phpMethod
		path   []string
	}
	queue := []step{{entry, nil}}
	seen := map[phpMethod]bool{}
	tables := map[string]bool{}
	for len(queue) > 0 && len(seen) < 64 {
		s := queue[0]
		queue = queue[1:]
		m := s.method
		if m.fn == nil || seen[m] {
			continue
		}
		seen[m] = true
		c := m.c
		loc := m.location()
		result.Steps = append(result.Steps, loc)
		chain := append(slices.Clone(s.path), loc.Name)
		vars := map[string]*phpClass{"$this": c}
		values := map[string]php.Vertex{}
		add := func(table string, at php.Vertex, source Location) {
			if table == "" || tables[table] {
				return
			}
			tables[table] = true
			site := loc
			site.Line = at.GetPosition().StartLine
			q := DatabaseQuery{Tables: []string{table}, Path: chain, Evidence: []Location{site}}
			if source.Path != "" {
				q.Evidence = append(q.Evidence, source)
			}
			result.Queries = append(result.Queries, q)
		}
		phpWalk(m.fn.Stmt, func(n php.Vertex) bool {
			var target *phpClass
			var method string
			var args []php.Vertex
			switch x := n.(type) {
			case *php.ExprAssign:
				key := c.text(x.Var)
				values[key] = x.Expr
				delete(vars, key)
				if newExpr, ok := x.Expr.(*php.ExprNew); ok {
					vars[key] = p.class(c, c.names[newExpr.Class])
				}
			case *php.ExprStaticCall:
				name := c.names[x.Class]
				if name == "" {
					name = c.text(x.Class)
				}
				target = p.class(c, name)
				method = c.text(x.Call)
				args = x.Args
				if target != nil && (method == "find" || method == "findOne" || method == "findAll") {
					table, src := p.table(target)
					add(table, x, src)
				}
			case *php.ExprMethodCall:
				target = vars[c.text(x.Var)]
				method = c.text(x.Method)
				args = x.Args
				first := phpArg(args)
				switch strings.ToLower(method) {
				case "leftjoin", "rightjoin", "innerjoin", "from", "join":
					if name := joinTable.FindStringSubmatch(phpLiteral(c, first)); name != nil {
						add(name[1], n, Location{})
					}
					if st, ok := first.(*php.ExprStaticCall); ok && c.text(st.Call) == "tableName" {
						table, src := p.table(p.class(c, c.names[st.Class]))
						add(table, x, src)
					}
				case "createcommand", "query", "prepare":
					if v := values[c.text(first)]; v != nil {
						first = v
					}
					sql := c.text(first)
					if strings.Contains(strings.ToLower(sql), "select") {
						for _, hit := range sqlRead.FindAllStringSubmatch(sql, -1) {
							add(hit[1], x, Location{})
						}
					}
				}
			}
			if target == nil {
				return true
			}
			dst := p.method(target, method)
			if dst.fn == nil {
				return true
			}
			if call, ok := phpArg(args).(*php.ExprStaticCall); ok {
				// A wrapper may resolve the endpoint through a keyed fallback map.
				key := phpLiteral(c, phpArg(call.Args))
				owner := p.class(c, c.names[call.Class])
				get := p.method(owner, c.text(call.Call))
				verbMatch := httpPost.FindStringSubmatch(dst.c.text(dst.fn.Stmt))
				if key != "" && get.fn != nil && verbMatch != nil {
					phpWalk(get.fn.Stmt, func(item php.Vertex) bool {
						kv, ok := item.(*php.ExprArrayItem)
						if !ok || phpLiteral(get.c, kv.Key) != key {
							return true
						}
						route := phpLiteral(get.c, kv.Val)
						if !strings.HasPrefix(route, "/") {
							return true
						}
						v := strings.ToUpper(verbMatch[1])
						api, err := h.ws.FindAPI(v, route, -1)
						if err != nil || api.Entry == nil {
							return true
						}
						next := h.goRoute(api)
						result.Note += " · 配置可覆盖的后续路径 " + v + " " + route
						result.Steps = append(result.Steps, get.location(), dst.location())
						result.Steps = append(result.Steps, next.Steps...)
						for _, q := range next.Queries {
							q.Path = append(slices.Clone(chain), q.Path...)
							result.Queries = append(result.Queries, q)
						}
						return true
					})
				}
			}
			if !seen[dst] && method != "tableName" && method != "getDb" && method != "__construct" {
				queue = append(queue, step{dst, chain})
			}
			return true
		})
	}
	if len(queue) > 0 {
		result.Note += " · 已达方法上限"
	}
	return result
}
