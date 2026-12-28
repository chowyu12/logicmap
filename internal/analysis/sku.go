package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type SKUTrace struct {
	Items                  []SKUItem
	Hits, Misses           []string
	Simulated, CacheBranch bool

	SKU, Module, SupplierID, Formula                              string
	Namespace, ConfigPrefix, Table, TableSource, Candidate, Issue string
	RedisKey, RedisSource, Filter                                 string
	TTL, Limit                                                    int
	Evidence                                                      []string
	Paths                                                         []SKUPath
}
type SKUItem struct{ SKU, RedisKey string }
type SKUPath struct {
	HitSteps, MissSteps []string `json:",omitempty"`
	Steps               []string
	Guard               string
}

var skuDigits = regexp.MustCompile("^[0-9]{1,32}$")
var safeTable = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]{0,127}$")
var safePrefix = regexp.MustCompile("^[a-zA-Z0-9:_./-]{1,128}$")

func tableNameOK(s string) bool { return safeTable.MatchString(s) }

type shardRow struct{ Key, Value string }

var skuSeparator = regexp.MustCompile(`[,，、;；[:space:]]+`)

func skuInputs(o TraceOptions) ([]string, map[string]bool, error) {
	parse := func(raw string) ([]string, error) {
		list := skuSeparator.Split(strings.Trim(raw, " ,，、;；\t\r\n"), 1001)
		if len(list) > 1000 {
			return nil, fmt.Errorf("一次最多输入 1000 个 SKU")
		}
		for i, v := range list {
			if !skuDigits.MatchString(v) {
				return nil, fmt.Errorf("第 %d 个 SKU 需为 1 至 32 位数字", i+1)
			}
		}
		return list, nil
	}
	items, err := parse(o.SKU)
	if err != nil || o.SKUHit == "" {
		return items, nil, err
	}
	hits, err := parse(o.SKUHit)
	if err != nil {
		return nil, nil, err
	}
	set := map[string]bool{}
	for _, v := range hits {
		if !slices.Contains(items, v) {
			return nil, nil, fmt.Errorf("假设命中的 SKU 必须在输入列表中")
		}
		set[v] = true
	}
	return items, set, nil
}

func (s *skuRule) supplier(code string) SKUTrace {
	t := SKUTrace{SKU: code, Module: s.module, Namespace: s.namespace, ConfigPrefix: s.prefix, Evidence: s.evidence}
	if len(code) < s.width {
		t.Issue = fmt.Sprintf("SKU 长度不足，至少需要 %d 位", s.width)
		return t
	}
	prefix := code[:s.width]
	n, err := strconv.ParseInt(prefix, 10, s.bits)
	if err != nil {
		t.Issue = "供应商编号超出源码允许范围"
		return t
	}
	t.SupplierID = strconv.FormatInt(n+int64(s.offset), 10)
	t.Formula = fmt.Sprintf("取前 %d 位 · %s %+d = %s", s.width, prefix, s.offset, t.SupplierID)
	return t
}

func (s *skuRule) resolve(o TraceOptions, docs []configDoc) SKUTrace {
	return s.groups(o, docs, []string{o.SKU}, nil)[0]
}

func (s *skuRule) groups(o TraceOptions, docs []configDoc, codes []string, hits map[string]bool) []SKUTrace {
	var groups []SKUTrace
	index := map[string]int{}
	for _, code := range codes {
		t := s.supplier(code)
		i, ok := index[t.SupplierID]
		if !ok || t.SupplierID == "" {
			i = len(groups)
			index[t.SupplierID] = i
			t.TTL, t.Limit = s.ttl, s.limit
			t.CacheBranch = s.cacheMethod != ""
			t.Simulated = t.CacheBranch && hits != nil
			groups = append(groups, t)
		}
		g := &groups[i]
		g.Items = append(g.Items, SKUItem{SKU: code})
		if t.SupplierID == "" {
			continue
		}
		if g.Simulated && hits[code] {
			g.Hits = append(g.Hits, code)
		} else {
			g.Misses = append(g.Misses, code)
		}
	}
	delete(index, "")
	if len(index) == 0 {
		return groups
	}
	var app, env, redis, redisSource, issue string
	conflict := false
	if o.live != nil {
		env = o.live.profile.Environment
		if m := o.live.summary.Mappings[s.module]; m != nil {
			app = m.Application
		}
	}
	byID := map[string]map[string]string{}
	unreadable := false
	add := func(k, v, source string) {
		if s.prefix == "" || s.tableField == "" || s.idField == "" || !strings.HasPrefix(k, s.prefix) {
			return
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(v), &obj) != nil || len(obj[s.idField]) == 0 {
			unreadable = true
			return
		}
		id := strings.Trim(string(obj[s.idField]), "\"")
		if _, ok := index[id]; !ok || id == "" {
			return
		}
		var table string
		if json.Unmarshal(obj[s.tableField], &table) != nil || !tableNameOK(table) {
			unreadable = true
			return
		}
		if byID[id] == nil {
			byID[id] = map[string]string{}
		}
		byID[id][table] = source + " · " + k
	}
	for _, doc := range docs {
		if doc.module != "" && doc.module != s.module || doc.env != "" && env != "" && doc.env != env || doc.app != "" && app != "" && doc.app != app {
			continue
		}
		if v, ok := doc.values[s.keyItem]; ok && s.keyItem != "" {
			if redis != "" && redis != v {
				conflict = true
			}
			redis = v
			redisSource = "本地配置 · " + s.keyItem
		}
		if doc.namespace != "" && doc.namespace != s.namespace {
			continue
		}
		for k, v := range doc.values {
			add(k, v, "本地配置")
		}
	}
	if o.live != nil && serviceToken.MatchString(app) {
		run := o.live
		if q := run.profile.Shards; q != nil && baseKeyName.MatchString(s.prefix) && serviceToken.MatchString(s.namespace) {
			var rows []shardRow
			readErr := q.read(context.Background(), &rows, "{{app}}", app, "{{namespace}}", s.namespace, "{{prefix}}", s.prefix)
			if readErr != nil {
				issue = "Apollo 分表配置读取失败"
			} else {
				for _, row := range rows {
					add(row.Key, row.Value, "Apollo · "+s.namespace)
				}
			}
		}
		for _, d := range run.snapshot.docs {
			if d.module == s.module && s.keyItem != "" {
				if v, ok := d.skuPrefixes[s.keyItem]; ok {
					redis = v
					redisSource = d.source + " · " + s.keyItem
				} else if redis == "" && safePrefix.MatchString(s.fallback) {
					redis = s.fallback
					redisSource = "发布中没有该项，使用源码默认值"
				}
			}
		}
	}
	if s.keyItem != "" && redisSource == "" && safePrefix.MatchString(s.fallback) && o.live == nil {
		redis = s.fallback
		redisSource = "源码默认值，未核实运行配置"
	}
	for i := range groups {
		t := &groups[i]
		if t.SupplierID == "" {
			continue
		}
		var list []string
		for _, item := range t.Items {
			list = append(list, item.SKU)
		}
		t.SKU = strings.Join(list, ",")
		if len(t.Misses) > 0 {
			t.Filter = "sku IN ('" + strings.Join(t.Misses, "', '") + "')"
		}
		tables := byID[t.SupplierID]
		t.RedisSource, t.Issue = redisSource, issue
		if conflict {
			t.RedisSource = "Redis 前缀配置冲突"
		} else if safePrefix.MatchString(redis) && s.keyItem != "" {
			for j, item := range t.Items {
				t.Items[j].RedisKey = redis + s.sep1 + t.SupplierID + s.sep2 + item.SKU
			}
			if len(t.Items) == 1 {
				t.RedisKey = t.Items[0].RedisKey
			}
		}
		switch len(tables) {
		case 0:
			if unreadable {
				t.Issue = "分表配置已脱敏或不可解析，无法确认物理表"
			} else if t.Issue == "" {
				t.Issue = "没有匹配的供应商分表配置"
			}
			t.Candidate = s.examples[t.SupplierID]
		case 1:
			for name, source := range tables {
				t.Table = name
				t.TableSource = source
			}
		default:
			t.Issue = "同一供应商匹配到多个物理表，未选择"
		}
	}
	return groups
}

func (g *CallGraph) resolveSKU(o TraceOptions) error {
	var docs []configDoc
	if o.SKUConfig != "" {
		var err error
		docs, err = readConfigFile(o.SKUConfig, filepath.Base(o.SKUConfig))
		if err != nil {
			return err
		}
	}
	codes, hits, err := skuInputs(o)
	if err != nil {
		return err
	}
	seen := map[string][]SKUTrace{}
	var order []string
	add := func(q *DatabaseQuery, guard string) {
		s := q.sku
		k := strings.Join([]string{s.module, s.namespace, s.prefix, s.keyItem, s.cacheMethod, strings.Join(s.evidence, "/")}, "|")
		groups, ok := seen[k]
		if !ok {
			groups = s.groups(o, docs, codes, hits)
			seen[k] = groups
			order = append(order, k)
		}
		steps := slices.Compact(slices.Clone(q.Path))
		var tables, filters []string
		for i := range groups {
			t := &groups[i]
			if t.SupplierID == "" {
				continue
			}
			if !slices.ContainsFunc(t.Paths, func(p SKUPath) bool { return slices.Equal(p.Steps, steps) && guard == p.Guard }) {
				p := SKUPath{Steps: steps, Guard: guard}
				if t.CacheBranch && len(steps) > 0 {
					common := append(slices.Clone(steps[:len(steps)-1]), s.cacheMethod, "Redis MGET")
					if !t.Simulated || len(t.Hits) > 0 {
						p.HitSteps = append(slices.Clone(common), "命中项并入结果，跳过数据库")
					}
					if t.Filter != "" {
						p.MissSteps = append(common, "仅未命中项", steps[len(steps)-1], t.TableLabel()+" · "+t.Filter)
						if t.TTL > 0 {
							p.MissSteps = append(p.MissSteps, "符合条件时回写 "+s.writeMethod)
						}
						p.MissSteps = append(p.MissSteps, "合并结果")
					}
				}
				t.Paths = append(t.Paths, p)
			}
			if t.Filter == "" {
				continue
			}
			if !slices.Contains(tables, t.TableLabel()) {
				tables = append(tables, t.TableLabel())
			}
			filter := t.Filter
			if len(groups) > 1 {
				filter = "供应商 " + t.SupplierID + " · " + t.TableLabel() + " · " + filter
			}
			filters = append(filters, filter)
		}
		q.Tables = tables
		q.SKUStatus = ""
		if len(filters) > 0 {
			q.Filters = filters
		} else {
			q.SKUStatus = "无可解析 SKU，未推演查询"
			if slices.ContainsFunc(groups, func(t SKUTrace) bool { return t.SupplierID != "" }) {
				q.SKUStatus = "模拟全部命中，跳过数据库"
			}
			q.Filters = nil
		}
	}
	update := func(n *FlowNode, guard string) {
		if n.Database == nil || n.Database.sku == nil {
			return
		}
		add(n.Database, guard)
		n.Text = n.Database.summary()
	}
	if g.ServiceFlow != nil {
		for _, n := range g.ServiceFlow.Nodes {
			guard := ""
			if n.HTTP != nil && n.HTTP.Route != nil {
				guard = n.HTTP.Route.Guard
			}
			for i := range n.Accesses {
				update(&n.Accesses[i], guard)
			}
		}
	}
	if g.Flow != nil {
		for i := range g.Flow.Nodes {
			update(&g.Flow.Nodes[i], "")
		}
	}
	if g.Live != nil {
		for _, req := range g.Live.Requests {
			if req.Implementation == nil {
				continue
			}
			for i := range req.Implementation.Queries {
				q := &req.Implementation.Queries[i]
				if q.sku == nil {
					continue
				}
				guard := ""
				if route := req.Implementation.Route; route != nil {
					guard = route.Guard
				}
				add(q, guard)
			}
		}
	}
	for _, k := range order {
		g.SKU = append(g.SKU, seen[k]...)
	}
	if len(g.SKU) == 0 {
		g.SKU = []SKUTrace{{SKU: o.SKU, Issue: "未识别到可验证的 SKU 分表规则，请检查服务源码和依赖版本"}}
	}
	return nil
}

func (t SKUTrace) TableLabel() string {
	if t.Table == "" {
		return "物理表待核实"
	}
	return t.Table
}

func (t SKUTrace) Scenario() string {
	if !t.CacheBranch {
		return "未确认缓存分支，按数据库路径展示"
	}
	if !t.Simulated {
		return "Redis MGET · 静态推演，查询条件按整组未命中展示"
	}
	return fmt.Sprintf("Redis MGET · 模拟命中 %d 项，未命中 %d 项", len(t.Hits), len(t.Misses))
}

type SKUBranch struct {
	Label string
	Steps []string
}

func (p SKUPath) Branches() []SKUBranch {
	var out []SKUBranch
	if len(p.HitSteps) > 0 {
		out = append(out, SKUBranch{"缓存命中", p.HitSteps})
	}
	if len(p.MissSteps) > 0 {
		out = append(out, SKUBranch{"缓存未命中", p.MissSteps})
	}
	if len(out) == 0 {
		out = append(out, SKUBranch{"调用链", p.Steps})
	}
	return out
}
