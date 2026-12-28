package analysis

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"go/ast"
	"net"
	"net/url"
	"path"
	"slices"
	"strings"
)

// Use only the default argument wired to MustLoad, not arbitrary flags or
// strings in unrelated packages. The path selects an already scanned document.
func apolloStartupFile(src *source, arg ast.Expr) string {
	if file := lit(arg); file != "" {
		return path.Clean(file)
	}
	id := ident(arg)
	if id == "" {
		return ""
	}
	var values []string
	ast.Inspect(src.tree, func(n ast.Node) bool {
		var value ast.Expr
		switch x := n.(type) {
		case *ast.ValueSpec:
			if len(x.Names) == 1 && x.Names[0].Name == id && len(x.Values) == 1 {
				value = x.Values[0]
			}
		case *ast.AssignStmt:
			if len(x.Lhs) == 1 && ident(x.Lhs[0]) == id && len(x.Rhs) == 1 {
				value = x.Rhs[0]
			}
		}
		if value == nil {
			return true
		}
		if c, ok := value.(*ast.CallExpr); ok && len(c.Args) >= 2 {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && src.imports[ident(sel.X)] == "flag" && sel.Sel.Name == "String" {
				value = c.Args[1]
			}
		}
		values = append(values, lit(value))
		return true
	})
	if len(values) == 1 && values[0] != "" {
		return path.Clean(values[0])
	}
	return ""
}

type apolloTarget struct {
	scope        shardScope
	endpoint     string
	signingScope [32]byte
}
type apolloDiscovery struct {
	env   string
	cache map[apolloTarget]shardResult
}

func apolloSetting(doc configDoc, names ...string) string {
	var found string
	for key, v := range doc.values {
		key = strings.ToLower(strings.ReplaceAll(key, "_", "."))
		if !slices.Contains(names, key) {
			continue
		}
		v = strings.TrimSpace(v)
		if v == "" || found != "" && found != v {
			return ""
		}
		found = v
	}
	return found
}

func apolloEndpoint(doc configDoc) string {
	return apolloSetting(doc, "apollo.ip", "apollo.meta", "apollo.configservice", "apollo.config.service", "apollo.address", "apollo.url")
}

func (a *apolloDiscovery) resolve(rule *shardRule, docs []configDoc) shardResult {
	var out shardResult
	stop := func(reason string) shardResult {
		out.notes = append(out.notes, reason+"，未发送请求")
		return out
	}
	if !serviceToken.MatchString(rule.namespace) || !baseKeyName.MatchString(rule.prefix) {
		return stop("源码未确定命名空间或键前缀")
	}
	var matches []configDoc
	for _, doc := range docs {
		if doc.namespace != "" || doc.app != "" {
			continue
		}
		switch {
		case a.env != "":
			if !strings.EqualFold(doc.env, a.env) {
				continue
			}
		case rule.startupFile != "":
			if doc.source != rule.startupFile {
				continue
			}
		}
		if apolloEndpoint(doc) == "" {
			continue
		}
		matches = append(matches, doc)
	}
	if len(matches) == 0 {
		return stop("未找到与启动文件或指定环境匹配的 Apollo 配置")
	}
	if len(matches) != 1 {
		return stop("匹配到多份 Apollo 配置，请指定唯一环境")
	}
	doc := matches[0]
	env := doc.env
	if env == "" {
		env = "未标环境"
	}
	out.notes = append(out.notes, "自动发现 · "+doc.source+" · "+env+" · 仅代表本地配置，未核实部署环境")
	app := apolloSetting(doc, "apollo.appid", "apollo.app.id", "app.id")
	name := apolloSetting(doc, "name")
	if rule.startupFile != "" || app == "" {
		app = name
	}
	cluster := apolloSetting(doc, "apollo.cluster")
	ns := apolloSetting(doc, "apollo.namespace", "apollo.namespaces", "apollo.namespacename", "apollo.bootstrap.namespaces")
	if !serviceToken.MatchString(app) || !serviceToken.MatchString(cluster) {
		return stop("未确定应用 ID 或集群")
	}
	if !slices.ContainsFunc(strings.Split(ns, ","), func(v string) bool { return strings.TrimSpace(v) == rule.namespace }) {
		return stop("本地订阅与源码读取的命名空间不匹配")
	}
	raw := apolloEndpoint(doc)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" && u.Path != "/" || u.Scheme != "https" && u.Scheme != "http" {
		return stop("未发现可安全使用的 HTTP(S) 服务根地址")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	out.notes = append(out.notes, fmt.Sprintf("配置来源 · %s · %s / %s / %s", u.Scheme+"://"+u.Host, app, cluster, rule.namespace))
	if strings.HasSuffix(host, ".svc") || strings.Contains(host, ".svc.") || strings.HasSuffix(host, ".cluster.local") {
		return stop("仅发现集群内部地址，未切换到其他环境")
	}
	secret := apolloSetting(doc, "apollo.secret")
	if strings.HasPrefix(secret, "$") || strings.Contains(secret, "***") {
		return stop("签名配置是占位符或已隐藏")
	}
	if secret != "" {
		out.notes = append(out.notes, "使用同一配置文件中的 Apollo 签名")
	}
	if u.Scheme == "http" {
		out.notes = append(out.notes, "该环境使用 HTTP，传输未加密")
	}
	target := apolloTarget{shardScope{app, env, cluster, rule.namespace, rule.prefix}, u.Scheme + "://" + u.Host, sha256.Sum256([]byte(secret))}
	hit, ok := a.cache[target]
	if !ok {
		service := apolloService{URL: target.endpoint, discovered: true, localSecret: secret, Apps: map[string]apolloConsumer{app: {Namespaces: []string{rule.namespace}}}}
		hit = service.lookup(target.scope)
		a.cache[target] = hit
	}
	out.published = hit.published
	out.rows = hit.rows
	out.notes = append(out.notes, hit.notes...)
	return out
}

// Resolve once and dial the checked address. Never forward a workspace
// request through an ambient proxy or to a link-local metadata endpoint.
func dialApollo(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, addr := range ips {
		if !addr.IP.IsGlobalUnicast() && !(addr.IP.IsLoopback() && (net.ParseIP(host).IsLoopback() || host == "localhost")) {
			continue
		}
		conn, e := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(addr.IP.String(), port))
		if e == nil {
			return conn, nil
		}
	}
	return nil, errors.New("无法连接自动发现的地址")
}
