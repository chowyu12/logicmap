package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Scope every lookup to the module's application, environment and cluster.
// Cross-application search supplies evidence about keys only, never values.
type shardScope struct{ App, Env, Cluster, Namespace, Prefix string }
type shardResult struct {
	published   bool
	rows, local []shardRow
	notes       []string
}
type namespaceInfo struct {
	Owner  string `json:"owner_app_id"`
	Name   string
	Public *bool `json:"is_public"`
}
type usageInfo struct {
	App                          string `json:"app_id"`
	Env, Cluster, Namespace, Key string
}

func (s shardScope) check(obj map[string]json.RawMessage) error {
	for key, want := range map[string]string{"app_id": s.App, "env": s.Env, "cluster": s.Cluster, "namespace": s.Namespace} {
		raw, ok := obj[key]
		if !ok || want == "" {
			continue
		}
		var got string
		if json.Unmarshal(raw, &got) != nil || got != want && !(key == "env" && strings.EqualFold(got, want)) {
			return fmt.Errorf("返回范围与请求不符")
		}
	}
	return nil
}

func (s shardScope) matches(r usageInfo) bool {
	return s.Cluster != "" && strings.EqualFold(r.Env, s.Env) && r.Cluster == s.Cluster && r.Namespace == s.Namespace && strings.HasPrefix(r.Key, s.Prefix) && serviceToken.MatchString(r.App)
}
func (s shardScope) usage(rows []usageInfo) []string {
	keys := map[string]map[string]bool{}
	for _, r := range rows {
		if !s.matches(r) {
			continue
		}
		if keys[r.App] == nil {
			keys[r.App] = map[string]bool{}
		}
		keys[r.App][r.Key] = true
	}
	var out []string
	for app, set := range keys {
		out = append(out, fmt.Sprintf("%s（%d 个键）", app, len(set)))
	}
	slices.Sort(out)
	return out
}

func (s shardScope) lookup(p liveProfile) shardResult {
	if p.ConfigService != nil {
		return p.ConfigService.lookup(s)
	}
	var result shardResult
	note := func(v string) { result.notes = append(result.notes, v) }
	scope := s.Env
	if s.Cluster != "" {
		scope += " / " + s.Cluster
	}
	note("Apollo · " + scope + " · " + s.App + " / " + s.Namespace)
	args := []string{"{{app}}", s.App, "{{namespace}}", s.Namespace, "{{prefix}}", s.Prefix, "{{env}}", s.Env, "{{cluster}}", s.Cluster}
	ctx := context.Background()
	public := false
	var owner string
	if p.ShardNamespaces != nil {
		var list []namespaceInfo
		nsScope := s
		nsScope.Namespace = ""
		if err := p.ShardNamespaces.readScoped(ctx, &list, &nsScope, args...); err != nil {
			note("无法核实命名空间属性 · " + err.Error())
		} else {
			found := false
			for _, ns := range list {
				if ns.Name == s.Namespace {
					found = true
					if serviceToken.MatchString(ns.Owner) {
						owner = ns.Owner
					}
					public = public || ns.Public != nil && *ns.Public
				}
			}
			if !found {
				note("应用命名空间列表中未发现该名称，请核对应用与环境")
			} else if public {
				note(fmt.Sprintf("订阅请求 · %s → Apollo Config Service → %s / %s", s.App, s.Cluster, s.Namespace))
				note("公共命名空间 · 标准 Apollo 由服务端解析归属并合并发布，应用侧同名键优先。客户端读取合并后的命名空间缓存")
				if owner != "" {
					note("命名空间元数据标明的归属应用 · " + owner)
				}
			}
		}
	}
	var rows []shardRow
	if err := p.Shards.readScoped(ctx, &rows, &s, args...); err != nil {
		note("配置读取失败 · " + err.Error())
		return result
	}
	matched, invalid := 0, 0
	for _, r := range rows {
		if !strings.HasPrefix(r.Key, s.Prefix) {
			continue
		}
		matched++
		if public && p.PublicValuesHidden {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(r.Value), &fields) != nil || fields == nil {
			invalid++
			continue
		}
		result.rows = append(result.rows, r)
	}
	note(fmt.Sprintf("应用配置 · 返回 %d 条，前缀匹配 %d 条", len(rows), matched))
	if public && p.PublicValuesHidden {
		note("当前只读接口隐藏公共配置值，键名不能确定分组 ID 或物理表")
	} else if invalid > 0 {
		note(fmt.Sprintf("%d 条匹配值不是可用的 JSON 对象，可能已脱敏", invalid))
	}
	if matched == 0 {
		note("当前应用下无匹配项，不能据此判断运行时分表为空")
	}
	if p.ShardUsage != nil && (matched == 0 || public) {
		if s.Cluster == "" {
			note("未指定集群，跳过跨应用核对")
			return result
		}
		var usage []usageInfo
		if err := p.ShardUsage.read(ctx, &usage, args...); err != nil {
			note("配置键来源核对失败 · " + err.Error())
		} else if names := s.usage(usage); len(names) > 0 {
			note("同环境、集群、命名空间的键来源 · " + strings.Join(names, "、") + "。仅作来源线索，不合并其他应用的值")
			if public && owner == "" {
				candidates := map[string]bool{}
				for _, u := range usage {
					if u.App != s.App && s.matches(u) {
						candidates[u.App] = true
					}
				}
				if len(candidates) == 1 {
					for candidate := range candidates {
						note(fmt.Sprintf("公共来源候选 · %s → %s。仅发现一个其他应用有同前缀键，缺少归属或客户端生效快照，不能确认继承结果", candidate, s.App))
					}
				} else if len(candidates) > 1 {
					note("多个应用存在同前缀键，无法唯一定位公共来源")
				}
			}
		} else {
			note("未查到同环境、集群、命名空间的键来源")
		}
	}
	return result
}

func (l *shardLookup) resolve(rule *shardRule, cfg *redisConfigs, f *source) shardResult {
	var result shardResult
	if l.configOnly {
		return localApolloInfo(cfg.files(f), rule, l.configEnv)
	}
	if l.auto != nil {
		return l.auto.resolve(rule, cfg.files(f))
	}
	p := l.profile
	if p.ConfigService == nil && p.Shards == nil && len(l.docs) == 0 {
		return shardResult{notes: []string{"未读取配置，仅按源码分组"}}
	}
	module := cfg.scope(f).module.Name
	if p.ConfigService == nil && len(l.docs) > 0 && p.Shards == nil {
		for _, doc := range l.docs {
			if doc.namespace != rule.namespace || doc.module == "" || doc.module != module {
				continue
			}
			for k, v := range doc.values {
				if strings.HasPrefix(k, rule.prefix) {
					result.rows = append(result.rows, shardRow{k, v})
				}
			}
		}
		result.notes = []string{fmt.Sprintf("本地映射 · %s · 匹配 %d 项", rule.namespace, len(result.rows))}
		return result
	}
	docs := cfg.files(f)
	var keys []string
	if p.ConfigService != nil {
		keys = p.ConfigService.AppKeys
	} else {
		keys = p.Discovery.AppKeys
	}
	app, source := appIdentity(docs, keys, p.Environment)
	if !serviceToken.MatchString(app) || !serviceToken.MatchString(rule.namespace) || !baseKeyName.MatchString(rule.prefix) || p.ShardCluster != "" && !serviceToken.MatchString(p.ShardCluster) {
		return shardResult{notes: []string{"未确认应用或配置来源"}}
	}
	scope := shardScope{app, p.Environment, p.ShardCluster, rule.namespace, rule.prefix}
	result.notes = []string{"应用标识来源 · " + source}
	for _, doc := range docs {
		if doc.env != "" && !strings.EqualFold(doc.env, p.Environment) || !strings.HasPrefix(source, doc.source+" · ") {
			continue
		}
		for k, v := range doc.values {
			switch strings.ToLower(k) {
			case "apollo.cluster":
				if serviceToken.MatchString(v) {
					if scope.Cluster != "" && scope.Cluster != v {
						result.notes = append(result.notes, "本地集群与查询配置不一致，停止匹配")
						return result
					}
					result.notes = append(result.notes, "本地集群 · "+v+"（运行时可能覆盖）")
				}
			case "apollo.namespace":
				if slices.ContainsFunc(strings.Split(v, ","), func(item string) bool { return strings.TrimSpace(item) == scope.Namespace }) {
					result.notes = append(result.notes, "本地订阅包含 "+scope.Namespace)
				} else {
					result.notes = append(result.notes, "本地订阅未列出 "+scope.Namespace+"，需核对运行时配置")
				}
			}
		}
	}
	slices.Sort(result.notes[1:])
	remote, ok := l.cache[scope]
	if !ok {
		remote = scope.lookup(p)
		l.cache[scope] = remote
	}
	result.published = remote.published
	result.rows = remote.rows
	result.notes = append(result.notes, remote.notes...)
	// A client backup is evidence only for its own AppID, not a public
	// provider's application. Never upload the file or mix namespaces.
	collect := func(doc configDoc, explicit bool) {
		if scope.Cluster == "" || doc.namespace != scope.Namespace || doc.cluster != scope.Cluster || doc.app != scope.App || doc.module != "" && doc.module != module {
			return
		}
		if !strings.EqualFold(doc.env, scope.Env) && !(explicit && doc.env == "") {
			return
		}
		count := 0
		for k, v := range doc.values {
			if strings.HasPrefix(k, scope.Prefix) {
				result.local = append(result.local, shardRow{k, v})
				count++
			}
		}
		if count > 0 {
			label := "同范围本地映射"
			if explicit {
				label = "导入的客户端配置"
			}
			if doc.env == "" {
				label += "（未标环境，不能确认线上生效）"
			}
			result.notes = append(result.notes, fmt.Sprintf("%s · 匹配 %d 项，仅作候选", label, count))
		}
	}
	for _, doc := range docs {
		collect(doc, false)
	}
	for _, doc := range l.docs {
		collect(doc, true)
	}
	if len(result.local) == 0 {
		result.notes = append(result.notes, "未找到与该客户端匹配的本地分表映射")
	}
	return result
}
