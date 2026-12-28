package analysis

import (
	"go/ast"
	"go/token"
	"strings"
)

var decisionTerms = map[string]string{
	"fields": "字段", "mock": "模拟", "member": "会员", "employee": "员工", "no": "编号",
	"pending": "待处理", "disabled": "已停用", "data": "数据", "in": "请求",
	"input": "输入", "output": "输出", "actual": "实际", "expected": "预期",
}

func decisionWords(name string) string { return translateWords(name, decisionTerms) }

// Preserve the receiver when two fields would otherwise have identical labels.
func comparisonOwner(e ast.Expr) string {
	e = ast.Unparen(e)
	if c, ok := e.(*ast.CallExpr); ok && len(c.Args) == 0 {
		e = c.Fun
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		return decisionWords(shortName(sel.X))
	}
	return ""
}

func (b *flowFrame) emptySubject(e ast.Expr) string {
	if call, ok := e.(*ast.CallExpr); ok && shortName(call.Fun) == "TrimSpace" && len(call.Args) == 1 {
		e = call.Args[0]
		if get, ok := e.(*ast.CallExpr); ok && shortName(get.Fun) == "Get" && len(get.Args) > 0 {
			if key := lit(get.Args[len(get.Args)-1]); baseKeyName.MatchString(key) {
				return decisionWords(key)
			}
		}
	}
	return b.phrase(e)
}

// Describe the true arm. Negation must never invert the meaning of the edges.
func (b *flowFrame) decision(e ast.Expr) string {
	switch x := ast.Unparen(e).(type) {
	case *ast.BinaryExpr:
		if x.Op == token.LAND || x.Op == token.LOR {
			op := "且"
			if x.Op == token.LOR {
				op = "或"
			}
			left, right := b.decision(x.X), b.decision(x.Y)
			for _, side := range []struct {
				e    ast.Expr
				text *string
			}{{x.X, &left}, {x.Y, &right}} {
				if bin, ok := ast.Unparen(side.e).(*ast.BinaryExpr); ok && bin.Op == token.LOR && x.Op == token.LAND {
					*side.text = "（" + *side.text + "）"
				}
			}
			return left + op + right
		}
		if x.Op != token.EQL && x.Op != token.NEQ {
			break
		}
		eq := x.Op == token.EQL
		left, right := x.X, x.Y
		if _, ok := left.(*ast.BasicLit); ok {
			left, right = right, left
		}
		if v, ok := right.(*ast.BasicLit); ok && v.Kind == token.STRING {
			value := lit(v)
			if value == "" {
				subject := b.emptySubject(left)
				if eq {
					return subject + "为空"
				}
				return subject + "不为空"
			}
			if value == "true" || value == "false" {
				name := shortName(left)
				if name != "" {
					if eq && value == "true" {
						return "已启用" + decisionWords(name)
					}
					if eq {
						return "已关闭" + decisionWords(name)
					}
				}
			}
		}
		if eq && ident(right) == "nil" && !isErrorGuard(x) {
			subject := b.phrase(left)
			if strings.HasSuffix(subject, "缓存") {
				return subject + "未配置"
			}
			if subject == "请求" {
				return "缺少请求参数"
			}
		}
		if eq && b.raw(right) == "0" {
			if c, ok := left.(*ast.CallExpr); ok && ident(c.Fun) == "len" && len(c.Args) == 1 && words(ident(c.Args[0])) == "行" {
				return "未查到记录"
			}
		}
		if label := b.phrase(left); label == b.phrase(right) && b.raw(left) != b.raw(right) {
			a, z := comparisonOwner(left), comparisonOwner(right)
			if a != "" && z != "" && a != z {
				cmp := "不一致"
				if eq {
					cmp = "一致"
				}
				if z == "请求" {
					return a + "的" + label + "与请求值" + cmp
				}
				return a + "与" + z + "中的" + label + cmp
			}
			op := "不等于"
			if eq {
				op = "等于"
			}
			return b.raw(left) + op + b.raw(right)
		}
	case *ast.UnaryExpr:
		if x.Op == token.NOT {
			if c, ok := x.X.(*ast.CallExpr); ok {
				name := shortName(c.Fun)
				if strings.HasSuffix(name, "Only") && len(c.Args) == 0 {
					return "不限于" + decisionWords(strings.TrimSuffix(strings.TrimPrefix(name, "Get"), "Only"))
				}
				if strings.EqualFold(name, "isValid") && len(c.Args) > 0 {
					if ix, ok := c.Args[0].(*ast.IndexExpr); ok && b.raw(ix.Index) == "0" && words(ident(ix.X)) == "行" {
						if len(c.Args) > 1 && strings.HasSuffix(shortName(c.Args[1]), "Seconds") {
							return "首条记录已过期"
						}
						return "首条记录无效"
					}
				}
			}
		}
	case *ast.CallExpr:
		if len(x.Args) == 0 {
			name := strings.TrimPrefix(shortName(x.Fun), "Get")
			if strings.HasSuffix(name, "Only") && len(name) > 4 {
				return "仅使用" + decisionWords(strings.TrimSuffix(name, "Only"))
			}
			if strings.HasSuffix(name, "Disabled") {
				return decisionWords(strings.TrimSuffix(name, "Disabled")) + "功能已停用"
			}
		}
	}
	return b.phrase(e)
}
