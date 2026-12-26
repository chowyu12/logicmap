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
	SKU, Module, SupplierID, Formula                              string
	Namespace, ConfigPrefix, Table, TableSource, Candidate, Issue string
	RedisKey, RedisSource, Filter                                 string
	TTL, Limit                                                    int
	Evidence                                                      []string
	Paths                                                         []SKUPath
}
type SKUPath struct {
	Steps []string
	Guard string
}

var skuDigits = regexp.MustCompile("^[0-9]{1,32}$")
var safeTable = regexp.MustCompile("^[a-zA-Z_][a-zA-Z0-9_]{0,127}$")
var safePrefix = regexp.MustCompile("^[a-zA-Z0-9:_./-]{1,128}$")

func tableNameOK(s string) bool { return safeTable.MatchString(s) }

type shardRow struct{ Key, Value string }

func (s *skuRule) resolve(o TraceOptions, docs []configDoc) SKUTrace {
	t := SKUTrace{SKU: o.SKU, Module: s.module, Namespace: s.namespace, ConfigPrefix: s.prefix, Evidence: s.evidence}
	if len(o.SKU) < s.width {
		t.Issue = fmt.Sprintf("SKU 长度不足，至少需要 %d 位", s.width)
		return t
	}
	prefix := o.SKU[:s.width]
	n, err := strconv.ParseInt(prefix, 10, s.bits)
	if err != nil {
		t.Issue = "供应商编号超出源码允许范围"
		return t
	}
	t.SupplierID = strconv.FormatInt(n+int64(s.offset), 10)
	t.Formula = fmt.Sprintf("取前 %d 位 · %s %+d = %s", s.width, prefix, s.offset, t.SupplierID)
	t.Filter = "sku IN ('" + o.SKU + "')"
	t.TTL, t.Limit = s.ttl, s.limit
	var app, env, redis string
	if o.live != nil {
		env = o.live.profile.Environment
		if m := o.live.summary.Mappings[s.module]; m != nil {
			app = m.Application
		}
	}
	tables := map[string]string{}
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
		if strings.Trim(string(obj[s.idField]), "\"") != t.SupplierID {
			return
		}
		var table string
		if json.Unmarshal(obj[s.tableField], &table) != nil || !tableNameOK(table) {
			unreadable = true
			return
		}
		tables[table] = source + " · " + k
	}
	for _, doc := range docs {
		if doc.module != "" && doc.module != s.module || doc.env != "" && env != "" && doc.env != env || doc.app != "" && app != "" && doc.app != app {
			continue
		}
		if v, ok := doc.values[s.keyItem]; ok && s.keyItem != "" {
			if redis != "" && redis != v {
				return SKUTrace{SKU: o.SKU, Module: s.module, Issue: "Redis 前缀配置冲突"}
			}
			redis = v
			t.RedisSource = "本地配置 · " + s.keyItem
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
			if q.read(context.Background(), &rows, "{{app}}", app, "{{namespace}}", s.namespace, "{{prefix}}", s.prefix) != nil {
				t.Issue = "Apollo 分表配置读取失败"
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
					t.RedisSource = d.source + " · " + s.keyItem
				} else if redis == "" && safePrefix.MatchString(s.fallback) {
					redis = s.fallback
					t.RedisSource = "发布中没有该项，使用源码默认值"
				}
			}
		}
	}
	if s.keyItem != "" && t.RedisSource == "" && safePrefix.MatchString(s.fallback) && o.live == nil {
		redis = s.fallback
		t.RedisSource = "源码默认值，未核实运行配置"
	}
	if safePrefix.MatchString(redis) && s.keyItem != "" {
		t.RedisKey = redis + s.sep1 + t.SupplierID + s.sep2 + o.SKU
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
	return t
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
	seen := map[string]int{}
	add := func(q *DatabaseQuery, guard string) {
		if q == nil || q.sku == nil {
			return
		}
		s := q.sku
		k := strings.Join([]string{s.module, s.namespace, s.prefix, s.keyItem, strings.Join(s.evidence, "/")}, "|")
		i, ok := seen[k]
		if !ok {
			i = len(g.SKU)
			seen[k] = i
			g.SKU = append(g.SKU, s.resolve(o, docs))
		}
		result := &g.SKU[i]
		steps := slices.Compact(slices.Clone(q.Path))
		if !slices.ContainsFunc(result.Paths, func(p SKUPath) bool { return slices.Equal(p.Steps, steps) && guard == p.Guard }) {
			result.Paths = append(result.Paths, SKUPath{steps, guard})
		}
		if result.Table != "" {
			q.Tables = []string{result.Table}
		}
		if result.Filter != "" {
			q.Filters = []string{result.Filter}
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
				for _, t := range g.SKU {
					if t.Module == q.sku.module && slices.Equal(t.Evidence, q.sku.evidence) {
						if t.Table != "" {
							q.Tables = []string{t.Table}
						}
						if t.Filter != "" {
							q.Filters = []string{t.Filter}
						}
					}
				}
			}
		}
	}
	if len(g.SKU) == 0 {
		g.SKU = []SKUTrace{{SKU: o.SKU, Issue: "未识别到可验证的 SKU 分表规则，请检查服务源码和依赖版本"}}
	}
	return nil
}
