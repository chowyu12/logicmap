package analysis

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// This view only reads already indexed configuration documents. Keep it
// independent of client construction, credentials and endpoint resolution.
func localApolloInfo(docs []configDoc, rule *shardRule, env string) shardResult {
	out := shardResult{}
	for _, doc := range docs {
		if doc.app != "" || doc.namespace != "" || env != "" && !strings.EqualFold(doc.env, env) {
			continue
		}
		raw := apolloEndpoint(doc)
		if raw == "" {
			raw = apolloSetting(doc, "apollo.config.server.url", "apollo.configserverurl")
		}
		namespaces := apolloSetting(doc, "apollo.namespace", "apollo.namespaces", "apollo.namespacename", "apollo.bootstrap.namespaces")
		if raw == "" && namespaces == "" {
			continue
		}
		app := localApolloApp(doc, rule)
		origin := "未确定"
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" && u.User == nil && (u.Scheme == "http" || u.Scheme == "https") {
			origin = u.Scheme + "://" + u.Host
		}
		status := "未列出"
		if slices.ContainsFunc(strings.Split(namespaces, ","), func(v string) bool { return strings.TrimSpace(v) == rule.namespace }) {
			status = "已订阅"
		}
		out.notes = append(out.notes, fmt.Sprintf("%s · 应用 %s · 地址 %s · %s %s", doc.source, app, origin, status, rule.namespace))
	}
	slices.Sort(out.notes)
	if len(out.notes) == 0 {
		out.notes = append(out.notes, "未找到匹配的本地 Apollo 配置文件")
	}
	if rule.configRead != "" {
		out.notes = append(out.notes, rule.configRead)
	}
	if rule.prefix != "" {
		out.notes = append(out.notes, "配置项 · "+rule.namespace+" / "+rule.prefix+"*（按源码前缀匹配）")
	}
	out.notes = append(out.notes, "仅查看本地配置，未读取 Apollo 发布值，动态表名未确认")
	return out
}

func localApolloApp(doc configDoc, rule *shardRule) string {
	app := apolloSetting(doc, "apollo.appid", "apollo.app.id", "app.id")
	if name := apolloSetting(doc, "name"); app == "" || rule.startupFile != "" && name != "" {
		app = name
	}
	if !serviceToken.MatchString(app) {
		return "未注明"
	}
	return app
}

// The diagram identifies the consumer file separately from the namespace
// key pattern. A subscription alone is not evidence of a physical table.
func shardOrigin(docs []configDoc, s *shardRule, env string) string {
	var sources []string
	for _, doc := range docs {
		if doc.app != "" || doc.namespace != "" {
			continue
		}
		if env != "" {
			if !strings.EqualFold(doc.env, env) {
				continue
			}
		} else if s.startupFile != "" && doc.source != s.startupFile {
			continue
		}
		ns := apolloSetting(doc, "apollo.namespace", "apollo.namespaces", "apollo.namespacename", "apollo.bootstrap.namespaces")
		if !slices.ContainsFunc(strings.Split(ns, ","), func(name string) bool { return strings.TrimSpace(name) == s.namespace }) {
			continue
		}
		sources = append(sources, localApolloApp(doc, s)+" · "+doc.source)
	}
	if len(sources) == 1 {
		return sources[0]
	}
	if len(sources) > 1 {
		return "多份订阅配置，来源未确定"
	}
	return "未找到匹配的本地订阅"
}

func (b *flowBuilder) queryFlowLines(q *DatabaseQuery, id int) {
	if len(q.Filters) != 1 {
		return
	}
	filter, _, _ := strings.Cut(q.Filters[0], " · ")
	if !q.Shard {
		if len(q.Tables) == 1 && strings.Contains(filter, " IN (") && q.Operation == "" {
			q.FlowLines = []string{"筛选 · " + q.Tables[0] + " · " + filter}
			if q.Order != "" {
				q.FlowLines = append(q.FlowLines, "排序 · "+q.Order)
			}
			if q.Pagination != "" {
				q.FlowLines = append(q.FlowLines, "限量 · "+q.Pagination)
			}
		}
		return
	}
	s := q.shard
	env := ""
	if l := b.resolver.config.shards; l != nil {
		env = l.configEnv
		if l.auto != nil {
			env = l.auto.env
		} else if l.profile.Environment != "" {
			env = l.profile.Environment
		}
	}
	var docs []configDoc
	if b.resolver.http != nil && b.resolver.http.config != nil {
		docs = b.resolver.http.config.files(b.methods[id].src)
	}
	field, _, _ := strings.Cut(filter, " IN (")
	formula := fmt.Sprintf("%s 前 %d 位转十进制", field, s.width)
	if s.offset != 0 {
		if s.offset < 0 {
			formula += fmt.Sprintf("，减 %d", -s.offset)
		} else {
			formula += fmt.Sprintf("，加 %d", s.offset)
		}
	}
	formula += " → " + s.idField
	choose := "按 " + s.idField + " 取 " + s.tableField
	if s.skipMissing {
		choose += "，无映射跳过"
	}
	if s.positive {
		choose += "，仅处理正数 ID"
	}
	origin := shardOrigin(docs, s, env)
	q.FlowLines = []string{"来源 · " + origin, "配置 · " + q.ShardSource}
	if s.readSite != "" {
		q.FlowLines = append(q.FlowLines, "读取 · "+s.readSite)
	}
	q.FlowLines = append(q.FlowLines, "分组 · "+formula, "选表 · "+choose, "筛选 · 每组 "+filter)
	if s.configRead != "" && b.resolver.config.shards == nil {
		q.Rules = append(q.Rules, "本地配置 · "+origin)
	}
	if q.Order != "" {
		q.FlowLines = append(q.FlowLines, "排序 · "+q.Order)
	}
	if q.Pagination != "" {
		q.FlowLines = append(q.FlowLines, "限量 · "+q.Pagination)
	}
}
