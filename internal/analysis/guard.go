package analysis

import (
	"go/ast"
	"go/token"
	"regexp"
	"strings"
	"unicode"
)

func isErrorGuard(x *ast.BinaryExpr) bool {
	return ident(x.Y) == "nil" && (x.Op == token.EQL || x.Op == token.NEQ) && strings.HasSuffix(strings.ToLower(ident(x.X)), "err")
}

// Search only the current block and if initializer. Never borrow an operation
// from a sibling arm or from a later assignment to another error variable.
func (b *flowFrame) guardCall(s *ast.IfStmt, key string) *ast.CallExpr {
	for i := len(b.prior); i >= 0; i-- {
		stmt := s.Init
		if i < len(b.prior) {
			stmt = b.prior[i]
		}
		a, ok := stmt.(*ast.AssignStmt)
		if !ok {
			if stmt != nil {
				break
			}
			continue
		}
		for j, v := range a.Lhs {
			if ident(v) != key {
				continue
			}
			if len(a.Rhs) == 1 {
				j = 0
			}
			if j >= len(a.Rhs) {
				return nil
			}
			call, _ := a.Rhs[j].(*ast.CallExpr)
			return call
		}
	}
	return nil
}

var guardTerms = map[string]string{
	"with": "按", "copy": "复制数据", "supplier": "供应商", "pool": "池", "ids": "编号列表", "track": "跟踪", "info": "信息", "group": "集团", "mobile": "手机号", "phone": "电话", "smart": "智能", "skus": "SKU", "sku": "SKU",
	"app": "应用", "unbound": "未绑定", "calls": "通话", "call": "通话", "cached": "缓存", "retry": "重试",
	"tax": "税", "excluding": "不含", "show": "显示", "logo": "标志", "image": "图片", "bytes": "内容", "send": "发送",
	"code": "编码", "bom": "BOM", "main": "主", "analysis": "分析", "rules": "规则", "details": "详情",
}

func guardWords(s string) string { return translateWords(s, guardTerms) }

// Use only a short static action, never formatted arguments or an entire log.
var logAction = regexp.MustCompile(`^([\p{Han}][\p{Han}A-Za-z0-9]{1,16}?)失败`)

func (b *flowFrame) failureAction(st *ast.BlockStmt) string {
	for _, stmt := range st.List {
		e, ok := stmt.(*ast.ExprStmt)
		if !ok {
			continue
		}
		c, ok := e.X.(*ast.CallExpr)
		if !ok || !b.logCall(c) {
			continue
		}
		action := ""
		ast.Inspect(c, func(n ast.Node) bool {
			if v, ok := n.(*ast.BasicLit); ok && action == "" {
				if m := logAction.FindStringSubmatch(lit(v)); m != nil {
					action = m[1]
				}
			}
			return action == ""
		})
		if action != "" {
			return action
		}
	}
	return ""
}

func (b *flowFrame) guardAction(c *ast.CallExpr) string {
	if c == nil {
		return "操作"
	}
	name := shortName(c.Fun)
	switch name {
	case "BeginTx":
		return "开启事务"
	case "Get":
		if strings.Contains(strings.ToLower(b.raw(c.Fun)), "redis") {
			return "读取 Redis 缓存"
		}
		return "读取数据"
	case "ReadAll":
		return "读取完整内容"
	case "Close":
		return "关闭数据流"
	case "PostForm":
		return "提交表单"
	}
	op, by, _ := strings.Cut(name, "By")
	if strings.HasPrefix(op, "FindOneWith") {
		return "按条件查询单条记录"
	}
	if strings.HasPrefix(op, "Lock") {
		return "尝试锁定" + guardWords(op[4:])
	}
	prefix := ""
	if by != "" {
		prefix = "按" + guardWords(by)
	}
	if op == "Count" {
		return prefix + "统计记录数"
	}
	if strings.HasPrefix(op, "Count") {
		return prefix + "统计" + guardWords(op[5:]) + "数量"
	}
	if strings.HasSuffix(op, "Info") && !strings.HasPrefix(op, "Load") {
		return prefix + "查询" + guardWords(strings.TrimPrefix(op, "Get"))
	}
	if op == "" {
		return "操作"
	}
	return prefix + guardWords(op)
}

func (b *flowFrame) guardCaption(s *ast.IfStmt, x *ast.BinaryExpr) (string, string) {
	c := b.guardCall(s, ident(x.X))
	action := b.guardAction(c)
	success := x.Op == token.EQL
	if c != nil && ident(c.Fun) == "recover" {
		if success {
			return "是否未发生异常", ""
		}
		return "是否发生异常", ""
	}
	if !success && ast.Unparen(s.Cond) == x {
		if label := b.failureAction(s.Body); label != "" {
			action = label
		}
	}
	title := action + "是否失败"
	if success {
		title = action + "是否成功"
	}
	if cond, ok := ast.Unparen(s.Cond).(*ast.BinaryExpr); ok && cond.Op == token.LAND && ast.Unparen(cond.X) == x {
		check := ast.Unparen(cond.Y)
		neg, negative := check.(*ast.UnaryExpr)
		negative = negative && neg.Op == token.NOT
		if negative {
			check = ast.Unparen(neg.X)
		}
		if !success && errorCategory(check) == "是否未查到数据" {
			if negative && s.Else == nil {
				return title + "，无数据时继续处理", ""
			}
			if !negative && len(s.Body.List) == 1 {
				if r, ok := s.Body.List[0].(*ast.ReturnStmt); ok && len(r.Results) == 2 && ident(r.Results[1]) == "nil" && ident(r.Results[0]) != "" && ident(r.Results[0]) != "nil" {
					return title + "，无数据时返回已有结果", ""
				}
			}
			return title + "，若失败再区分是否无数据", ""
		}
		if c, ok := check.(*ast.CallExpr); !success && negative && ok && shortName(c.Fun) == "Is" && len(c.Args) == 2 && strings.HasSuffix(shortName(c.Args[1]), "NotFound") {
			return title + "，若失败再区分是否未找到记录", action + "时没有其他错误且结果不为空"
		}
		return title, ""
	}
	// Only describe the body when this predicate alone leads to it.
	if !leadsToBody(s.Cond, x) {
		return title, ""
	}
	effect := b.guardEffect(s, success)
	if effect != "" {
		title += "，" + effect
	}
	if !success && ast.Unparen(s.Cond) == x && strings.HasPrefix(effect, "成功才填充") {
		return title, action + "成功后，" + strings.TrimPrefix(effect, "成功才")
	}
	return title, ""
}

func (b *flowFrame) guardEffect(s *ast.IfStmt, success bool) string {
	for _, stmt := range s.Body.List {
		switch v := stmt.(type) {
		case *ast.BranchStmt:
			if v.Label == nil && v.Tok == token.CONTINUE && !success {
				return "失败则跳过当前项"
			}
			if v.Label == nil && v.Tok == token.BREAK && success && b.retryLoop && len(b.prior) > 0 {
				return "成功则停止重试"
			}
		case *ast.ExprStmt:
			if c, ok := v.X.(*ast.CallExpr); ok && !b.logCall(c) {
				if !success && strings.HasPrefix(shortName(c.Fun), "Retry") {
					return "失败则重试"
				}
				return ""
			}
		case *ast.IfStmt:
			if !success {
				if a, ok := v.Init.(*ast.AssignStmt); ok && len(a.Rhs) == 1 {
					if cast, ok := a.Rhs[0].(*ast.TypeAssertExpr); ok && cast.Type != nil {
						name := shortName(cast.Type)
						for _, suffix := range []string{"NotExist", "NotFound"} {
							if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
								return "若失败再检查" + guardWords(lastNoun(strings.TrimSuffix(name, suffix))) + "是否存在"
							}
						}
					}
				}
				if errorCategory(v.Cond) == "是否因锁竞争而失败" {
					return "若失败再检查锁竞争"
				}
			}
			if success && len(v.Body.List) > 0 {
				if a, ok := v.Init.(*ast.AssignStmt); ok && len(a.Rhs) == 1 && strings.Contains(strings.ToLower(b.raw(a.Rhs[0])), "cached") {
					if _, ok := v.Body.List[len(v.Body.List)-1].(*ast.ReturnStmt); ok {
						return "检查能否复用缓存结果"
					}
				}
			}
			return ""
		case *ast.AssignStmt:
			if !success && len(v.Rhs) == 1 && len(v.Lhs) == 1 && ident(v.Lhs[0]) != "_" {
				if msg := lit(v.Rhs[0]); msg != "" && len([]rune(msg)) < 20 {
					return "失败则设置" + guardWords(shortName(v.Lhs[0])) + "为「" + msg + "」"
				}
				if strings.HasSuffix(strings.ToLower(strings.TrimSuffix(b.raw(v.Rhs[0]), ")")), "failed") {
					return "失败则将" + guardWords(shortName(v.Lhs[0])) + "标为失败"
				}
				return ""
			}
		case *ast.ReturnStmt:
			if success || len(v.Results) == 0 {
				return ""
			}
			r := v.Results[0]
			if lit(r) == "error" {
				return "失败则返回错误标记"
			}
			if c, ok := r.(*ast.CallExpr); ok && strings.Contains(strings.ToLower(shortName(c.Fun)), "cache") {
				return "失败则使用缓存结果"
			}
			if name := ident(r); name != "" && name != "nil" && name != "err" && name != "e" {
				if strings.HasPrefix(name, "show") && len(name) > 4 && name[4] >= 'A' && name[4] <= 'Z' {
					return "失败则保留原有显示设置"
				}
				if name == "resp" || name == "response" {
					return "失败则返回已获取的数据"
				}
				if name == "true" || name == "false" {
					return "失败则返回" + words(name)
				}
				return "失败则返回已有" + guardWords(name)
			}
			return ""
		}
	}
	if other, ok := s.Else.(*ast.BlockStmt); ok && !success && len(other.List) == 1 {
		if a, ok := other.List[0].(*ast.AssignStmt); ok && len(a.Lhs) == 1 && a.Tok == token.ASSIGN && shortName(a.Lhs[0]) != "" && shortName(a.Lhs[0]) != "_" {
			return "成功才填充" + guardWords(shortName(a.Lhs[0]))
		}
	}
	return ""
}

func lastNoun(s string) string {
	if i := strings.LastIndexFunc(s, unicode.IsUpper); i >= 0 {
		return s[i:]
	}
	return s
}

func leadsToBody(e ast.Expr, guard *ast.BinaryExpr) bool {
	e = ast.Unparen(e)
	if e == guard {
		return true
	}
	x, ok := e.(*ast.BinaryExpr)
	if !ok {
		return false
	}
	switch x.Op {
	case token.LOR:
		return leadsToBody(x.X, guard) || leadsToBody(x.Y, guard)
	case token.LAND:
		return leadsToBody(x.Y, guard)
	}
	return false
}

func errorCategory(e ast.Expr) string {
	switch c := e.(type) {
	case *ast.CallExpr:
		if len(c.Args) != 2 {
			return ""
		}
		if name := shortName(c.Args[1]); shortName(c.Fun) == "Is" && (strings.HasSuffix(name, "PreemptLock") || strings.HasSuffix(name, "LockBusy") || strings.HasSuffix(name, "LockContended")) {
			return "是否因锁竞争而失败"
		}
		if code, ok := c.Args[1].(*ast.CallExpr); ok && strings.HasSuffix(shortName(code.Fun), "NoData") && strings.Contains(shortName(c.Fun), "ErrCode") {
			return "是否未查到数据"
		}
	case *ast.BinaryExpr:
		if c.Op == token.EQL && (lit(c.Y) == "NoData" || strings.HasSuffix(lit(c.Y), ":NoData")) {
			if call, ok := c.X.(*ast.CallExpr); ok && shortName(call.Fun) == "Error" {
				return "是否未查到数据"
			}
		}
	}
	return ""
}
