package analysis

import (
	"fmt"

	"slices"
	"strings"

	sql "github.com/xwb1989/sqlparser"
)

type DatabaseTarget struct{ Table, Column, Access string }
type DatabaseAccess struct {
	Operation              string
	Read, Write, Candidate bool
	Roles                  []string
	Site                   Location
}

func DatabaseCallers(paths []string, t DatabaseTarget) (CallerReport, error) {
	t.Table = strings.TrimSpace(t.Table)
	t.Column = strings.TrimSpace(t.Column)
	if t.Table == "" || t.Access != "" && t.Access != "read" && t.Access != "write" {
		return CallerReport{}, fmt.Errorf("请指定 -table 表名，-access 可选 read 或 write")
	}
	return callers(paths, "", TraceOptions{Root: -1, Repo: -1}, &t, nil, nil)
}
func (t DatabaseTarget) table(name string) bool {
	return strings.EqualFold(name, t.Table) || !strings.Contains(t.Table, ".") && strings.EqualFold(name[strings.LastIndex(name, ".")+1:], t.Table)
}
func (t DatabaseTarget) accepts(a DatabaseAccess) bool {
	return a.Read && t.Access != "write" || a.Write && t.Access != "read"
}
func (a *DatabaseAccess) role(name string, write bool) {
	if !slices.Contains(a.Roles, name) {
		a.Roles = append(a.Roles, name)
	}
	if write {
		a.Write = true
	} else {
		a.Read = true
	}
}

// Qualify each field in its own SELECT scope. Don't assign a joined table's
// columns to the target or interpret string literals and aliases as reads.
func (t DatabaseTarget) statement(stmt sql.Statement) DatabaseAccess {
	var a DatabaseAccess
	aliases := map[string]bool{}
	tables := 0
	var joins []sql.JoinCondition
	bind := func(from sql.TableExprs) {
		sql.Walk(func(n sql.SQLNode) (bool, error) {
			switch x := n.(type) {
			case *sql.JoinTableExpr:
				joins = append(joins, x.Condition)
			case *sql.AliasedTableExpr:
				tables++
				if v, ok := x.Expr.(sql.TableName); ok && t.table(strings.TrimPrefix(v.Qualifier.String()+"."+v.Name.String(), ".")) {
					alias := x.As.String()
					if alias == "" {
						alias = v.Name.String()
					}
					aliases[strings.ToLower(alias)] = true
				}
				return false, nil
			}
			return true, nil
		}, from)
	}
	field := func(c *sql.ColName) bool {
		if len(aliases) == 0 || !strings.EqualFold(c.Name.String(), t.Column) {
			return false
		}
		if !c.Qualifier.IsEmpty() {
			return aliases[strings.ToLower(c.Qualifier.Name.String())]
		}
		if tables > 1 {
			a.Candidate = true
		}
		return true
	}
	read := func(role string, nodes ...sql.SQLNode) {
		if t.Column == "" || len(aliases) == 0 {
			return
		}
		sql.Walk(func(n sql.SQLNode) (bool, error) {
			switch x := n.(type) {
			case *sql.Subquery:
				return false, nil
			case *sql.ColName:
				if field(x) {
					a.role(role, false)
				}
			}
			return true, nil
		}, nodes...)
	}
	updates := func(exprs sql.UpdateExprs) {
		for _, e := range exprs {
			if field(e.Name) {
				a.role("赋值", true)
			}
			read("计算", e.Expr)
		}
	}
	switch s := stmt.(type) {
	case *sql.Select:
		bind(s.From)
		a.Operation = "SELECT"
		if len(aliases) > 0 && t.Column == "" {
			a.role("查询", false)
		}
		for _, expr := range s.SelectExprs {
			if star, ok := expr.(*sql.StarExpr); ok && t.Column != "" && len(aliases) > 0 && (star.TableName.IsEmpty() || aliases[strings.ToLower(star.TableName.Name.String())]) {
				a.role("通配列", false)
				a.Candidate = true
			}
		}
		read("读取列", s.SelectExprs)
		read("筛选", s.Where, s.Having)
		read("排序", s.OrderBy)
		read("分组", s.GroupBy)
	case *sql.Update:
		bind(s.TableExprs)
		a.Operation = "UPDATE"
		if t.Column == "" && len(aliases) > 0 {
			for _, e := range s.Exprs {
				if e.Name.Qualifier.IsEmpty() || aliases[strings.ToLower(e.Name.Qualifier.Name.String())] {
					a.role("更新", true)
				}
			}
			if !a.Write {
				a.role("关联", false)
			}
		}
		updates(s.Exprs)
		read("筛选", s.Where)
		read("排序", s.OrderBy)
	case *sql.Delete:
		bind(s.TableExprs)
		a.Operation = "DELETE"
		if len(aliases) > 0 && t.Column == "" {
			del := len(s.Targets) == 0
			for _, v := range s.Targets {
				del = del || aliases[strings.ToLower(v.Name.String())]
			}
			if del {
				a.role("删除", true)
			} else {
				a.role("关联", false)
			}
		}
		read("筛选", s.Where)
		read("排序", s.OrderBy)
	case *sql.Insert:
		if !t.table(strings.TrimPrefix(s.Table.Qualifier.String()+"."+s.Table.Name.String(), ".")) {
			return a
		}
		a.Operation = strings.ToUpper(s.Action)
		aliases[strings.ToLower(s.Table.Name.String())] = true
		if t.Column == "" {
			a.role("写入", true)
		}
		for _, v := range s.Columns {
			if strings.EqualFold(v.String(), t.Column) {
				a.role("写入", true)
			}
		}
		updates(sql.UpdateExprs(s.OnDup))
	}
	for _, j := range joins {
		read("关联", j.On)
		for _, v := range j.Using {
			if len(aliases) > 0 && strings.EqualFold(v.String(), t.Column) {
				a.role("关联", false)
			}
		}
	}
	return a
}
