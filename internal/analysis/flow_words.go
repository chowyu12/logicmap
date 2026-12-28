package analysis

import (
	"go/ast"
	"go/token"
	"strings"
	"unicode"
)

// Translate common identifier components. Preserve unknown words, so an
// unfamiliar domain or a new framework never needs a package-specific rule.
var terms = map[string]string{
	"latest": "最新批次", "page": "页码", "batch": "批量", "insert": "插入", "inserted": "已写入", "company": "企业", "log": "记录", "statistics": "统计", "one": "单条记录", "refresh": "强制刷新", "duration": "时长", "sec": "秒", "from": "来自", "mark": "标记", "hit": "命中", "market": "市场", "conditions": "条件", "decimal": "小数", "benchmark": "基准", "all": "全部", "call": "调用", "dimensions": "筛选维度",

	"common": "通用", "dir": "目录", "parsed": "解析结果", "nums": "编号集合", "stringify": "转换为文本", "field": "字段", "attach": "附加", "body": "正文", "struct": "检查结构", "formatting": "格式化", "sprint": "拼接文本", "sprintf": "生成文本", "slice": "切片", "sorts": "排序",
	"is":         "是否",
	"has":        "有",
	"can":        "可以",
	"not":        "非",
	"off":        "休息",
	"working":    "工作",
	"day":        "日",
	"days":       "天",
	"date":       "日期",
	"today":      "今天",
	"holiday":    "节假日",
	"shift":      "调休",
	"week":       "周",
	"time":       "时间",
	"month":      "月",
	"start":      "起始",
	"end":        "结束",
	"now":        "当前时间",
	"current":    "当前",
	"index":      "序号",
	"count":      "数量",
	"total":      "总额",
	"num":        "编号",
	"number":     "编号",
	"key":        "键",
	"id":         "编号",
	"value":      "值",
	"item":       "当前项",
	"items":      "各项",
	"list":       "列表",
	"map":        "映射",
	"data":       "数据",
	"row":        "行",
	"rows":       "行",
	"header":     "表头",
	"column":     "列",
	"columns":    "列",
	"file":       "文件",
	"doc":        "文档",
	"csv":        "CSV",
	"url":        "链接",
	"path":       "路径",
	"content":    "内容",
	"result":     "结果",
	"code":       "编码",
	"type":       "类型",
	"version":    "版本",
	"score":      "评分",
	"threshold":  "阈值",
	"default":    "默认",
	"matched":    "已匹配",
	"unmatched":  "未匹配",
	"dropped":    "已丢弃",
	"kept":       "保留的",
	"title":      "标题",
	"serial":     "序列",
	"exists":     "存在",
	"empty":      "为空",
	"valid":      "有效",
	"invalid":    "无效",
	"parameter":  "参数",
	"params":     "参数",
	"req":        "请求",
	"request":    "请求",
	"resp":       "响应",
	"response":   "响应",
	"err":        "错误",
	"error":      "错误",
	"internal":   "内部",
	"server":     "服务",
	"client":     "客户端",
	"bad":        "错误",
	"success":    "成功",
	"fail":       "失败",
	"failed":     "失败",
	"status":     "状态",
	"message":    "消息",
	"msg":        "消息",
	"reason":     "原因",
	"name":       "名称",
	"language":   "语言",
	"lang":       "语言",
	"format":     "格式化",
	"json":       "JSON",
	"token":      "令牌",
	"config":     "配置",
	"enabled":    "已启用",
	"user":       "用户",
	"order":      "订单",
	"orders":     "订单",
	"amount":     "金额",
	"price":      "价格",
	"coupon":     "优惠券",
	"stock":      "库存",
	"inventory":  "库存",
	"payment":    "支付",
	"paid":       "已支付",
	"balance":    "余额",
	"account":    "账户",
	"product":    "商品",
	"cart":       "购物车",
	"address":    "地址",
	"email":      "邮箱",
	"phone":      "电话",
	"event":      "事件",
	"record":     "记录",
	"cache":      "缓存",
	"database":   "数据库",
	"permission": "权限",
	"access":     "访问",
	"role":       "角色",
	"limit":      "上限",
	"size":       "大小",
	"available":  "可用",
	"ok":         "成功",
	"found":      "已找到",
	"missing":    "缺失",
	"active":     "生效",
	"disabled":   "已禁用",
	"new":        "创建",
	"create":     "创建",
	"add":        "添加",
	"build":      "生成",
	"calculate":  "计算",
	"compute":    "计算",
	"check":      "检查",
	"validate":   "校验",
	"verify":     "验证",
	"parse":      "解析",
	"load":       "加载",
	"read":       "读取",
	"write":      "写入",
	"fetch":      "获取",
	"get":        "获取",
	"set":        "设置",
	"save":       "保存",
	"persist":    "持久化",
	"update":     "更新",
	"delete":     "删除",
	"remove":     "移除",
	"filter":     "筛选",
	"find":       "查找",
	"search":     "搜索",
	"query":      "查询",
	"lock":       "锁定",
	"unlock":     "解锁",
	"reserve":    "预留",
	"release":    "释放",
	"deduct":     "扣减",
	"apply":      "使用",
	"publish":    "发布",
	"send":       "发送",
	"submit":     "提交",
	"cancel":     "取消",
	"confirm":    "确认",
	"refund":     "退款",
	"charge":     "扣款",
	"authorize":  "授权",
	"upload":     "上传",
	"download":   "下载",
	"generate":   "生成",
	"encode":     "编码",
	"decode":     "解码",
	"convert":    "转换",
	"return":     "返回",
	"handle":     "处理",
	"process":    "处理",
	"ensure":     "确保存在",
	"append":     "追加",
	"trim":       "去除首尾字符",
	"space":      "空白",
	"string":     "字符串",
	"strings":    "字符串",
	"split":      "拆分",
	"join":       "合并",
	"sort":       "排序",
	"run":        "执行",
	"entry":      "入口",
	"evaluate":   "评估",
	"allowed":    "允许",
	"allow":      "允许",
	"reject":     "拒绝",
	"blocked":    "已拦截",
	"extra":      "额外",
	"discount":   "折扣",
	"amounts":    "金额",
	"min":        "最小",
	"max":        "最大",
	"first":      "首个",
	"last":       "最后",
	"next":       "下一个",
	"previous":   "上一个",
	"resulting":  "生成的",
	"source":     "原始",
	"target":     "目标",
	"raw":        "原始值",
	"text":       "文本",
	"length":     "长度",
	"int":        "整数",
	"bool":       "布尔值",
	"true":       "是",
	"false":      "否",
	"nil":        "空",
}

func words(name string) string { return translateWords(name, nil) }
func translateWords(name string, extra map[string]string) string {
	switch strings.ToLower(name) {
	case "pagesize":
		return "每页条数"
	case "errnotfound":
		return "未找到记录"
	case "dbstrictmode", "isdbstrictmode":
		return "数据库严格模式"
	case "markcachehit":
		return "标记缓存命中"
	case "marshal":
		return "序列化数据"
	case "unmarshal":
		return "解析数据"
	case "assert":
		return "检查条件"
	}

	r := []rune(name)
	var out strings.Builder
	start := 0
	flush := func(i int) {
		if start >= i {
			return
		}
		w := string(r[start:i])
		if zh := extra[strings.ToLower(w)]; zh != "" {
			out.WriteString(zh)
		} else if zh := terms[strings.ToLower(w)]; zh != "" {
			out.WriteString(zh)
		} else {
			out.WriteString(w)
		}
	}
	for i, c := range r {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			flush(i)
			start = i + 1
			continue
		}
		if i > start && unicode.IsUpper(c) && (unicode.IsLower(r[i-1]) || unicode.IsDigit(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1])) {
			flush(i)
			start = i
		}
	}
	flush(len(r))
	return out.String()
}
func shortName(e ast.Expr) string {
	if sel, ok := bare(e).(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}
	return ident(e)
}
func (b *flowFrame) phrase(e ast.Expr) string {
	if e == nil {
		return ""
	}
	switch v := e.(type) {
	case *ast.Ident:
		if t := b.names[v.Name]; t != "" {
			return t
		}
		return words(v.Name)
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			return "「" + lit(v) + "」"
		}
	case *ast.ParenExpr:
		return "（" + b.phrase(v.X) + "）"
	case *ast.UnaryExpr:
		if v.Op == token.AND {
			return b.phrase(v.X)
		}
		if v.Op == token.NOT && ident(v.X) != "" {
			if name := b.phrase(v.X); !strings.HasPrefix(name, "是否") {
				return "不" + name
			}
		}
		if v.Op == token.NOT {
			if name := b.phrase(v.X); strings.HasPrefix(name, "是否") {
				return "是否非" + strings.TrimPrefix(name, "是否")
			}
			return "未满足：" + b.phrase(v.X)
		}
	case *ast.BinaryExpr:
		x, y := b.phrase(v.X), b.phrase(v.Y)
		if sel, ok := v.Y.(*ast.SelectorExpr); ok && sel.Sel.Name == "Nil" && strings.Contains(b.f.imports[ident(sel.X)], "redis") {
			if v.Op == token.EQL {
				return "Redis 缓存是否未命中"
			}
			if v.Op == token.NEQ {
				return "是否为缓存未命中以外的错误"
			}
		}
		if shortName(v.Y) == "ErrNoRows" {
			y = "未查到记录"
		}
		if isErrorGuard(v) {
			if v.Op == token.NEQ {
				return "操作是否失败"
			}
			return "操作是否成功"
		}
		if v.Op == token.LOR || v.Op == token.LAND {
			l, ok := v.X.(*ast.BinaryExpr)
			r, ok2 := v.Y.(*ast.BinaryExpr)
			if ok && ok2 && l.Op == token.EQL && r.Op == token.EQL && b.raw(l.X) == b.raw(r.X) && v.Op == token.LOR {
				return b.phrase(l.X) + "是" + b.phrase(l.Y) + "或" + b.phrase(r.Y)
			}
		}
		if op := map[token.Token]string{token.EQL: "等于", token.NEQ: "不等于", token.LSS: "小于", token.GTR: "大于", token.LEQ: "不超过", token.GEQ: "至少为", token.LAND: "且", token.LOR: "或", token.ADD: "加", token.SUB: "减", token.MUL: "乘以", token.QUO: "除以"}[v.Op]; op != "" {
			return x + op + y
		}
	case *ast.IndexExpr:
		return b.phrase(v.X) + "中的" + b.phrase(v.Index)
	case *ast.SelectorExpr:
		if b.f.imports[ident(v.X)] == "time" {
			return b.expr(v)
		}
		if strings.Contains(v.Sel.Name, "_") {
			for _, s := range []string{"Yes", "No", "True", "False"} {
				if strings.HasSuffix(v.Sel.Name, s) {
					if s == "Yes" || s == "True" {
						return "是"
					}
					return "否"
				}
			}
		}
		return words(v.Sel.Name)
	case *ast.TypeAssertExpr:
		return b.phrase(v.X) + "符合指定类型"
	case *ast.CompositeLit:
		if len(v.Elts) == 0 && strings.HasSuffix(shortName(v.Type), "Resp") {
			return "空响应"
		}
		var fields []string
		for _, el := range v.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				key := strings.Trim(b.phrase(kv.Key), "「」")
				val := b.phrase(kv.Value)
				if strings.EqualFold(ident(kv.Key), "total") && val == key && b.graph != nil {
					if _, count := listContract(b.graph.API); count {
						key, val = "总记录数", "总记录数"
					}
				}
				if strings.HasPrefix(key, "是否") && (val == "是" || val == "否") {
					if val == "是" {
						fields = append(fields, "是"+strings.TrimPrefix(key, "是否"))
					} else {
						fields = append(fields, "不是"+strings.TrimPrefix(key, "是否"))
					}
					continue
				}
				if key+"等于是" == val {
					val = key
				}
				if key == "总额" && strings.Contains(val, "数量") && b.graph != nil {
					if _, count := listContract(b.graph.API); count {
						key = "总记录数"
					}
				}
				if key == val {
					fields = append(fields, key)
				} else {
					fields = append(fields, key+"为"+val)
				}
			}
		}
		if len(fields) > 0 {
			return strings.Join(fields, "，")
		}
		return words(shortName(v.Type))
	case *ast.CallExpr:
		name := shortName(v.Fun)
		switch name {
		case "Commit":
			return "提交事务"
		case "Rollback":
			return "回滚事务"
		case "BeginTx":
			return "开启事务"
		case "recover":
			return "捕获异常"
		}
		if name == "Errorf" && len(v.Args) > 0 && lit(v.Args[0]) != "" {
			return b.phrase(v.Args[0])
		}
		if name == "Is" && len(v.Args) == 2 {
			if x, ok := v.Fun.(*ast.SelectorExpr); ok && b.f.imports[ident(x.X)] == "errors" {
				if shortName(v.Args[1]) == "ErrNotFound" {
					return "是否未查到记录"
				}
				return "错误是否为 " + shortName(v.Args[1])
			}
		}
		if name == "Unix" && len(v.Args) == 0 {
			if x, ok := v.Fun.(*ast.SelectorExpr); ok && shortNameFromCall(x.X) == "Now" {
				return "当前时间戳"
			}
		}
		if name == "Unix" && len(v.Args) == 0 {
			if x, ok := v.Fun.(*ast.SelectorExpr); ok {
				return "将" + b.phrase(x.X) + "转换为秒级时间戳"
			}
		}
		// Recognize pagination by the arguments at this call site, independent
		// of the model package, receiver name or concrete request type.
		if strings.HasSuffix(name, "List") || name == "Find" || name == "Query" {
			for _, arg := range v.Args {
				lit, ok := bare(arg).(*ast.CompositeLit)
				if !ok {
					continue
				}
				var page, size, filters bool
				for _, elt := range lit.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						switch strings.ToLower(ident(kv.Key)) {
						case "page", "offset", "pageno":
							page = true
						case "pagesize", "limit", "size":
							size = true
						case "condition", "where", "filter", "filters":
							filters = true
						}
					}
				}
				if page && size && filters {
					return "按分页参数和筛选条件查询记录"
				}
			}
		}
		if name == "Parse" && len(v.Args) > 0 && ident(v.Args[len(v.Args)-1]) != "" && strings.HasSuffix(strings.ToLower(ident(v.Args[len(v.Args)-1])), "req") {
			return "解析请求参数"
		}
		if name == "Strings" && len(v.Args) > 0 {
			return "处理字符串字段"
		}
		if name == "Slice" && len(v.Args) > 1 {
			if _, ok := v.Args[1].(*ast.FuncLit); ok {
				return "排序：" + b.phrase(v.Args[0])
			}
		}
		if name == "Sprintf" && len(v.Args) > 0 && lit(v.Args[0]) != "" {
			text := lit(v.Args[0])
			for _, arg := range v.Args[1:] {
				i := strings.Index(text, "%")
				if i < 0 || i+1 >= len(text) {
					break
				}
				text = text[:i] + b.phrase(arg) + text[i+2:]
			}
			return text
		}
		if name == "len" && len(v.Args) == 1 {
			return b.phrase(v.Args[0]) + "的数量"
		}
		if name == "append" && len(v.Args) > 1 {
			if c, ok := v.Args[1].(*ast.CallExpr); ok && len(c.Args) == 1 && isConversion(shortName(c.Fun)) {
				return "转换当前项并追加到" + b.phrase(v.Args[0])
			}
			return "向" + b.phrase(v.Args[0]) + "追加" + b.phrase(v.Args[1])
		}
		if name == "make" {
			return "初始化容器"
		}
		if name == "int" || name == "int64" || name == "int32" || name == "string" {
			if len(v.Args) == 1 {
				return b.phrase(v.Args[0])
			}
		}
		if s, ok := v.Fun.(*ast.SelectorExpr); ok {
			pkg := b.f.imports[ident(s.X)]
			if pkg == "time" && name == "Now" {
				return "当前时间"
			}
			if pkg == "time" && name == "Parse" && len(v.Args) == 2 {
				fmt := b.phrase(v.Args[0])
				if lit(v.Args[0]) == "2006-01-02" {
					fmt = "年-月-日"
				}
				return "按" + fmt + "解析" + b.phrase(v.Args[1])
			}
			if name == "Format" && len(v.Args) == 1 {
				if lit(v.Args[0]) == "2006-01-02" || b.phrase(v.Args[0]) == "年-月-日" {
					return "取" + b.phrase(s.X) + "的日期（年-月-日）"
				}
				return "格式化" + b.phrase(s.X)
			}
			if name == "Weekday" {
				return b.phrase(s.X) + "的星期"
			}
			if name == "Day" {
				return b.phrase(s.X) + "在当月的日号"
			}
			if name == "Error" {
				return "错误信息"
			}
			if name == "Encode" || name == "Write" || name == "JSON" || name == "Json" || strings.HasSuffix(name, "Json") {
				if len(v.Args) > 0 {
					result := b.phrase(v.Args[len(v.Args)-1])
					ast.Inspect(v, func(node ast.Node) bool {
						c, ok := node.(*ast.CallExpr)
						if !ok {
							return true
						}
						method := shortName(c.Fun)
						for _, code := range []string{"InvalidParameter", "BadRequest", "InternalServerError", "Success", "NotFound", "Unauthorized", "Forbidden"} {
							if strings.HasSuffix(method, code) {
								result = words(code)
								if code == "Success" && len(c.Args) > 0 {
									result += "，返回" + b.phrase(c.Args[0])
								}
								return false
							}
						}
						return true
					})
					return "写入响应：" + result
				}
			}
			if name == "Set" && len(v.Args) == 2 && lit(v.Args[0]) != "" {
				return "设置" + lit(v.Args[0])
			}
			if name == "Set" && len(v.Args) > 1 {
				return "写入" + b.phrase(s.X)
			}
			if name == "Get" && len(v.Args) == 1 {
				if field, ok := s.X.(*ast.SelectorExpr); ok && field.Sel.Name == "Header" {
					return "读取 HTTP 头中的" + b.phrase(v.Args[0])
				}
				return "读取" + b.phrase(s.X) + "中的" + b.phrase(v.Args[0])
			}
			if pkg == "strconv" && len(v.Args) > 0 && strings.HasPrefix(name, "Parse") {
				return "解析" + b.phrase(v.Args[0]) + "为" + words(strings.TrimPrefix(name, "Parse"))
			}
		}
		if strings.HasPrefix(name, "Get") && len(v.Args) == 0 {
			return words(strings.TrimPrefix(name, "Get"))
		}
		if strings.Contains(name, "Error") && strings.Contains(strings.ToUpper(name), "GRPC") {
			return "转换服务错误"
		}
		if strings.HasSuffix(name, "InvalidParameter") || strings.HasSuffix(name, "BadRequest") || strings.HasSuffix(name, "InternalServerError") {
			for _, a := range v.Args {
				if data, ok := bare(a).(*ast.CompositeLit); ok {
					for _, el := range data.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok && lit(kv.Key) == "reason" {
							return "参数无效：" + b.phrase(kv.Value)
						}
					}
				}
				if c, ok := a.(*ast.CallExpr); ok && shortName(c.Fun) == "Sprintf" {
					return "请求错误：" + b.phrase(c)
				}
			}
			if strings.HasSuffix(name, "InvalidParameter") {
				return "参数无效"
			}
			if strings.HasSuffix(name, "BadRequest") {
				return "请求错误"
			}
			return "服务内部错误"
		}
		if strings.HasPrefix(name, "New") {
			name = strings.TrimPrefix(name, "New")
		}
		var detail []string
		for _, a := range v.Args {
			if _, ok := bare(a).(*ast.CompositeLit); ok {
				detail = append(detail, b.phrase(a))
			}
		}
		if len(detail) > 0 {
			return words(name) + "（" + strings.Join(detail, "，") + "）"
		}
		if name != "" {
			text := words(name)
			for _, a := range v.Args {
				if str := lit(a); str != "" && len([]rune(str)) < 32 {
					text += "「" + str + "」"
				}
			}
			return text
		}
	}
	return b.raw(e)
}

func isConversion(name string) bool {
	for _, prefix := range []string{"to", "To", "convert", "Convert", "map", "Map"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok && len(rest) > 0 && rest[0] >= 'A' && rest[0] <= 'Z' {
			return true
		}
	}
	return strings.Contains(name, "To") && strings.HasSuffix(name, "Info")
}
