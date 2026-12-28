package analysis

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Profiles and opt-in workspace discovery are separate trust scopes.
// Discovery never imports credentials or command adapters from a profile.
type apolloService struct {
	discovered  bool
	localSecret string
	URL         string
	AppKeys     []string
	Apps        map[string]apolloConsumer
	Simulation  bool
}
type apolloConsumer struct {
	Namespaces           []string
	IP, Label, SecretEnv string
}

func (a *apolloService) validate(cluster string) error {
	u, err := url.Parse(a.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("Config Service 地址无效，请提供不含凭据或查询参数的 HTTP(S) 地址")
	}
	if !serviceToken.MatchString(cluster) || len(a.Apps) == 0 {
		return errors.New("Config Service 需要 shardCluster 和授权应用")
	}
	if len(a.AppKeys) == 0 {
		a.AppKeys = []string{"Apollo.AppID", "apollo.app.id", "app.id", "Name"}
	}
	for app, c := range a.Apps {
		if !serviceToken.MatchString(app) || len(c.Namespaces) == 0 || c.IP != "" && net.ParseIP(c.IP) == nil || len(c.Label) > 256 || c.SecretEnv != "" && !baseKeyName.MatchString(c.SecretEnv) {
			return errors.New("Config Service 应用或客户端参数无效")
		}
		for _, n := range c.Namespaces {
			if !serviceToken.MatchString(n) {
				return errors.New("Config Service 命名空间无效")
			}
		}
		if u.Scheme == "http" && !net.ParseIP(u.Hostname()).IsLoopback() && (c.SecretEnv != "" || a.Simulation) {
			return errors.New("签名请求或模拟服务请使用 HTTPS 或本机回环地址")
		}
	}
	return nil
}

func (a *apolloService) lookup(s shardScope) shardResult {
	var out shardResult
	note := func(text string) { out.notes = append(out.notes, text) }
	note("Apollo Config Service · " + s.Env + " / " + s.Cluster + " · " + s.App + " / " + s.Namespace)
	if a.Simulation {
		note("隔离模拟 · 仅验证分表逻辑，生产物理表未确认")
	}
	c, ok := a.Apps[s.App]
	if !ok || !slices.Contains(c.Namespaces, s.Namespace) {
		note("未授权此应用或命名空间，未发送请求")
		return out
	}
	endpoint, err := url.JoinPath(a.URL, "configs", s.App, s.Cluster, s.Namespace)
	if err != nil {
		note("地址无效")
		return out
	}
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		note("请求参数无效")
		return out
	}
	// An empty releaseKey requests the full release, including public defaults.
	req.URL.RawQuery = url.Values{"releaseKey": {""}, "ip": {c.IP}, "label": {c.Label}}.Encode()
	secret := a.localSecret
	if c.SecretEnv != "" {
		secret = os.Getenv(c.SecretEnv)
		if secret == "" {
			note("未提供 Apollo 签名密钥，未发送请求")
			return out
		}
	}
	if secret != "" {
		// Match agollo's default request signature.
		stamp := strconv.FormatInt(time.Now().UnixMilli(), 10)
		mac := hmac.New(sha1.New, []byte(secret))
		io.WriteString(mac, stamp+"\n"+req.URL.Path+"?"+req.URL.RawQuery)
		req.Header.Set("Timestamp", stamp)
		req.Header.Set("Authorization", "Apollo "+s.App+":"+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	client := http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if a.discovered {
		client.Transport = &http.Transport{DialContext: dialApollo, DisableKeepAlives: true}
	}
	resp, err := client.Do(req)
	if err != nil {
		note("只读请求失败，请核对连接、超时和证书")
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		note(fmt.Sprintf("未取得完整发布配置 · HTTP %d", resp.StatusCode))
		return out
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, configLimit+1))
	var release struct {
		AppID, Cluster, NamespaceName, ReleaseKey string
		Configurations                            map[string]json.RawMessage
	}
	if err != nil || len(data) > configLimit || json.Unmarshal(data, &release) != nil || release.Configurations == nil || release.ReleaseKey == "" {
		note("发布数据无效、不完整或超出大小限制")
		return out
	}
	if release.AppID != s.App || release.Cluster != s.Cluster || release.NamespaceName != s.Namespace {
		note("返回应用、集群或命名空间不匹配，已忽略")
		return out
	}
	for key, raw := range release.Configurations {
		if !strings.HasPrefix(key, s.Prefix) {
			continue
		}
		var v string
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &v) != nil || json.Unmarshal([]byte(v), &obj) != nil || obj == nil {
			out.rows = nil
			note("存在无法解析的分表项，无法排除冲突，停止选表")
			return out
		}
		out.rows = append(out.rows, shardRow{key, v})
	}
	out.published = true
	note(fmt.Sprintf("当前下发 · 匹配 %d 项，按客户端请求范围解析，未验证实例刷新、缓存命中或 SQL 执行", len(out.rows)))
	if c.IP == "" || c.Label == "" {
		note("未指定完整客户端 IP 和标签，灰度实例可能收到不同配置")
	}
	return out
}
