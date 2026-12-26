package analysis

import (
	"bytes"
	"fmt"
	"go/ast"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ConfigRef describes the lookup without serializing a whole configuration,
// request URL or credential. Only the resulting Redis key goes on the access.
type ConfigRef struct {
	Item, Namespace, Environment, Source, Status string
}
type configDoc struct {
	app                            string
	skuPrefixes                    map[string]string
	switches                       map[string]string
	module, namespace, env, source string
	values                         map[string]string
}
type redisConfigs struct {
	roots      []string
	repos      []Repository
	resolver   *resolver
	env        string
	extra      []configDoc
	local      map[configScope][]configDoc
	namespaces map[configScope]map[string]string
}

const configLimit = 2 << 20

var profileName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func newRedisConfigs(paths []string, t RedisTarget) (*redisConfigs, error) {
	if t.Env != "" && !profileName.MatchString(t.Env) {
		return nil, fmt.Errorf("配置环境仅支持字母、数字、下划线和短横线")
	}
	roots, err := Roots(paths)
	if err != nil {
		return nil, err
	}
	c := &redisConfigs{roots: roots, env: t.Env, local: map[configScope][]configDoc{}, namespaces: map[configScope]map[string]string{}}
	if t.Source != "" {
		c.extra, err = readConfigSource(t.Source)
		if err != nil {
			return nil, err
		}
	} else if t.Env != "" {
		if dir, e := os.UserConfigDir(); e == nil {
			file := filepath.Join(dir, "com.chowyu12.logicmap", "redis", t.Env+".json")
			if _, e := os.Lstat(file); e == nil {
				docs, err := readConfigSource(file)
				if err != nil {
					return nil, err
				}
				for _, doc := range docs {
					if doc.module != "" && doc.env == t.Env {
						c.extra = append(c.extra, doc)
					}
				}
			}
		}
	}
	return c, nil
}

// Only an explicitly supplied endpoint can trigger network access. No redirects,
// workspace-specified addresses or forwarding of local source or query data.
func readConfigSource(source string) ([]configDoc, error) {
	if !strings.Contains(source, "://") {
		return readConfigFile(source, filepath.Base(source))
	}
	u, err := url.Parse(source)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("请使用无账号信息的 HTTPS 配置快照地址")
	}
	client := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Get(source)
	if err != nil {
		return nil, fmt.Errorf("无法读取配置中心，请检查连接或导入本地快照")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("配置中心响应 HTTP %d", res.StatusCode)
	}
	return decodeConfig(res.Body, "配置中心 "+u.Host, ".json")
}
func readConfigFile(file, label string) ([]configDoc, error) {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > configLimit {
		return nil, fmt.Errorf("配置文件不可用或超过 2 MiB")
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, fmt.Errorf("无法打开配置文件")
	}
	defer f.Close()
	return decodeConfig(f, label, strings.ToLower(filepath.Ext(file)))
}
func decodeConfig(r io.Reader, label, ext string) ([]configDoc, error) {
	data, err := io.ReadAll(io.LimitReader(r, configLimit+1))
	if err != nil || len(data) > configLimit {
		return nil, fmt.Errorf("配置读取失败或超过 2 MiB")
	}
	root := map[string]any{}
	if ext == ".properties" || ext == ".env" || strings.HasPrefix(filepath.Base(label), ".env.") {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
				continue
			}
			k, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
			if !ok {
				continue
			}
			v = strings.TrimSpace(v)
			if len(v) >= 2 && (v[0] == '"' || v[0] == 39) && v[0] == v[len(v)-1] {
				v = v[1 : len(v)-1]
			}
			root[strings.TrimSpace(k)] = v
		}
	} else if yaml.Unmarshal(data, &root) != nil {
		return nil, fmt.Errorf("无法解析配置，请使用 JSON、YAML、properties 或 .env")
	}
	// Support plain nested maps, namespace snapshots, and key/value list exports.
	records := []any{root}
	if entries, ok := root["sources"].([]any); ok {
		records = entries
	}
	var docs []configDoc
	for _, entry := range records {
		obj, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		for range 2 {
			if inner, ok := obj["data"].(map[string]any); ok && obj["configurations"] == nil && obj["list"] == nil && obj["namespace"] == nil && (obj["ok"] != nil || obj["err_code"] != nil) {
				obj = inner
			} else {
				break
			}
		}
		doc := configDoc{source: label, values: map[string]string{}}
		fields := obj
		if cfg, ok := obj["configurations"].(map[string]any); ok {
			fields = cfg
		}
		if list, ok := obj["list"].([]any); ok && (obj["namespace"] != nil || obj["app_id"] != nil || len(obj) == 1) {
			fields = map[string]any{}
			for _, row := range list {
				if pair, ok := row.(map[string]any); ok {
					if k, ok := pair["key"].(string); ok {
						fields[k] = pair["value"]
					}
				}
			}
		}
		if obj["configurations"] != nil || obj["list"] != nil {
			doc.module, _ = obj["module"].(string)
			doc.namespace, _ = obj["namespace"].(string)
			doc.env, _ = obj["env"].(string)
			if doc.namespace == "" {
				doc.namespace, _ = obj["namespaceName"].(string)
			}
			if app, ok := obj["app_id"].(string); ok {
				doc.app = app
				doc.source += " · " + app
			} else if app, ok := obj["appId"].(string); ok {
				doc.source += " · " + app
			}
			if cluster, ok := obj["cluster"].(string); ok {
				doc.source += " · " + cluster
			}
		}
		var flatten func(string, map[string]any)
		flatten = func(prefix string, values map[string]any) {
			for k, v := range values {
				switch val := v.(type) {
				case map[string]any:
					flatten(prefix+k+".", val)
				case string:
					if old, ok := doc.values[prefix+k]; ok && old != val {
						doc.values[prefix+k] = ""
					} else {
						doc.values[prefix+k] = val
					}
				}
			}
		}
		flatten("", fields)
		if len(doc.values) > 0 {
			docs = append(docs, doc)
		}
	}
	if len(docs) == 0 {
		return nil, fmt.Errorf("未找到字符串配置项")
	}
	return docs, nil
}

type configScope struct {
	repo   int
	module Module
}

// Match the nearest enclosing Go module, including nested modules in one repo.
func (c *redisConfigs) scope(f *source) configScope {
	scope := configScope{repo: f.repo}
	for _, m := range c.repos[f.repo].Modules {
		if m.Path == "." || strings.HasPrefix(f.path, m.Path+"/") {
			if scope.module.Path == "" || scope.module.Path == "." || len(m.Path) > len(scope.module.Path) {
				scope.module = m
			}
		}
	}
	return scope
}

func (c *redisConfigs) files(f *source) []configDoc {
	scope := c.scope(f)
	if docs, ok := c.local[scope]; ok {
		return docs
	}
	repo := c.repos[f.repo]
	dir := f.cacheDir
	if !repo.Cached && repo.Root < len(c.roots) {
		path := scope.module.Path
		if path == "" {
			path = repo.Path
		}
		dir = filepath.Join(c.roots[repo.Root], path)
	}
	var docs []configDoc
	if dir != "" {
		for _, sub := range []string{"", "config", "configs", "etc", "conf"} {
			base := filepath.Join(dir, sub)
			if info, err := os.Lstat(base); err != nil || !info.IsDir() {
				continue
			}
			files, _ := os.ReadDir(base)
			for _, file := range files {
				name := file.Name()
				ext := strings.ToLower(filepath.Ext(name))
				if !file.Type().IsRegular() || (!slices.Contains([]string{".yaml", ".yml", ".json", ".properties", ".env"}, ext) && !strings.HasPrefix(name, ".env.")) {
					continue
				}
				stem := strings.TrimSuffix(name, ext)
				if sub == "" && !strings.HasPrefix(name, ".env") && !strings.HasPrefix(stem, "config") && !strings.HasPrefix(stem, "app") && !strings.HasPrefix(stem, "settings") && ext != ".properties" {
					continue
				}
				env := ""
				if strings.HasPrefix(name, ".env.") {
					env = strings.TrimPrefix(name, ".env.")
				} else {
					for _, prefix := range []string{"application", "app", "config", "settings"} {
						if strings.HasPrefix(stem, prefix) && len(stem) > len(prefix) && strings.ContainsAny(stem[len(prefix):len(prefix)+1], "._-") {
							env = stem[len(prefix)+1:]
							break
						}
					}
				}
				if env != "" && c.env != "" && env != c.env {
					continue
				}
				parts, _ := readConfigFile(filepath.Join(base, name), filepath.ToSlash(filepath.Join(sub, name)))
				for _, part := range parts {
					if part.env == "" {
						part.env = env
					}
					docs = append(docs, part)
				}
			}
		}
	}
	c.local[scope] = docs
	return docs
}

// Infer namespaces from assignments and struct initialization within this
// repository. Multiple possible bindings are deliberately left ambiguous.
func (c *redisConfigs) namespace(f *source, field string) string {
	if field == "" {
		return ""
	}
	scope := c.scope(f)
	if c.namespaces[scope] == nil {
		bindings := map[string]string{}
		bind := func(name string, e ast.Expr) {
			call, ok := e.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return
			}
			if !slices.Contains([]string{"getconfig", "namespace", "getnamespace", "loadnamespace", "config"}, strings.ToLower(shortName(call.Fun))) {
				return
			}
			ns := lit(call.Args[0])
			if ns == "" {
				return
			}
			name = strings.ToLower(name)
			if old, found := bindings[name]; found && old != ns {
				bindings[name] = ""
			} else {
				bindings[name] = ns
			}
		}
		for _, u := range c.resolver.dirs {
			if u.repo != f.repo {
				continue
			}
			for _, src := range u.files {
				if c.scope(src) != scope || !bytes.Contains(src.data, []byte("(")) || strings.HasSuffix(src.path, ".pb.go") {
					continue
				}
				if src.tree == nil && !c.resolver.parseSource(src) {
					continue
				}
				ast.Inspect(src.tree, func(n ast.Node) bool {
					switch a := n.(type) {
					case *ast.KeyValueExpr:
						bind(shortName(a.Key), a.Value)
					case *ast.AssignStmt:
						if len(a.Lhs) == len(a.Rhs) {
							for i, lhs := range a.Lhs {
								bind(shortName(lhs), a.Rhs[i])
							}
						}
					case *ast.ValueSpec:
						if len(a.Names) == len(a.Values) {
							for i, lhs := range a.Names {
								bind(lhs.Name, a.Values[i])
							}
						}
					}
					return true
				})
			}
		}
		c.namespaces[scope] = bindings
	}
	return c.namespaces[scope][strings.ToLower(field)]
}

func (c *redisConfigs) lookup(f *source, field, item string) (ConfigRef, string) {
	ref := ConfigRef{Item: item, Environment: c.env, Namespace: c.namespace(f, field), Status: "缺少配置值"}
	best := -1
	value := ""
	for _, doc := range append(c.files(f), c.extra...) {
		if doc.module != "" && c.scope(f).module.Name != doc.module {
			continue
		}
		if (doc.namespace != "" && doc.namespace != ref.Namespace) || (doc.env != "" && c.env != "" && doc.env != c.env) {
			continue
		}
		v, found := doc.values[item]
		if !found {
			continue
		}
		score := 0
		if doc.env != "" && c.env != "" {
			score++
		}
		if doc.namespace != "" {
			score += 2
		}
		if doc.module != "" {
			score += 4
		}
		if score < best {
			continue
		}
		if score == best {
			if value != v || ref.Status == "多份配置冲突" {
				ref.Status = "多份配置冲突"
				ref.Source += " / " + doc.source
				value = ""
			}
			continue
		}
		best = score
		ref.Source = doc.source
		ref.Environment = doc.env
		value = v
		ref.Status = "已解析"
		if v == "" || strings.Contains(v, "${") || strings.Contains(v, "***") || strings.Contains(v, "脱敏") || strings.Contains(strings.ToLower(v), "redacted") || strings.TrimSpace(v) == "" || strings.ContainsAny(v, "\r\n") {
			value = ""
			ref.Status = "配置为空、脱敏或含占位符"
		}
	}
	return ref, value
}

// A missing value permits the code's explicit fallback. Redaction and
// conflicting records are different from absence and must not use it.
func (s redisScope) configuration(field, item string) (keyPattern, bool) {
	unknown := keyPattern{"", ""}
	if s.state.http && baseKeyName.MatchString(item) {
		s.state.config = item
		return keyPattern{baseMarker + item + "\x00"}, true
	}
	if s.state.configs == nil {
		return unknown, false
	}
	ref, v := s.state.configs.lookup(s.m.src, field, item)
	s.state.refs = append(s.state.refs, ref)
	if v != "" {
		return keyPattern{v}, true
	}
	return unknown, ref.Source != ""
}
