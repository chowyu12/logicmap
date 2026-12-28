package analysis

import (
	"regexp"
	"slices"
	"strings"
)

const sqlUnknown = "{{动态片段}}"

type TableGroup struct {
	Table  string
	Routes int
	Paths  []int
}

func (out *CallerReport) groupSQL() {
	groups := map[string]*TableGroup{}
	for i, p := range out.Matches {
		tables := p.Query.Tables
		if len(tables) == 0 {
			tables = []string{"表名未确认"}
		}
		for _, t := range tables {
			if groups[t] == nil {
				groups[t] = &TableGroup{Table: t}
			}
			g := groups[t]
			if len(g.Paths) == 0 || g.Paths[len(g.Paths)-1] != i {
				g.Paths = append(g.Paths, i)
			}
		}
	}
	for _, g := range groups {
		seen := map[[2]string]bool{}
		for _, i := range g.Paths {
			p := out.Matches[i]
			seen[[2]string{p.Method, p.Path}] = true
		}
		g.Routes = len(seen)
		out.TableGroups = append(out.TableGroups, *g)
	}
	slices.SortFunc(out.TableGroups, func(a, b TableGroup) int {
		if a.Routes != b.Routes {
			return b.Routes - a.Routes
		}
		return strings.Compare(a.Table, b.Table)
	})
}

var sqlOrderClause = regexp.MustCompile("(?i)^[a-z0-9_.`]+( (asc|desc))?(, *[a-z0-9_.`]+( (asc|desc))?)*$")
var sqlColumn = regexp.MustCompile("^[a-zA-Z0-9_.`]+$")

// Conditional predicates are alternatives, not a single unconditional WHERE.
func queryTemplate(q *DatabaseQuery) {
	if q.SQL != "" || len(q.Tables) == 0 {
		return
	}
	cols := strings.Join(q.Columns, ", ")
	if cols == "" {
		cols = "{{查询字段}}"
	}
	from := q.Tables[0]
	if q.sqlFrom != "" {
		from = q.sqlFrom
	}
	if q.Shard || q.Alternatives {
		from = "{{运行时表名}}"
	}
	text := "SELECT " + cols + "\nFROM " + from
	if len(q.sqlJoins) > 0 {
		for _, j := range q.sqlJoins {
			text += "\n[" + j + "]"
		}
	} else if len(q.Tables) > 1 && q.sqlFrom == "" {
		text += "\n/* 关联表候选: " + strings.Join(q.Tables[1:], ", ") + " */"
	}
	predicates := sqlPredicates(q.Filters)
	// Render a bindable example only when every predicate can be represented
	// and the model defines how to combine them. Validate the final syntax.
	if len(predicates) > 0 && len(predicates) == len(q.Filters) && len(q.Tables) == 1 && !q.Shard && !q.Alternatives && q.sqlFrom == "" && q.defaultAnd && len(q.Columns) > 0 && !strings.Contains(cols, "{{") {
		example := text + "\nWHERE " + strings.Join(predicates, "\n  AND ")
		order := strings.TrimPrefix(strings.TrimPrefix(q.Order, "默认"), "按 ")
		order = strings.NewReplacer(" 降序", " DESC", " 升序", " ASC", "、", ", ").Replace(order)
		if sqlOrderClause.MatchString(order) {
			example += "\nORDER BY " + order
		}
		if strings.Contains(q.Pagination, "偏移") {
			example += "\nLIMIT ? OFFSET ?"
		} else if q.Pagination == "仅取一条" {
			example += "\nLIMIT 1"
		}
		if parsed := parsedCallerSQL(example); parsed != nil && len(parsed.Rules) == 0 && len(parsed.Tables) == 1 && parsed.Tables[0] == q.Tables[0] {
			q.SQL = example
			q.SQLKind = "示例 SQL · 默认 AND，假设已识别筛选项均生效，范围含两端"
			return
		}
	}
	if len(predicates) > 0 {
		text += "\n[WHERE " + strings.Join(predicates, "\n  {{条件组合}} ") + "]"
	}
	if len(q.Filters) > len(predicates) {
		text += "\n{{按请求组装 WHERE}}"
	}
	if q.Order != "" {
		sort := strings.TrimPrefix(strings.TrimPrefix(q.Order, "默认"), "按 ")
		sort = strings.NewReplacer(" 降序", " DESC", " 升序", " ASC", "、", ", ").Replace(sort)
		text += "\n[ORDER BY " + sort + "]"
	}
	if q.Pagination != "" {
		if strings.Contains(q.Pagination, "偏移") {
			text += "\n[LIMIT ? [OFFSET ?]]"
		} else {
			text += "\n[LIMIT ?]"
		}
	}
	q.SQL = text
	q.SQLKind = "结构重建 · 非执行原文"
}

// SelectTableGroup keeps zero-based path references valid in filtered JSON.
func (out *CallerReport) SelectTableGroup(name string) bool {
	for _, g := range out.TableGroups {
		if g.Table != name {
			continue
		}
		selected := make([]CallerPath, 0, len(g.Paths))
		seen := map[int]bool{}
		refs := make([]int, len(g.Paths))
		for i, index := range g.Paths {
			path := out.Matches[index]
			selected = append(selected, path)
			seen[path.apiIndex] = true
			refs[i] = i
		}
		g.Paths = refs
		out.TableGroups = []TableGroup{g}
		out.Matches = selected
		out.MatchedAPIs = len(seen)
		out.DistinctRoutes = g.Routes
		return true
	}
	return false
}

func sqlPredicates(filters []string) []string {
	var predicates []string
	for _, filter := range filters {
		field, op, ok := strings.Cut(filter, " · ")
		if !ok || !sqlColumn.MatchString(field) {
			continue
		}
		if strings.Contains(op, "第 1 项为起点，第 2 项为终点，包含边界") {
			predicates = append(predicates, field+" BETWEEN ? AND ?")
			continue
		}
		if strings.HasPrefix(op, "按条件传入") {
			predicates = append(predicates, field+" {{比较符}} ?")
			continue
		}
		for _, pair := range [][2]string{{"等于", "= ?"}, {"大于等于", ">= ?"}, {"小于等于", "<= ?"}, {"大于", "> ?"}, {"小于", "< ?"}, {"不等于", "<> ?"}, {"属于", "IN (?)"}, {"模糊匹配", "LIKE ?"}} {
			if strings.HasPrefix(op, pair[0]) {
				predicates = append(predicates, field+" "+pair[1])
				break
			}
		}
	}
	return predicates
}
