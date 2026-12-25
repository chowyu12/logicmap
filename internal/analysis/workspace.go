package analysis

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
)

// All references are local to an index. Module paths are not checkout identities.
type Workspace struct {
	Version      int
	APIs         []API
	Roots        []string
	Repositories []Repository
	Files        []IndexedFile
	Links        []Link
	Warnings     []string
}
type Repository struct {
	Root    int
	Path    string
	Git     bool
	Cached  bool `json:",omitempty"`
	Modules []Module
}
type Module struct{ Path, Name string }
type IndexedFile struct {
	Repo          int
	Path, Package string
	ModulePath    string `json:",omitempty"`
	Generated     bool
	Symbols       []Symbol
}
type Symbol struct {
	Name string
	Line int
}
type Link struct {
	From, To  int
	Ambiguous bool
	Imports   []string
}

func Roots(paths []string) ([]string, error) {
	if len(paths) == 0 {
		paths = []string{"."}
	}
	var roots []string
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		abs, err = filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, err
		}
		roots = append(roots, abs)
	}
	slices.Sort(roots)
	var out []string
	for _, p := range roots {
		covered := false
		for _, parent := range out {
			rel, err := filepath.Rel(parent, p)
			if err == nil && filepath.IsLocal(rel) {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, p)
		}
	}
	return out, nil
}

func relative(root, p string) string {
	rel, _ := filepath.Rel(root, p)
	return filepath.ToSlash(rel)
}

func walk(root string, dir func(string), visit func(string, []byte) error, warn func(string)) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			warn(relative(root, p) + ": 目录不可读")
			return nil
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "node_modules" || d.Name() == "target") {
				return fs.SkipDir
			}
			if dir != nil {
				dir(p)
			}
			return nil
		}
		if !d.Type().IsRegular() || (filepath.Ext(p) != ".go" && !(dir != nil && filepath.Ext(p) == ".api")) || p != root && strings.HasSuffix(p, "_test.go") {
			return nil
		}
		stat, err := d.Info()
		if err != nil || stat.Size() > 32<<20 {
			warn(relative(root, p) + ": 文件不可读或超过 32 MiB")
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			warn(relative(root, p) + ": 无法读取")
			return nil
		}
		return visit(p, src)
	})
}

func functionName(fn *ast.FuncDecl, text func(ast.Node) string) string {
	name := fn.Name.Name
	if fn.Recv != nil && len(fn.Recv.List) > 0 {
		name = "(" + text(fn.Recv.List[0].Type) + ")." + name
	}
	return name
}

func Index(paths []string) (Workspace, error) { return index(paths, nil) }

type sourceVisitor func(root, repo int, path, pkg string, src []byte, file *ast.File) *unit

func index(paths []string, visitSource sourceVisitor) (Workspace, error) {
	return indexScope(paths, visitSource, nil)
}

// Tracing a selected entry needs imports from the entire workspace, but
// route declarations only from the selected repository.
func indexScope(paths []string, visitSource sourceVisitor, target *TraceOptions) (Workspace, error) {
	type deferredFile struct {
		repo     int
		rel, pkg string
		data     []byte
	}
	var deferred []deferredFile
	w := Workspace{Version: 1}
	api := newAPIIndex()
	var cache cachePlan
	if target != nil && target.routes != nil {
		cache.deployed = target.routes.Deployments
	}
	roots, err := Roots(paths)
	if err != nil {
		return w, err
	}
	warn := func(msg string) { w.Warnings = append(w.Warnings, msg) }
	packages := map[string]map[int]bool{}
	imports := map[int]map[string]bool{}
	for ri, root := range roots {
		stat, err := os.Stat(root)
		if err != nil {
			return w, err
		}
		if !stat.IsDir() {
			return w, fmt.Errorf("工作区需要目录: %s", root)
		}
		w.Roots = append(w.Roots, filepath.Base(root))
		type scope struct {
			repo          int
			modRoot, name string
		}
		scopes := map[string]scope{}
		newRepo := func(p string, git bool) int {
			id := len(w.Repositories)
			w.Repositories = append(w.Repositories, Repository{Root: ri, Path: relative(root, p), Git: git})
			imports[id] = map[string]bool{}
			return id
		}
		loose := -1
		ensure := func(s scope) int {
			if s.repo >= 0 {
				return s.repo
			}
			if loose < 0 {
				loose = newRepo(root, false)
			}
			return loose
		}
		dir := func(p string) {
			s := scope{repo: -1}
			if p != root {
				s = scopes[filepath.Dir(p)]
			}
			if st, e := os.Lstat(filepath.Join(p, ".git")); e == nil && (st.IsDir() || st.Mode().IsRegular()) {
				s = scope{repo: newRepo(p, true)}
			}
			mod := filepath.Join(p, "go.mod")
			if st, e := os.Lstat(mod); e == nil && st.Mode().IsRegular() {
				s.repo = ensure(s)
				s.modRoot = p
				s.name = ""
				if st.Size() < 4<<20 {
					if b, e := os.ReadFile(mod); e == nil {
						s.name = modfile.ModulePath(b)
						if visitSource != nil {
							cache.add(p, b)
						}
					}
				}
				if s.name == "" {
					warn(relative(root, mod) + ": 无法识别模块名")
				}
				r := &w.Repositories[s.repo]
				r.Modules = append(r.Modules, Module{relative(root, p), s.name})
			}
			scopes[p] = s
		}
		visit := func(p string, b []byte) error {
			rel := relative(root, p)
			parent := filepath.Dir(p)
			s := scopes[parent]
			id := ensure(s)
			module := ""
			if s.modRoot != "" {
				module = relative(root, s.modRoot)
			}
			routes := target == nil || target.Logic || target.HTTPMethod != "" && (target.Repo < 0 || target.Repo == id)
			if filepath.Ext(p) == ".api" {
				if !routes {
					return nil
				}
				api.contract(ri, id, rel, module, b)
				return nil
			}
			fs := token.NewFileSet()
			mode := parser.SkipObjectResolution | parser.ParseComments
			if !routes {
				mode = parser.SkipObjectResolution | parser.ImportsOnly
			}
			f, e := parser.ParseFile(fs, rel, b, mode)
			if e != nil {
				warn(fmt.Sprintf("%d/%s", ri, e))
				return nil
			}
			pkg := s.name
			if s.name != "" {
				if parent != s.modRoot {
					pkg += "/" + relative(s.modRoot, parent)
				}
				if packages[pkg] == nil {
					packages[pkg] = map[int]bool{}
				}
				packages[pkg][id] = true
			}
			if routes {
				api.goFile(ri, id, rel, module, pkg, fs, f)
			} else if target.HTTPMethod != "" && pkg != "" {
				deferred = append(deferred, deferredFile{id, rel, pkg, b})
			}
			var u *unit
			if visitSource != nil {
				u = visitSource(ri, id, rel, pkg, b, f)
				u.moduleRoot = s.modRoot
			}
			for _, imp := range f.Imports {
				if path, e := strconv.Unquote(imp.Path.Value); e == nil {
					imports[id][path] = true
					if visitSource != nil {
						cache.use(s.modRoot, path, u)
					}
				}
			}
			if !routes {
				return nil
			}
			file := indexedFile(id, rel, module, b, fs, f)
			w.Files = append(w.Files, file)
			return nil
		}
		if err := walk(root, dir, visit, warn); err != nil {
			return w, err
		}
	}
	// A route can directly import a handler from another repository.
	if len(deferred) > 0 {
		needed := map[string]bool{}
		for _, a := range api.routes {
			if a.Path == target.URL && strings.EqualFold(a.Method, target.HTTPMethod) {
				needed[a.importPath] = true
			}
		}
		for _, d := range deferred {
			if !needed[d.pkg] {
				continue
			}
			fs := token.NewFileSet()
			if f, e := parser.ParseFile(fs, d.rel, d.data, parser.SkipObjectResolution); e == nil {
				api.packages[d.pkg] = appendUniqueDir(api.packages[d.pkg], packageDir{d.repo, filepath.ToSlash(filepath.Dir(d.rel))})
				w.Files = append(w.Files, indexedFile(d.repo, d.rel, "", d.data, fs, f))
			}
		}
	}
	api.finish(&w)
	if visitSource != nil {
		cache.load(&w, visitSource)
	}
	// Keep alternative checkouts as candidates; never infer RPCs from an import.
	for from, paths := range imports {
		type key struct {
			to        int
			ambiguous bool
		}
		grouped := map[key][]string{}
		for path := range paths {
			targets := packages[path]
			if targets[from] {
				continue
			}
			for to := range targets {
				k := key{to, len(targets) > 1}
				grouped[k] = append(grouped[k], path)
			}
		}
		for k, paths := range grouped {
			slices.Sort(paths)
			w.Links = append(w.Links, Link{From: from, To: k.to, Ambiguous: k.ambiguous, Imports: paths})
		}
	}
	slices.SortFunc(w.Links, func(a, b Link) int {
		if a.From != b.From {
			return a.From - b.From
		}
		if a.To != b.To {
			return a.To - b.To
		}
		if a.Ambiguous == b.Ambiguous {
			return 0
		}
		if a.Ambiguous {
			return 1
		}
		return -1
	})
	return w, nil
}

func appendUniqueDir(dirs []packageDir, item packageDir) []packageDir {
	if !slices.Contains(dirs, item) {
		return append(dirs, item)
	}
	return dirs
}
func indexedFile(id int, rel, module string, b []byte, fs *token.FileSet, f *ast.File) IndexedFile {
	file := IndexedFile{Repo: id, Path: rel, Package: f.Name.Name, Generated: ast.IsGenerated(f)}
	file.ModulePath = module
	pos := func(p token.Pos) token.Position { return fs.PositionFor(p, false) }
	text := func(n ast.Node) string { return string(b[pos(n.Pos()).Offset:pos(n.End()).Offset]) }
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
			file.Symbols = append(file.Symbols, Symbol{functionName(fn, text), pos(fn.Pos()).Line})
		}
	}
	return file
}
