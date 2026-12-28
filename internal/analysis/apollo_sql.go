package analysis

import (
	"fmt"
	sql "github.com/xwb1989/sqlparser"
	"go/ast"
	"go/token"
	"strings"
)

// Follow a table getter's first result to a model parameter. Configuration
// is a data dependency, not a runtime call from the getter to the SQL client.
func (b *flowBuilder) apolloSQL(cfg *redisConfigs, ids map[*method]int, incoming []arc, getter *method, a ApolloAccess, emit func(*method, []arc, *ApolloAccess)) {
	body := getter.decl.Body.List
	if len(body) == 0 {
		return
	}
	ret, ok := body[len(body)-1].(*ast.ReturnStmt)
	if !ok || len(ret.Results) == 0 {
		return
	}
	sel, ok := ret.Results[0].(*ast.SelectorExpr)
	if !ok {
		return
	}
	ix, ok := sel.X.(*ast.IndexExpr)
	if !ok {
		return
	}
	rule := &shardRule{}
	rule.mapping(cfg, getter.src, shortName(ix.X), sel.Sel.Name)
	if rule.namespace != a.Namespace || rule.prefix+"*" != a.Key || rule.tableField == "" {
		return
	}
	for _, edge := range incoming {
		parent := edge.from
		from := ids[parent]
		ast.Inspect(parent.decl.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || c.Lparen <= edge.edge.pos {
				return true
			}
			for index, arg := range c.Args {
				x, ok := arg.(*ast.Ident)
				if !ok {
					continue
				}
				source, slot := infraResult(parent, x)
				if source == nil || slot != 0 || source.Lparen != edge.edge.pos {
					continue
				}
				for _, call := range b.calls[from][c.Lparen] {
					model := b.methods[call.To]
					param := sqlParameter(model, index)
					if param == "" || model.decl.Body == nil {
						continue
					}
					instance := ""
					if dep := b.infraEdge(from, call.To, "数据库"); dep != nil {
						instance = dep.Instance
					}
					visitTableStatements(model, param, func(stmt *ast.CallExpr, q *DatabaseQuery) {
						q.Instance = instance
						q.Shard = true
						q.ShardSource = a.Namespace + " / " + a.Key
						q.Tables = []string{"动态表（" + rule.namespace + " · " + rule.tableField + "）"}
						q.FlowLines = []string{fmt.Sprintf("选表 · 按 %s 取 %s", rule.idField, rule.tableField)}
						if len(source.Args) == 1 {
							if parse, ok := source.Args[0].(*ast.CallExpr); ok && len(parse.Args) == 1 {
								edges := b.calls[from][parse.Lparen]
								if len(edges) == 1 && rule.parser(b.methods[edges[0].To]) {
									q.FlowLines = append(q.FlowLines, fmt.Sprintf("分组 · %s 前 %d 位转十进制，偏移 %+d", shortName(parse.Args[0]), rule.width, rule.offset))
								}
							}
						}
						for _, filter := range q.Filters {
							q.FlowLines = append(q.FlowLines, "筛选 · "+filter)
						}
						if len(q.Writes) > 0 {
							q.FlowLines = append(q.FlowLines, "写入字段 · "+strings.Join(q.Writes, "、"))
						}
						q.evidence(model, stmt, "执行 SQL")
						hit := a
						hit.Query = q
						hit.Read += " → " + getter.loc.Name
						tail := []arc{{parent, model, call}}
						if edges := b.calls[call.To][stmt.Lparen]; len(edges) == 1 {
							tail = append(tail, arc{model, b.methods[edges[0].To], edges[0]})
						}
						emit(parent, tail, &hit)
					})
				}
			}
			return true
		})
	}
}

const tableParam = "__logicmap_bound_table__"

func tableSQL(m *method, e ast.Expr, param string, depth int) string {
	if depth > 10 || e == nil {
		return ""
	}
	next := func(v ast.Expr) string { return tableSQL(m, v, param, depth+1) }
	switch x := ast.Unparen(e).(type) {
	case *ast.Ident:
		_, v := (redisScope{m: m}).resolve(x)
		if v != nil && v.Pos() < x.Pos() {
			return next(v)
		}
		if x.Name == param {
			return tableParam
		}
	case *ast.BasicLit:
		if !strings.Contains(lit(x), tableParam) {
			return lit(x)
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			left, right := next(x.X), next(x.Y)
			if left != "" && right != "" && len(left)+len(right) < 65536 {
				return left + right
			}
		}
	case *ast.CallExpr:
		sel, ok := x.Fun.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		pkg := m.src.imports[ident(sel.X)]
		if pkg == "strings" && sel.Sel.Name == "ReplaceAll" && len(x.Args) == 3 && next(x.Args[0]) == tableParam && lit(x.Args[1]) == "`" && lit(x.Args[2]) == "``" {
			return tableParam
		}
		if pkg == "fmt" && sel.Sel.Name == "Sprintf" && len(x.Args) == 2 && next(x.Args[1]) == tableParam && strings.Count(lit(x.Args[0]), "%s") == 1 {
			return strings.Replace(lit(x.Args[0]), "%s", tableParam, 1)
		}
	}
	return ""
}
func tableStatement(text string) *DatabaseQuery {
	if !strings.Contains(text, tableParam) {
		return nil
	}
	if q := literalQuery(text); q != nil && q.Tables[0] == tableParam {
		return q
	}
	stmt, err := sql.Parse(text)
	if err != nil {
		return nil
	}
	update, ok := stmt.(*sql.Update)
	if !ok || len(update.TableExprs) != 1 || strings.Trim(sql.String(update.TableExprs[0]), "`") != tableParam {
		return nil
	}
	q := &DatabaseQuery{Operation: "UPDATE"}
	for _, item := range update.Exprs {
		q.Writes = append(q.Writes, item.Name.Name.String())
	}
	if update.Where != nil {
		q.Filters = []string{sql.String(update.Where.Expr)}
	}
	return q
}

func sqlParameter(model *method, index int) string {
	for _, param := range model.decl.Type.Params.List {
		if index < len(param.Names) {
			return param.Names[index].Name
		}
		index -= max(1, len(param.Names))
		if index < 0 {
			break
		}
	}
	return ""
}
func visitTableStatements(model *method, param string, emit func(*ast.CallExpr, *DatabaseQuery)) {
	ast.Inspect(model.decl.Body, func(node ast.Node) bool {
		stmt, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		pos := 0
		switch shortName(stmt.Fun) {
		case "Get", "Select", "GetContext", "SelectContext":
			pos = 2
		case "Exec", "ExecContext", "Query", "QueryContext", "QueryRow", "QueryRowContext":
			pos = 1
		default:
			return true
		}
		if pos >= len(stmt.Args) {
			return true
		}
		text := tableSQL(model, stmt.Args[pos], param, 0)
		q := tableStatement(text)
		if q == nil {
			return true
		}
		emit(stmt, q)
		return true
	})
}
