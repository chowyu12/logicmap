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
		app := apolloSetting(doc, "apollo.appid", "apollo.app.id", "app.id")
		if name := apolloSetting(doc, "name"); app == "" || rule.startupFile != "" && name != "" {
			app = name
		}
		if !serviceToken.MatchString(app) {
			app = "未注明"
		}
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
	out.notes = append(out.notes, "仅查看本地配置，未读取 Apollo 发布值，动态表名未确认")
	return out
}
