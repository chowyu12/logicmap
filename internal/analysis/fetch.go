package analysis

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/module"
)

type Download struct {
	Module string
	Error  string `json:",omitempty"`
}

func moduleDir(key string) (string, error) {
	name, version, ok := strings.Cut(key, "@")
	if !ok || module.Check(name, version) != nil || module.CanonicalVersion(version) != version || strings.HasPrefix(name, "-") {
		return "", errors.New("无效的模块或版本")
	}
	mod, _ := module.EscapePath(name)
	v, _ := module.EscapeVersion(version)
	return filepath.Join(moduleCache(), filepath.FromSlash(mod+"@"+v)), nil
}

func (g *CallGraph) missing(r *resolver) {
	seen := map[string]bool{}
	add := func(key string) {
		if seen[key] {
			return
		}
		seen[key] = true
		dir, err := moduleDir(key)
		if err != nil {
			return
		}
		if _, err = os.Stat(filepath.Join(dir, "go.mod")); os.IsNotExist(err) {
			g.MissingModules = append(g.MissingModules, key)
		}
	}
	for _, client := range r.boundaries {
		add(client.Module)
	}
	// Ignore unrelated version differences in logging and runtime helpers.
	parents := make([][]int, len(g.Nodes))
	reachable := make([]bool, len(g.Nodes))
	var queue []int
	for _, e := range g.Edges {
		parents[e.To] = append(parents[e.To], e.From)
		if e.RPC != "" {
			queue = append(queue, e.From)
		}
	}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		if !reachable[i] {
			reachable[i] = true
			queue = append(queue, parents[i]...)
		}
	}
	for _, e := range g.Edges {
		if e.MissingVersion != "" && (e.RPC != "" || reachable[e.To]) {
			add(e.MissingVersion)
		}
	}
	slices.Sort(g.MissingModules)
}

func goBinary() string {
	if bin, err := exec.LookPath("go"); err == nil && filepath.IsAbs(bin) {
		return bin
	}
	// Finder does not inherit interactive shell paths.
	if runtime.GOOS == "darwin" {
		for _, bin := range []string{"/usr/local/go/bin/go", "/opt/homebrew/bin/go", "/usr/local/bin/go"} {
			if st, e := os.Stat(bin); e == nil && st.Mode().IsRegular() {
				return bin
			}
		}
	}
	return ""
}

func downloadModule(ctx context.Context, key string) error {
	if _, err := moduleDir(key); err != nil {
		return err
	}
	_, err := fetchVersion(ctx, key)
	return err
}
func resolveRevision(ctx context.Context, name, rev string) (string, error) {
	if module.CheckPath(name) != nil || !revisionID.MatchString(rev) && module.Check(name, rev) != nil {
		return "", errors.New("无效部署版本")
	}
	return fetchVersion(ctx, name+"@"+rev)
}
func fetchVersion(ctx context.Context, key string) (string, error) {
	name, rev, _ := strings.Cut(key, "@")
	bin := goBinary()
	if bin == "" {
		return "", errors.New("未找到 Go 工具链")
	}
	dir, err := os.MkdirTemp("", "logicmap-mod-*")
	if err != nil {
		return "", errors.New("无法创建临时目录")
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "mod", "download", "-json", key)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GO111MODULE=on", "GOTOOLCHAIN=local", "GIT_TERMINAL_PROMPT=0", "GOMODCACHE="+moduleCache())
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", errors.New("下载超时")
	}
	var result struct {
		Path, Version, Dir, Error string
		Origin                    struct{ Hash string }
	}
	// Never echo raw Git or proxy diagnostics, which can contain credentials.
	if json.Unmarshal(out, &result) != nil || err != nil || result.Error != "" || result.Path != name || module.Check(name, result.Version) != nil || result.Dir == "" {
		return "", errors.New("下载失败，请检查版本、Go 私有模块配置、网络和仓库权限")
	}
	if rev != result.Version && !(revisionID.MatchString(rev) && strings.HasPrefix(result.Origin.Hash, rev)) {
		return "", errors.New("部署提交不匹配")
	}
	return result.Version, nil
}

func Trace(paths []string, o TraceOptions) (CallGraph, error) {
	if o.SKU != "" {
		if !skuDigits.MatchString(o.SKU) {
			return CallGraph{}, errors.New("SKU 需为 1 至 32 位数字")
		}
		o.Logic = true
	} else if o.SKUConfig != "" {
		return CallGraph{}, errors.New("使用分表配置时需要提供 SKU")
	}
	if o.LiveProfile != "" {
		if o.HTTPConfig != "" {
			return CallGraph{}, errors.New("实时追踪和离线快照不能同时启用")
		}
		run, err := startLive(o.LiveProfile)
		if err != nil {
			return CallGraph{}, err
		}
		o.live = run
		o.Logic = true
	}
	var g CallGraph
	var err error
	if !o.FetchDeps {
		g, err = traceLocal(paths, o)
	} else {
		g, err = traceWithDownloads(paths, o, downloadModule)
	}
	if err == nil && o.SKU != "" {
		err = g.resolveSKU(o)
	}
	return g, err
}

func traceWithDownloads(paths []string, o TraceOptions, download func(context.Context, string) error) (CallGraph, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	seen := map[string]bool{}
	var results []Download
	for round := 0; ; round++ {
		g, err := traceLocal(paths, o)
		if err != nil {
			return g, err
		}
		changed := false
		for _, key := range g.MissingModules {
			if seen[key] {
				continue
			}
			if round >= 3 || len(seen) >= 12 || ctx.Err() != nil {
				g.Warnings = append(g.Warnings, "已达到依赖下载上限，可重新追踪剩余模块")
				break
			}
			seen[key] = true
			res := Download{Module: key}
			if err := download(ctx, key); err != nil {
				res.Error = err.Error()
			} else {
				changed = true
			}
			results = append(results, res)
		}
		if !changed {
			g.Downloads = results
			return g, nil
		}
	}
}
