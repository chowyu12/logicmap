package analysis

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

// Consider only requirements imported by the declaring workspace module.
// Never run Go, download dependencies or select a newer cached version.
type cachePlan struct {
	deployed map[string]string
	modules  map[string]*modfile.File
	local    map[string]bool
	versions map[string]bool
}

func (p *cachePlan) add(dir string, data []byte) {
	if p.modules == nil {
		p.modules = map[string]*modfile.File{}
		p.local = map[string]bool{}
		p.versions = map[string]bool{}
	}
	p.local[modfile.ModulePath(data)] = true
	if m, err := modfile.Parse("go.mod", data, nil); err == nil {
		p.modules[dir] = m
	}
}
func (p *cachePlan) use(dir, imp string, u *unit) {
	m := p.modules[dir]
	if m == nil {
		return
	}
	var best module.Version
	for _, req := range m.Require {
		name := req.Mod.Path
		if len(name) > len(best.Path) && (imp == name || strings.HasPrefix(imp, name+"/")) {
			best = req.Mod
		}
	}
	if best.Path == "" {
		return
	}
	if u.requires == nil {
		u.requires = map[string]string{}
	}
	u.requires[imp] = ""
	for _, rep := range m.Replace {
		if rep.Old.Path == best.Path && (rep.Old.Version == "" || rep.Old.Version == best.Version) {
			return
		}
	}
	key := best.Path + "@" + best.Version
	p.versions[key] = true
	if v := p.deployed[best.Path]; v != "" {
		p.versions[best.Path+"@"+v] = true
	}
	u.requires[imp] = key
}

func moduleCache() string {
	if dir := os.Getenv("GOMODCACHE"); dir != "" {
		return dir
	}
	if dirs := filepath.SplitList(os.Getenv("GOPATH")); len(dirs) > 0 && dirs[0] != "" {
		return filepath.Join(dirs[0], "pkg", "mod")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "go", "pkg", "mod")
}

func cachedRPC(dir, name string) bool {
	info, err := os.Lstat(filepath.Join(dir, "go.mod"))
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil || modfile.ModulePath(data) != name || !bytes.Contains(data, []byte("google.golang.org/grpc")) {
		return false
	}
	found := false
	filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "testdata") {
			return fs.SkipDir
		}
		if d.Type().IsRegular() && strings.HasSuffix(file, ".pb.go") {
			if st, err := d.Info(); err == nil && st.Size() < 32<<20 {
				if b, err := os.ReadFile(file); err == nil && bytes.Contains(b, []byte("ServiceDesc")) {
					found = true
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return found
}

func (p *cachePlan) load(w *Workspace, visit sourceVisitor) {
	base, err := filepath.EvalSymlinks(moduleCache())
	if err != nil || !filepath.IsAbs(base) {
		return
	}
	// Visit imported transitive dependencies once per module version. Keep
	// workspace roots first and the order deterministic even for cyclic imports.
	visited := map[string]bool{}
	for len(visited) < len(p.versions) {
		for _, key := range slices.Sorted(maps.Keys(p.versions)) {
			if visited[key] {
				continue
			}
			visited[key] = true
			name, version, _ := strings.Cut(key, "@")
			if p.local[name] || version == "" {
				continue
			}
			escaped, e := module.EscapePath(name)
			v, ev := module.EscapeVersion(version)
			if e != nil || ev != nil || module.Check(name, version) != nil {
				continue
			}
			dir := filepath.Join(base, filepath.FromSlash(escaped+"@"+v))
			if real, e := filepath.EvalSymlinks(dir); e != nil || real != dir || !cachedRPC(dir, name) {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
			if err != nil {
				continue
			}
			p.modules[dir], _ = modfile.Parse("go.mod", data, nil)
			// Append roots without changing the indices of user-selected directories.
			root, repo := len(w.Roots), len(w.Repositories)
			w.Roots = append(w.Roots, "Go 缓存 · "+name+"@"+version)
			w.Repositories = append(w.Repositories, Repository{Root: root, Path: ".", Modules: []Module{{".", name}}, Cached: true})
			warn := func(s string) { w.Warnings = append(w.Warnings, name+": "+s) }
			err = walk(dir, nil, func(file string, data []byte) error {
				rel := relative(dir, file)
				if strings.Contains("/"+rel, "/testdata/") {
					return nil
				}
				f, err := parser.ParseFile(token.NewFileSet(), rel, data, parser.SkipObjectResolution|parser.ImportsOnly)
				if err != nil {
					warn(rel + " 解析失败")
					return nil
				}
				u := visit(root, repo, rel, path.Join(name, path.Dir(rel)), data, f)
				u.cacheKey, u.cacheDir = key, dir
				for _, imp := range f.Imports {
					name := lit(imp.Path)
					if name != "" {
						p.use(dir, name, u)
					}
				}
				return nil
			}, warn)
			if err != nil {
				warn("缓存目录不可读")
			}
		}
	}
}
