package analysis

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"slices"
	"strings"
)

// Derived locally after inference. The model never gets another path's SQL,
// and a cached answer cannot supply its own reconstruction or source sites.
type SQLRecovery struct {
	Kind, Note string
	Paths      []SQLContextPath
}
type SQLContextPath struct {
	Index                    int
	Site, Guard, SQL         string
	Tables, Columns, Filters []string
}
type sqlLocal struct {
	path      CallerPath
	id        int
	siblings  map[string][]sqlBinding
	builder   string
	proof     string
	helper    string
	scopes    []string
	countSite string
}
type sqlBinding struct {
	index int
	path  CallerPath
	site  string
}
type sqlSource struct {
	data []byte
	file *ast.File
	fs   *token.FileSet
	fn   *ast.FuncDecl
}

func readSQLSource(s *selection, n Location) sqlSource {
	var src sqlSource
	if !strings.HasSuffix(n.Path, ".go") || s.dir(n) == "" {
		return src
	}
	root, err := os.OpenRoot(s.dir(n))
	if err != nil {
		return src
	}
	defer root.Close()
	b, err := root.ReadFile(n.Path)
	if err != nil {
		return src
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, n.Path, b, parser.SkipObjectResolution)
	if err != nil {
		return src
	}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fs.PositionFor(fn.Pos(), false).Line == n.Line {
			return sqlSource{b, f, fs, fn}
		}
	}
	return src
}
func (src sqlSource) text(n ast.Node) string {
	return string(src.data[src.fs.PositionFor(n.Pos(), false).Offset:src.fs.PositionFor(n.End(), false).Offset])
}
func sameSQLChain(p, q CallerPath, at int) bool {
	if p.Repo != q.Repo || p.Method != q.Method || p.Path != q.Path || len(p.Edges) != len(q.Edges) || !slices.Equal(p.Nodes, q.Nodes) {
		return false
	}
	for i, e := range p.Edges {
		if e.RPC != q.Edges[i].RPC || e.Line != q.Edges[i].Line && i != at {
			return false
		}
	}
	return true
}
func sqlLocalContext(s *selection, g CallerReport, index int) *sqlLocal {
	p := g.Matches[index]
	last := len(p.Nodes) - 2
	l := &sqlLocal{path: p, id: index + 1, siblings: map[string][]sqlBinding{}}
	n := p.Nodes[last]
	source := readSQLSource(s, n)
	if source.fn != nil {
		l.builder = scrubSource(source.data[source.fs.PositionFor(source.fn.Pos(), false).Offset:source.fs.PositionFor(source.fn.End(), false).Offset])
		l.proof = fmt.Sprintf("[%d] %s:%d", n.Root, n.Path, p.Edges[last].Line)
		// Only inspect helpers directly called by this SQL builder.
		calls := map[string]bool{}
		ast.Inspect(source.fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				calls[shortName(c.Fun)] = true
				if shortName(c.Fun) == "Get" && source.fs.PositionFor(c.Pos(), false).Line < p.Edges[last].Line {
					l.countSite = fmt.Sprintf("[%d] %s:%d", p.Nodes[last].Root, p.Nodes[last].Path, source.fs.PositionFor(c.Pos(), false).Line)
				}
			}
			return true
		})
		for _, d := range source.file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !calls[fn.Name.Name] {
				continue
			}
			if fn.Recv != nil && source.fn.Recv != nil && ident(fn.Recv.List[0].Type) != ident(source.fn.Recv.List[0].Type) {
				continue
			}
			l.helper += "\n" + source.text(fn)
			if strings.Contains(source.text(fn), " UNION ALL ") {
				l.scopes = append(l.scopes, source.rangeBranches(fn)...)
			}
		}
	}
	if last < 1 || len(p.Query.Tables) != 1 {
		return l
	}
	at := last - 1
	caller := p.Nodes[at]
	if p.Query.tablePos == 0 {
		return l
	}
	for i, q := range g.Matches {
		if q.Query == nil || len(q.Query.Tables) != 1 || q.Query.SQL == "" || q.Query.tableArg == "" || q.Query.tablePos != p.Query.tablePos || !sameSQLChain(p, q, at) {
			continue
		}
		arg := q.Query.tableArg
		site := fmt.Sprintf("[%d] %s:%d · 参数 %d · %s", caller.Root, caller.Path, q.Edges[at].Line, q.Query.tablePos, arg)
		l.siblings[arg] = append(l.siblings[arg], sqlBinding{i + 1, q, site})
	}
	return l
}

var aiTableSlot = regexp.MustCompile(`(?i)\bFROM\s+\{\{\s*([a-zA-Z_]\w*)\s*\}\}`)
var aiJoin = regexp.MustCompile("(?i)\\bJOIN\\s+" + "`?([a-zA-Z_][a-zA-Z_0-9]*)`?")
var aiField = regexp.MustCompile(`(?i)\b([a-z_]\w*\.[a-z_]\w*)\s*(?:[=<>!]|like\b|in\s*\()`)
var aiSpacing = regexp.MustCompile("\\s+")
var plainPredicate = regexp.MustCompile(`(?i)(?:^|where +|and +|or +|\[)([a-z_]\w*)\s*(?:[=<>!]|like\b|in\s*\()`)
var sqlWrite = regexp.MustCompile(`(?i)\b(insert|update|alter|drop|delete|truncate|replace|create|exec|execute)\b`)
var sqlSymbol = regexp.MustCompile(`[a-z_][a-z_0-9]*(?:\.[a-z_][a-z_0-9]*)?`)

func normalizeAI(s string) string {
	return strings.ToLower(aiSpacing.ReplaceAllString(strings.ReplaceAll(s, "`", ""), " "))
}
func referenceQuery(p CallerPath, index int, site, guard, sql string) SQLContextPath {
	q := p.Query
	clean := func(ss []string) []string {
		out := make([]string, 0, len(ss))
		for _, s := range ss {
			out = append(out, RedactAI(strings.TrimSpace(s)))
		}
		return out
	}
	cols, tables := q.Columns, q.Tables
	if shape := shapeSQL(sql); shape != nil {
		tables = shape.Tables
		if len(shape.Columns) > 0 {
			cols = shape.Columns
		}
	}
	return SQLContextPath{index, RedactAI(site), RedactAI(guard), RedactAI(sql), clean(tables), clean(cols), clean(filterDetails(q))}
}
func (c AIContext) RecoverSQL(frag string, refs []int) *SQLRecovery {
	l := c.local
	if l == nil || frag == "" || len(frag) > 16000 || sqlWrite.MatchString(frag) || shapeSQL(frag) != nil {
		return nil
	}
	q := l.path.Query
	if q.SQL == "" || len(q.Tables) == 0 || q.Shard || q.Alternatives && len(q.Branches) == 0 {
		return nil
	}
	// Require an actual query, call or builder citation for this path.
	grounded := false
	for _, id := range refs {
		if id > 0 && id <= len(c.Evidence) {
			switch c.Evidence[id-1].Kind {
			case "数据操作", "调用", "筛选候选", "SQL 模板", "源码", "构造位置":
				grounded = true
			}
		}
	}
	if !grounded {
		return nil
	}
	if slot := aiTableSlot.FindStringSubmatch(frag); slot != nil {
		if strings.Contains(frag, ";") || aiJoin.MatchString(frag) || strings.Count(normalizeAI(frag), " from ") != 1 {
			return nil
		}
		choices := l.siblings[slot[1]]
		if len(choices) != 1 {
			return nil
		}
		v := choices[0]
		target := v.path.Query
		projection, _, _ := strings.Cut(strings.TrimSpace(normalizeAI(frag)), " from ")
		expected, _, _ := strings.Cut(strings.TrimSpace(normalizeAI(target.SQL)), " from ")
		if !strings.HasPrefix(projection, "select ") || projection != expected || target.Shard || target.Alternatives {
			return nil
		}
		if shapeSQL(target.SQL) == nil {
			return nil
		}
		kind := "表名实参"
		note := "由当前调用位置的实参定位。"
		if v.index != l.id {
			kind = "同链另一调用点"
			note = "该实参来自另一处调用，不能归入当前表。下方字段与条件取自对应路径。"
		}
		return &SQLRecovery{kind, note, []SQLContextPath{referenceQuery(v.path, v.index, v.site, slot[1], target.SQL)}}
	}
	if strings.Contains(frag, ";") && !(strings.Count(frag, ";") == 1 && strings.Contains(frag, "{{") && strings.Contains(frag, "COUNT(") && strings.Contains(frag, "ORDER BY")) {
		return nil
	}
	raw := normalizeAI(frag)
	known := normalizeAI(q.SQL + " " + strings.Join(q.Filters, " "))
	if (strings.Contains(raw, " from ") || strings.Contains(raw, "select ")) && !strings.Contains(raw, "count(*) from ({{") {
		return nil
	}
	for _, m := range aiJoin.FindAllStringSubmatch(frag, -1) {
		if !slices.ContainsFunc(q.Tables, func(t string) bool { return strings.EqualFold(t, m[1]) }) {
			return nil
		}
	}
	symbols := sqlSymbol.FindAllString(known, -1)
	for _, m := range aiField.FindAllStringSubmatch(raw, -1) {
		if !slices.Contains(symbols, m[1]) {
			return nil
		}
	}
	plain := plainPredicate.FindAllStringSubmatch(raw, -1)
	for _, m := range plain {
		if !slices.Contains(symbols, m[1]) {
			return nil
		}
	}
	has := func(key string) bool { return strings.Contains(raw, key) }
	count := has("count(") || has("统计") || has("计数")
	page := has("limit") || has("order by") || has("分页") || has("排序")
	join := has(" join ") || strings.HasPrefix(raw, "join ")
	predicate := has("where") || has("筛选") || aiField.MatchString(raw) || len(plain) > 0
	if predicate && !count && !join && !page {
		if len(q.Filters) == 0 {
			return nil
		}
		if !aiField.MatchString(raw) && len(plain) == 0 && !has("{{") {
			return nil
		}
	}
	if page && !count && has("order by") && !has("{{") && !strings.Contains(known, raw) {
		return nil
	}
	if !count && !page && !join && !predicate {
		return nil
	}
	result := &SQLRecovery{Kind: "筛选条件", Note: "按调用路径还原候选模板。方括号内的条件按需启用，互斥条件不能同时套用。"}
	add := func(guard, sql string) {
		if sql == "" || shapeSQL(sql) == nil {
			return
		}
		site := l.proof
		if strings.HasPrefix(sql, "SELECT COUNT(*)") && l.countSite != "" {
			site = l.countSite + " · 列表执行 " + site
		}
		result.Paths = append(result.Paths, referenceQuery(l.path, l.id, site, guard, sql))
	}
	if len(q.Branches) > 0 {
		if !predicate || count || page {
			return nil
		}
		for _, b := range q.Branches {
			add(b.Guard, l.withFilters(b))
		}
		result.Note = "筛选逻辑由多个分支共享，按各自的表和分页顺序展示。保留动态条件及作用域限制。"
	} else {
		body := q.SQL
		for _, rule := range q.Rules {
			if table, ok := strings.CutPrefix(rule, "关联条件 · "); ok {
				body = strings.Replace(body, "[LEFT JOIN "+table+"]", "LEFT JOIN "+table, 1)
			}
		}
		if join && !count {
			result.Kind = "关联条件"
			matches := aiJoin.FindAllStringSubmatch(frag, -1)
			if len(matches) == 0 {
				return nil
			}
			for _, m := range matches {
				for _, j := range q.sqlJoins {
					if strings.Contains(normalizeAI(j), "join "+strings.ToLower(m[1])+" ") {
						body = strings.Replace(body, "["+j+"]", j, 1)
						result.Note += " 此分支关联 " + m[1] + "。"
					}
				}
			}
		}
		if count {
			result.Kind = "计数与列表"
			if !strings.Contains(strings.ToUpper(l.builder), "SELECT COUNT(*) FROM %S") || l.countSite == "" || !strings.Contains(strings.ToUpper(l.builder), "LIMIT 1") {
				return nil
			}
			pos := strings.Index(body, "\nFROM ")
			if pos < 0 {
				return nil
			}
			if !has("count(") || has("无分组") {
				ungrouped := "SELECT COUNT(*)" + body[pos:]
				if conditionalJoin.MatchString(l.builder) {
					ungrouped = "SELECT COUNT(*)" + q.SQL[pos:]
				}
				add("同函数的计数查询 · 未分组，关联取决于计数分支", ungrouped+" LIMIT 1")
			}
			if has("count(") && strings.Contains(strings.ToUpper(l.builder), "COUNT(*) FROM (%S)") {
				add("同函数的计数查询 · 启用分组", "SELECT COUNT(*) FROM (\n"+body+"\nGROUP BY {{分组字段}} [HAVING {{分组条件}}]\n) AS t LIMIT 1")
			}
			result.Note = "计数由同一构造函数的另一条查询执行。分组与未分组互斥，是否启用以调用方传参为准。"
		}
		if !count || strings.Contains(frag, ";") {
			guard := "当前调用点 · 列表"
			// A single, explicitly identified predicate may disambiguate multiple
			// operators on the same column. Keep other choices labelled optional.
			if predicate && len(aiField.FindAllString(raw, -1))+len(plain) == 1 {
				for _, filter := range q.Filters {
					clauses := sqlPredicates([]string{filter})
					if len(clauses) == 1 && normalizeAI(clauses[0]) == strings.Trim(raw, " []") {
						guard += " · " + filter
						if when := q.filterGuard[filter]; when != "" {
							guard += " · " + when
						}
					}
				}
			}
			if page {
				if !count {
					result.Kind = "排序与分页"
				}
				if !strings.Contains(l.builder, ".Size > 0") || !strings.Contains(l.builder, ".OrderBy") || has("offset") && !strings.Contains(l.builder, ".Page > 0") {
					return nil
				}
				if strings.Contains(l.builder, ".GroupBy") {
					body += "\n[GROUP BY {{分组字段}} [HAVING {{分组条件}}]]"
				}
				body += "\n[ORDER BY {{排序字段和方向}}]"
				switch {
				case !has("limit"):
					guard += " · Size ≤ 0"
				case has("[limit"):
					body += " [LIMIT {{Size}} [OFFSET {{(Page-1)*Size}}]]"
				case has("offset"):
					guard += " · Size > 0 且 Page > 0"
					body += " LIMIT {{Size}} OFFSET {{(Page-1)*Size}}"
				default:
					guard += " · Size > 0 且 Page ≤ 0"
					body += " LIMIT {{Size}}"
				}
			}
			add(guard, body)
		}
	}
	if len(result.Paths) == 0 {
		return nil
	}
	return result
}

var conditionalJoin = regexp.MustCompile(`if\s+\w+\s*\{\s*countQuery\s*\+=`)

// Only substitute clause boundaries whose position is backed by the builder.
// Where a subquery is built in another helper, do not append its predicates
// to the outer query (which would change the paginated set).
var scopeSelect = regexp.MustCompile("(?i)\"(SELECT [^\"\\n]+ FROM )\"\\s*\\+\\s*[[:word:].]+\\s*\\+\\s*\"( [[:word:]]+)\"")
var pageTable = regexp.MustCompile("(?i)\\) \\w+ JOIN (`?[a-zA-Z_]\\w*`?) (\\w+) ON ")
var dynamicWhere = regexp.MustCompile("(?i) FROM (`?[a-zA-Z_]\\w*`?) (\\w+)\\{\\{动态片段\\}\\} ORDER BY ")
var sourceWhere = regexp.MustCompile("(?i) FROM %s (\\w+)%s ORDER BY ")

func (l *sqlLocal) withFilters(b SQLBranch) string {
	text := b.SQL
	clauses := sqlPredicates(l.path.Query.Filters)
	if len(clauses) == 0 {
		return text
	}
	conditions := strings.Join(clauses, "\n    {{条件组合}} ")
	if hit := dynamicWhere.FindStringSubmatch(text); hit != nil {
		if source := sourceWhere.FindStringSubmatch(l.builder); source != nil && source[1] == hit[2] {
			text = strings.Replace(text, hit[0], " FROM "+hit[1]+" "+hit[2]+"\n[WHERE "+conditions+"]\nORDER BY ", 1)
		}
	} else if strings.Contains(text, " FROM (?) ") {
		table := pageTable.FindStringSubmatch(text)
		inner := scopeSelect.FindStringSubmatch(l.helper)
		if table != nil && inner != nil && strings.TrimSpace(inner[2]) == table[2] && strings.Contains(l.helper, " UNION ALL ") {
			base := inner[1] + table[1] + inner[2] + "\n  WHERE [" + conditions + " {{条件组合}} ]"
			// The helper can add one or more branches. Never assert both run.
			if len(l.scopes) == 2 {
				text = strings.Replace(text, " FROM (?) ", " FROM (\n["+base+l.scopes[0]+"]\n  [UNION ALL]\n["+base+l.scopes[1]+"]\n) ", 1)
			}
		}
	} else if strings.Contains(l.helper, " WHERE ") && strings.Contains(l.helper, "strings.Join(") && strings.Contains(l.helper, "\" AND \"") {
		// The main filter belongs to the first SELECT over the base relation,
		// which can be the inner ID page rather than the outer projection.
		if at := strings.Index(text, " WHERE "); at >= 0 {
			head, tail := text[:at], text[at+7:]
			field := strings.SplitN(clauses[0], ".", 2)
			if len(field) == 2 && strings.Contains(normalizeAI(head)+" ", " "+normalizeAI(field[0])+" ") {
				text = head + " WHERE [(" + conditions + ") AND ]" + tail
			}
		}
	}
	return text
}

// Follow the enclosing branch of the predicate literal itself, not other
// conditions mentioned by the model or other uses of the same column.
func predicateGuard(m *method, site ast.Node) string {
	var guards []string
	ast.Inspect(m.decl.Body, func(n ast.Node) bool {
		if n == nil || site.Pos() < n.Pos() || site.End() > n.End() {
			return false
		}
		switch b := n.(type) {
		case *ast.IfStmt:
			if site.Pos() < b.Body.Pos() {
				return true
			}
			expr := scrubSource([]byte(m.src.text(b.Cond)))
			if !strings.Contains(m.src.text(b.Cond), "`") && strings.Count(m.src.text(b.Cond), "\"") == 2 && strings.Contains(m.src.text(b.Cond), "\"\"") {
				expr = strings.Replace(expr, "\"…\"", "\"\"", 1)
			}
			if b.Else != nil && site.Pos() >= b.Else.Pos() {
				expr = "非(" + expr + ")"
			}
			guards = append(guards, expr)
		case *ast.CaseClause:
			if len(b.List) == 0 {
				guards = append(guards, "default")
			} else {
				var labels []string
				for _, v := range b.List {
					labels = append(labels, scrubSource([]byte(m.src.text(v))))
				}
				guards = append(guards, "case "+strings.Join(labels, ", "))
			}
		}
		return true
	})
	if len(guards) == 0 {
		return ""
	}
	return clipAI(strings.Join(guards, " 且 "), 300)
}

func filterDetails(q *DatabaseQuery) []string {
	out := slices.Clone(q.Filters)
	for i, x := range out {
		if hint := q.filterGuard[x]; hint != "" {
			out[i] += "　← " + hint
		}
	}
	return out
}

// Extract predicates appended by a local UNION builder. Its extra
// constraints are scoped to the inner query, never the outer row fetch.
func (src sqlSource) rangeBranches(fn *ast.FuncDecl) []string {
	var factory string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if ok && len(a.Rhs) == 1 && len(a.Lhs) == 1 {
			if closure, ok := a.Rhs[0].(*ast.FuncLit); ok && scopeSelect.MatchString(src.text(closure)) {
				factory = ident(a.Lhs[0])
			}
		}
		return true
	})
	if factory == "" {
		return nil
	}
	var branches []string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || ident(c.Fun) != factory {
			return true
		}
		var parts []string
		for _, arg := range c.Args {
			obj, ok := bare(arg).(*ast.CompositeLit)
			if !ok {
				return false
			}
			var field, op string
			for _, el := range obj.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				switch ident(kv.Key) {
				case "FieldName", "Column":
					field = lit(kv.Value)
					if f, ok := kv.Value.(*ast.CallExpr); ok && shortName(f.Fun) == "Sprintf" && len(f.Args) > 0 {
						tmpl := lit(f.Args[0])
						if strings.Contains(strings.ToUpper(tmpl), " IN (SELECT ") {
							field = strings.ReplaceAll(tmpl, "%s", "{{参数列表}}")
						}
					}
				case "Operator":
					op = map[string]string{"OperatorEq": " = ?", "OperatorNe": " <> ?", "OperatorIn": " IN (?)"}[shortName(kv.Value)]
				}
			}
			if field == "" || op == "" && !strings.Contains(strings.ToUpper(field), " IN (SELECT ") {
				return false
			}
			parts = append(parts, field+op)
		}
		if len(parts) > 0 {
			branches = append(branches, strings.Join(parts, " AND "))
		}
		return false
	})
	return branches
}
