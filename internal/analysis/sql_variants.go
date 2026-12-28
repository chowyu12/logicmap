package analysis

import (
	"go/ast"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

// SQLBranch keeps a guard and the relations of one alternative together.
type SQLBranch struct {
	Guard, SQL               string
	Tables, Columns, Filters []string
}

// Capture mutually exclusive assignments to the expression that reaches
// the execution call. Keep optional fragments labelled as a possible shape.
func (f sqlFrame) branches(list []ast.Stmt, until token.Pos, key string) []sqlFrame {
	states := []sqlFrame{f}
	for _, stmt := range list {
		if stmt.Pos() >= until {
			break
		}
		var next []sqlFrame
		for _, st := range states {
			switch v := stmt.(type) {
			case *ast.ReturnStmt:
				continue
			case *ast.SwitchStmt:
				for _, item := range v.Body.List {
					clause := item.(*ast.CaseClause)
					b := st.clone()
					var conditions []string
					for _, expr := range clause.List {
						test := f.methods[f.id].src.text(expr)
						if v.Tag != nil {
							test = f.methods[f.id].src.text(v.Tag) + " == " + test
						}
						conditions = append(conditions, test)
					}
					if len(conditions) == 0 {
						conditions = []string{"其余分支"}
					}
					b.guard += " " + strings.Join(conditions, " 或 ")
					next = append(next, b.branches(clause.Body, until, key)...)
				}
				continue
			case *ast.IfStmt:
				relevant := false
				ast.Inspect(v, func(n ast.Node) bool {
					if a, ok := n.(*ast.AssignStmt); ok {
						for _, lhs := range a.Lhs {
							if ident(lhs) == key {
								relevant = true
							}
						}
					}
					return !relevant
				})
				if relevant && v.Else != nil {
					cond := f.methods[f.id].src.text(v.Cond)
					yes, no := st.clone(), st.clone()
					yes.guard += " " + cond
					no.guard += " 非(" + cond + ")"
					next = append(next, yes.branches(v.Body.List, until, key)...)
					other := []ast.Stmt{v.Else}
					if block, ok := v.Else.(*ast.BlockStmt); ok {
						other = block.List
					}
					next = append(next, no.branches(other, until, key)...)
					continue
				}
				if relevant {
					cond := f.methods[f.id].src.text(v.Cond)
					prefix := st.sc.locals[key]
					st.apply(v.Body.List, until)
					result := st.sc.locals[key]
					if prefix != "" && strings.HasPrefix(result, prefix) && len(result) > len(prefix) {
						extra := strings.TrimSpace(result[len(prefix):])
						if strings.Contains(st.guard, "非("+cond+")") {
							st.sc.locals[key] = prefix
						} else if !strings.Contains(st.guard, " "+cond) {
							st.sc.locals[key] = prefix + " [/* " + cond + " */ " + extra + "]"
						}
					}
				}
			default:
				st.step(v)
			}
			next = append(next, st)
			if len(next) > 32 {
				return nil
			}
		}
		if len(next) > 32 {
			return nil
		}
		states = next
	}
	return states
}

func (f sqlFrame) variants(arg ast.Expr, call *ast.CallExpr, tail []arc) *DatabaseQuery {
	m := f.methods[f.id]
	frames := []sqlFrame{f}
	if len(tail) > 1 && m.decl.Recv != nil {
		parent := tail[len(tail)-2]
		for _, dep := range f.graph.Framework {
			if dep.Function != f.ids[parent.from] || dep.pos != parent.edge.pos || dep.Candidate || dep.Kind != "数据库" {
				continue
			}
			recv := ident(m.decl.Recv.List[0].Type)
			if table := modelTable(m.src.unit, dep.constructor, recv); table != "" {
				f.sc.fieldsByName = map[string]string{"table": table}
				frames = []sqlFrame{f}
				if dep.guard != "" {
					alt := modelTable(m.src.unit, dep.alternate.constructor, recv)
					if alt != "" && alt != table {
						frames[0].guard = "非(" + dep.guard + ")"
						other := f.clone()
						other.guard = dep.guard
						other.sc.fieldsByName = map[string]string{"table": alt}
						frames = append(frames, other)
					}
				}
			}
		}
	}
	if choice, guard := f.builderChoice(call); choice != 0 {
		var options []sqlFrame
		for _, frame := range frames {
			frame.choice = choice
			alt := frame.clone()
			alt.omit = true
			frame.guard += " " + guard
			alt.guard += " 非(" + guard + ")"
			options = append(options, frame, alt)
		}
		frames = options
	}
	var texts []string
	q := &DatabaseQuery{}
	for _, frame := range frames {
		for _, b := range frame.branches(m.decl.Body.List, call.Pos(), ident(arg)) {
			text := strings.TrimSpace(b.value(arg))
			if len(text) > 1<<18 || !strings.HasPrefix(strings.ToLower(text), "select ") {
				continue
			}
			part := shapeSQL(text)
			if part == nil {
				continue
			}
			mergeShape(q, part)
			branch := SQLBranch{strings.TrimSpace(b.guard), text, part.Tables, part.Columns, part.Filters}
			if label := strings.TrimSpace(b.guard); label != "" {
				text = "-- 分支 " + label + "\n" + text
			}
			if !slices.Contains(texts, text) {
				texts = append(texts, text)
				q.Branches = append(q.Branches, branch)
			}
		}
	}
	if len(tail) > 1 {
		f.predicates(q, tail[len(tail)-2], m.src.unit)
	}
	if len(texts) == 0 {
		return nil
	}
	q.SQL = strings.Join(texts, ";\n\n")
	q.SQLKind = "候选 SQL · 方括号内为可选片段"
	q.Alternatives = len(texts) > 1
	if !q.Alternatives {
		q.Branches = nil
	}
	q.evidence(m, call, "追踪 SQL 构造分支")
	return q
}
func mergeShape(q, part *DatabaseQuery) {
	add := func(dst *[]string, values []string) {
		for _, v := range values {
			if v != "" && !slices.Contains(*dst, v) {
				*dst = append(*dst, v)
			}
		}
	}
	add(&q.Tables, part.Tables)
	add(&q.Columns, part.Columns)
	add(&q.Filters, part.Filters)
	add(&q.Rules, part.Rules)
	if q.Order == "" {
		q.Order = part.Order
	}
	if q.Pagination == "" {
		q.Pagination = part.Pagination
	}
}

var shapeToken = regexp.MustCompile("(?is)'(?:''|\\\\.|[^'])*'|\"(?:\"\"|\\\\.|[^\"])*\"|/\\*.*?\\*/|--[^\\n]*|\\{\\{.*?\\}\\}|`[^`]+`|[a-zA-Z_][a-zA-Z_0-9$]*|[^\\s]")

// The usual SQL parser cannot parse placeholders in identifiers, JSON_TABLE
// or conditional fragments. Scan only literal relations in SELECT scopes,
// ignoring comments, quoted values, derived aliases and table functions.
func shapeSQL(text string) *DatabaseQuery {
	tokens := shapeToken.FindAllStringIndex(text, -1)
	word := func(i int) string {
		if i < 0 || i >= len(tokens) {
			return ""
		}
		return text[tokens[i][0]:tokens[i][1]]
	}
	q := &DatabaseQuery{}
	depth := 0
	selects := map[int]bool{}
	cols, where := -1, -1
	for i, t := range tokens {
		w := strings.ToLower(word(i))
		if w == "(" {
			depth++
			continue
		}
		if w == ")" {
			delete(selects, depth)
			depth--
			if depth < 0 {
				return nil
			}
			continue
		}
		if w == "select" {
			selects[depth] = true
			if depth == 0 {
				cols = t[1]
			}
		}
		if !selects[depth] {
			continue
		}
		if w == "," && depth == 0 && cols >= 0 {
			q.Columns = append(q.Columns, strings.TrimSpace(text[cols:t[0]]))
			cols = t[1]
		}
		if w == "from" || w == "join" {
			if depth == 0 && w == "from" && cols >= 0 {
				q.Columns = append(q.Columns, strings.TrimSpace(text[cols:t[0]]))
				cols = -1
			}
			name := strings.Trim(word(i+1), "`")
			if word(i+2) == "." {
				name += "." + strings.Trim(word(i+3), "`")
			}
			if !infraTableName.MatchString(name) || strings.ContainsAny(name, " \n\t") || word(i+2) == "(" || strings.EqualFold(name, "as") || strings.EqualFold(name, "dual") {
				continue
			}
			if i+2 < len(tokens) && tokens[i+1][1] == tokens[i+2][0] && strings.HasPrefix(word(i+2), "{{") {
				continue
			}
			if !slices.Contains(q.Tables, name) {
				q.Tables = append(q.Tables, name)
			}
		}
		if depth != 0 {
			continue
		}
		if w == "where" {
			where = t[1]
		}
		if where >= 0 && (w == "order" || w == "group" || w == "limit") {
			q.Filters = append(q.Filters, strings.TrimSpace(text[where:t[0]]))
			where = -1
		}
	}
	if where >= 0 {
		q.Filters = append(q.Filters, strings.TrimSpace(text[where:]))
	}
	if depth != 0 || len(q.Tables) == 0 {
		return nil
	}
	if parsed := parsedCallerSQL(text); parsed != nil && len(parsed.Rules) == 0 && !strings.Contains(text, "{{") && !strings.Contains(text, " [") {
		if len(parsed.Columns) == len(q.Columns) {
			q.Columns = parsed.Columns
		}
		q.Rules = parsed.Rules
		q.Order = parsed.Order
		q.Pagination = parsed.Pagination
	}
	return q
}

// Keep a bounded fork for builders that return a different SELECT early
// or replace the FROM expression with a paginated subquery.
func (f sqlFrame) builderChoice(until *ast.CallExpr) (token.Pos, string) {
	var pos token.Pos
	var guard string
	ast.Inspect(f.methods[f.id].decl.Body, func(n ast.Node) bool {
		if n == nil || n.Pos() >= until.Pos() || pos != 0 {
			return false
		}
		a, ok := n.(*ast.AssignStmt)
		if !ok || len(a.Rhs) != 1 {
			return true
		}
		c, ok := a.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		child, ok := f.child(c)
		if !ok {
			return true
		}
		m := f.methods[child.id]
		for _, stmt := range m.decl.Body.List {
			cond, ok := stmt.(*ast.IfStmt)
			if !ok || cond.Else != nil {
				continue
			}
			for _, line := range cond.Body.List {
				var fragment string
				switch x := line.(type) {
				case *ast.ReturnStmt:
					if len(x.Results) > 0 {
						_, init := (redisScope{m: m}).resolve(x.Results[0])
						if init != nil {
							fragment = strings.ToUpper(m.src.text(init))
						}
					}
				case *ast.AssignStmt:
					if len(x.Rhs) == 1 && x.Tok == token.ASSIGN {
						fragment = strings.ToUpper(m.src.text(x.Rhs[0]))
					}
				}
				fragment = strings.TrimLeft(fragment, " \t\n\"`")
				if strings.HasPrefix(fragment, "SELECT ") || strings.HasPrefix(fragment, "FROM (") {
					pos = cond.Pos()
					guard = m.src.text(cond.Cond)
					return false
				}
			}
		}
		return false
	})
	return pos, guard
}
