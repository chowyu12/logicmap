package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/module"
)

// Commands come exclusively from a private user profile, never a workspace,
// an imported snapshot or an API response. All provider errors are sanitized.
type liveQuery struct {
	Name    string
	Hours   int
	Command []string
	Rows    string
	Limit   int
}
type liveService struct {
	switches                            []string
	Namespace                           string
	Module, Workload, Image, TagPattern string
	Keys                                []string
	Apollo                              liveQuery
}
type liveProfile struct {
	ConfigService               *apolloService
	ShardNamespaces, ShardUsage *liveQuery
	ShardCluster                string
	PublicValuesHidden          bool
	Shards                      *liveQuery
	Upstreams                   *liveQuery
	Discovery                   *discoveryRules
	GatewayFallback             *liveQuery
	Environment                 string
	Kubernetes, Gateway         liveQuery
	Services                    []liveService
	Hours                       int
}
type RequestEvidence struct {
	Implementation                                      *HTTPResolution `json:",omitempty"`
	Gateway                                             string
	Hours                                               int
	Module, Method, Host, Path, Config, Status, Service string
	Site                                                Location
	Hits                                                int
}
type LiveSummary struct {
	GatewayWarning          string                     `json:",omitempty"`
	Requests                []RequestEvidence          `json:",omitempty"`
	Mappings                map[string]*ServiceMapping `json:",omitempty"`
	Environment, ObservedAt string
	Hours, Paths, Routes    int
	Versions                map[string]string
	Releases                map[string]string
}
type liveRun struct {
	upstreams    map[string]UpstreamEvidence
	attempted    map[string]bool
	downloads    []Download
	clientRounds int
	retry        bool
	rounds       int
	snapshot     *routeSnapshot
	summary      *LiveSummary
	profile      liveProfile
	now          time.Time
	err          error
}

func readProfile(name string) (liveProfile, error) {
	var p liveProfile
	dir, err := os.UserConfigDir()
	if err != nil || !profileName.MatchString(name) {
		return p, errors.New("实时配置名称无效")
	}
	file := filepath.Join(dir, "com.chowyu12.logicmap", "live", name+".json")
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() > configLimit {
		return p, fmt.Errorf("请先在用户配置目录创建仅本人可写的实时配置 %s", file)
	}
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &p) != nil || !profileName.MatchString(p.Environment) {
		return p, errors.New("配置文件或环境无效")
	}
	return p, nil
}

func loadProfile(name string) (liveProfile, error) {
	p, err := readProfile(name)
	if err != nil {
		return p, err
	}
	return p, p.validateLive()
}

func (p liveProfile) validateLive() error {
	if len(p.Services) == 0 && p.Discovery == nil || len(p.Services) > 32 || p.Hours < 1 || p.Hours > 168 {
		return errors.New("实时配置无效，请检查环境、服务和时间窗口")
	}
	if p.Discovery != nil {
		if err := p.Discovery.validate(); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, s := range p.Services {
		if seen[s.Module] || module.CheckPath(s.Module) != nil || s.Workload == "" || s.Image == "" || len(s.Keys) == 0 {
			return errors.New("请配置唯一模块、工作负载、镜像名和配置项")
		}
		seen[s.Module] = true
	}
	return nil
}

type limitedOutput struct{ buf bytes.Buffer }

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 8<<20 {
		return 0, io.ErrShortBuffer
	}
	return b.buf.Write(p)
}
func (q liveQuery) read(ctx context.Context, rows any, vars ...string) error {
	return q.readScoped(ctx, rows, nil, vars...)
}
func (q liveQuery) readScoped(ctx context.Context, rows any, scope *shardScope, vars ...string) error {
	if len(q.Command) == 0 || !filepath.IsAbs(q.Command[0]) {
		return errors.New("数据源命令必须使用绝对路径")
	}
	args := slices.Clone(q.Command[1:])
	replace := strings.NewReplacer(vars...)
	for i, v := range args {
		args[i] = replace.Replace(v)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, q.Command[0], args...)
	cmd.Dir = filepath.Dir(q.Command[0])
	cmd.WaitDelay = 2 * time.Second
	var out limitedOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return errors.New("读取失败，请检查工具、登录、权限或超时")
	}
	data := out.buf.Bytes()
	if q.Rows != "" {
		for _, key := range strings.Split(q.Rows, ".") {
			var obj map[string]json.RawMessage
			if json.Unmarshal(data, &obj) != nil || obj[key] == nil {
				return errors.New("未找到配置的结果字段")
			}
			if scope != nil && bytes.HasPrefix(bytes.TrimSpace(obj[key]), []byte("[")) {
				if err := scope.check(obj); err != nil {
					return err
				}
			}
			data = obj[key]
		}
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) || json.Unmarshal(data, rows) != nil {
		return errors.New("需要 JSON 记录数组")
	}
	return nil
}

type workload struct {
	Labels    map[string]string
	Namespace string
	Name      string
	Images    []string
	Replicas  int
	Updated   int `json:"updated_replicas"`
	Available int `json:"available_replicas"`
	Metadata  struct {
		Namespace  string
		Name       string
		Generation int
	}
	Spec struct {
		Replicas int
		Template struct {
			Spec struct{ Containers []struct{ Image string } }
		}
	}
	Status struct{ UpdatedReplicas, AvailableReplicas, ObservedGeneration, Replicas int }
}

var revisionID = regexp.MustCompile(`^[a-f0-9]{7,40}$`)

func (s liveService) revision(rows []workload) (string, error) {
	re, err := regexp.Compile(s.TagPattern)
	if err != nil || re.NumSubexp() != 1 {
		return "", errors.New("镜像标签表达式须包含一个版本捕获组")
	}
	var rev string
	found := false
	for _, w := range rows {
		if w.Metadata.Name != "" {
			w.Name = w.Metadata.Name
			if w.Name != s.Workload {
				continue
			}
			w.Replicas = w.Spec.Replicas
			w.Updated = w.Status.UpdatedReplicas
			w.Available = w.Status.AvailableReplicas
			if w.Status.ObservedGeneration < w.Metadata.Generation || w.Status.Replicas != w.Replicas {
				return "", errors.New("部署正在更新")
			}
			for _, c := range w.Spec.Template.Spec.Containers {
				w.Images = append(w.Images, c.Image)
			}
		}
		if w.Name != s.Workload {
			continue
		}
		if found || w.Replicas < 1 || w.Updated != w.Replicas || w.Available != w.Replicas {
			return "", errors.New("工作负载不唯一或发布未完成")
		}
		found = true
		for _, image := range w.Images {
			tag, ok := strings.CutPrefix(image, s.Image+":")
			if !ok {
				continue
			}
			m := re.FindStringSubmatch(tag)
			if rev != "" || len(m) != 2 || !revisionID.MatchString(m[1]) && module.CanonicalVersion(m[1]) != m[1] || m[1] == "" {
				return "", errors.New("镜像版本不唯一或无法解析")
			}
			rev = m[1]
		}
	}
	if rev == "" {
		return "", errors.New("没有匹配的工作负载或镜像")
	}
	return rev, nil
}

type release struct {
	ReleaseID      json.Number `json:"release_id"`
	ReleaseKey     string      `json:"releaseKey"`
	Abandoned      bool        `json:"is_abandoned"`
	Configurations json.RawMessage
}

func (s liveService) config(ctx context.Context) (configDoc, error) {
	var rows []release
	var d configDoc
	if err := s.Apollo.read(ctx, &rows); err != nil {
		return d, err
	}
	if len(rows) != 1 || rows[0].Abandoned {
		return d, errors.New("需要一条生效发布")
	}
	r := rows[0]
	values := map[string]string{}
	if json.Unmarshal(r.Configurations, &values) != nil {
		var pairs []struct {
			Key   string
			Value json.RawMessage
		}
		if json.Unmarshal(r.Configurations, &pairs) != nil {
			return d, errors.New("发布配置格式无效")
		}
		for _, p := range pairs {
			if !slices.Contains(s.Keys, p.Key) && !slices.Contains(s.switches, p.Key) {
				continue
			}
			var v string
			if json.Unmarshal(p.Value, &v) != nil {
				return d, errors.New("基址配置不是字符串")
			}
			if old, ok := values[p.Key]; ok && old != v {
				return d, errors.New("基址配置冲突")
			}
			values[p.Key] = v
		}
	}
	d = configDoc{module: s.Module, source: "Apollo", values: map[string]string{}}
	if r.ReleaseID != "" {
		d.source += " · 发布 " + r.ReleaseID.String()
	} else if profileName.MatchString(r.ReleaseKey) {
		d.source += " · 发布 " + r.ReleaseKey
	}
	d.switches = map[string]string{}
	for _, key := range s.switches {
		if switchValue(values[key]) {
			d.switches[key] = values[key]
		}
	}
	var invalid []string
	for _, k := range s.Keys {
		v := values[k]
		u, err := url.Parse(v)
		if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" || strings.ContainsAny(u.Host, "$*{}") {
			invalid = append(invalid, k)
			continue
		}
		d.values[k] = v
	}
	if len(invalid) > 0 {
		return d, fmt.Errorf("基址 %s 缺失或不可用", strings.Join(invalid, ", "))
	}
	return d, nil
}

func startLive(name string) (*liveRun, error) {
	p, err := loadProfile(name)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	snap := &routeSnapshot{Environment: p.Environment, ObservedAt: now.Format(time.RFC3339), Deployments: map[string]string{}}
	run := &liveRun{snapshot: snap, now: now, profile: p, summary: &LiveSummary{Environment: p.Environment, ObservedAt: snap.ObservedAt, Versions: snap.Deployments, Releases: map[string]string{}, Hours: p.Hours}}
	if p.Discovery != nil {
		run.summary.Mappings = map[string]*ServiceMapping{}
		run.attempted = map[string]bool{}
	}
	if len(p.Services) == 0 {
		return run, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var rows []workload
	if err := p.Kubernetes.read(ctx, &rows); err != nil {
		return nil, fmt.Errorf("Kubernetes · %w", err)
	}
	type result struct {
		doc     configDoc
		version string
		err     error
	}
	done := make(chan result, len(p.Services))
	jobs := make(chan struct{}, 4)
	for _, s := range p.Services {
		rev, err := s.revision(rows)
		if err != nil {
			return nil, fmt.Errorf("Kubernetes %s · %w", s.Workload, err)
		}
		go func() {
			jobs <- struct{}{}
			defer func() { <-jobs }()
			d, err := s.config(ctx)
			if err != nil {
				done <- result{err: fmt.Errorf("Apollo %s · %w", s.Module, err)}
				return
			}
			v, err := resolveRevision(ctx, s.Module, rev)
			if err != nil {
				err = fmt.Errorf("部署源码 %s@%s · %w", s.Module, rev, err)
			}
			done <- result{d, v, err}
		}()
	}
	for range p.Services {
		res := <-done
		if res.err != nil {
			return nil, res.err
		}
		snap.Deployments[res.doc.module] = res.version
		snap.docs = append(snap.docs, res.doc)
		run.summary.Releases[res.doc.module] = res.doc.source
	}
	return run, nil
}

var logHost = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,255}$`)
var logPath = regexp.MustCompile(`^/[A-Za-z0-9_./-]{1,400}$`)

func (run *liveRun) gateway(paths, hosts []string, wanted ...gatewayRoute) error {
	slices.Sort(paths)
	paths = slices.Compact(paths)
	run.summary.GatewayWarning = ""
	run.summary.Paths = len(paths)
	run.snapshot.Routes = nil
	run.summary.Routes = 0
	if len(paths) == 0 {
		return nil
	}
	if len(paths) > 100 {
		return errors.New("网关路径超过 100 条，请缩小追踪范围")
	}
	slices.Sort(hosts)
	hosts = slices.Compact(hosts)
	if err := run.queryGateway(run.profile.Gateway, paths, hosts); err != nil {
		if run.profile.GatewayFallback == nil || len(wanted) == 0 {
			return err
		}
		run.summary.GatewayWarning = "主网关查询失败 · " + err.Error()
	}
	run.summary.Routes = len(run.snapshot.Routes)
	if q := run.profile.GatewayFallback; q != nil {
		var missing, domains []string
		for _, w := range wanted {
			if !slices.ContainsFunc(run.snapshot.Routes, func(g gatewayRoute) bool {
				return strings.EqualFold(g.Host, w.Host) && g.Path == w.Path && g.Method == w.Method
			}) {
				missing = append(missing, w.Path)
				domains = append(domains, w.Host)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			slices.Sort(domains)
			if err := run.queryGateway(*q, slices.Compact(missing), slices.Compact(domains)); err != nil {
				run.summary.GatewayWarning = strings.TrimSpace(run.summary.GatewayWarning + " 补充网关查询失败 · " + err.Error())
			}
		}
	}
	run.summary.Routes = len(run.snapshot.Routes)
	return nil
}
func (run *liveRun) queryGateway(q liveQuery, paths, hosts []string) error {
	hours := q.Hours
	if hours == 0 {
		hours = run.profile.Hours
	}
	if hours < 1 || hours > 168 {
		return errors.New("网关时间窗口无效")
	}
	var hostList, terms []string
	for _, host := range hosts {
		if !logHost.MatchString(host) {
			return errors.New("网关主机含不支持的字符")
		}
		hostList = append(hostList, "'"+host+"'")
		terms = append(terms, `\"`+host+`\"`)
	}
	var list []string
	for _, p := range paths {
		if !logPath.MatchString(p) {
			return errors.New("网关路径含不支持的字符")
		}
		list = append(list, "'"+p+"'")
	}
	var rows []struct {
		Host, Method, Path, Service, Address, Backend string
		Hits                                          json.Number
	}
	to := run.now.Unix()
	err := q.read(context.Background(), &rows, "{{hosts}}", strings.Join(hostList, ","), "{{hostTerms}}", strings.Join(terms, " or "), "{{paths}}", strings.Join(list, ","), "{{from}}", strconv.FormatInt(to-int64(hours)*3600, 10), "{{to}}", strconv.FormatInt(to, 10))
	if err != nil {
		return fmt.Errorf("网关日志 · %w", err)
	}
	if limit := q.Limit; limit > 0 && len(rows) >= limit {
		return errors.New("网关聚合结果可能被截断，请缩小范围")
	}
	var accepted []gatewayRoute
	for _, r := range rows {
		hits, err := r.Hits.Int64()
		if err != nil || hits <= 0 || !slices.Contains(hosts, strings.ToLower(r.Host)) || r.Method == "" || r.Service == "" || !slices.Contains(paths, r.Path) || strings.ContainsAny(r.Host+r.Service, "/@?# \n\r") {
			return errors.New("网关聚合字段无效或返回了范围外路径")
		}
		if slices.ContainsFunc(run.snapshot.Routes, func(g gatewayRoute) bool {
			return strings.EqualFold(g.Host, r.Host) && g.Path == r.Path && g.Method == r.Method
		}) {
			continue
		}
		accepted = append(accepted, gatewayRoute{Upstream: run.resolveUpstream(r.Address, r.Backend), Gateway: q.Name, Hours: hours, Method: r.Method, Host: r.Host, Path: r.Path, Service: r.Service, Hits: int(hits)})
	}
	run.snapshot.Routes = append(run.snapshot.Routes, accepted...)
	return nil
}
