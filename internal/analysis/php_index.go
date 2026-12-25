package analysis

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	php "github.com/laytan/php-parser/pkg/ast"
	"github.com/laytan/php-parser/pkg/conf"
	"github.com/laytan/php-parser/pkg/parser"
	"github.com/laytan/php-parser/pkg/version"
	"github.com/laytan/php-parser/pkg/visitor"
	"github.com/laytan/php-parser/pkg/visitor/nsresolver"
	"github.com/laytan/php-parser/pkg/visitor/traverser"
)

// PHP files are parsed lazily by controller/class name. The index is scoped
// to the selected source roots and never loads a PHP runtime or autoloader.
type phpIndex struct {
	files    map[string][]*phpFile
	modules  map[string]map[string]bool
	prefixes map[string]string
}
type phpFile struct {
	loc                 Location
	full, service, base string
	bytes               []byte
	class               *phpClass
	loaded              bool
}
type phpClass struct {
	*phpFile
	name, parent string
	names        map[php.Vertex]string
	methods      map[string]*php.StmtClassMethod
}
type phpMethod struct {
	c  *phpClass
	fn *php.StmtClassMethod
}
type phpVisitor struct {
	visitor.Null
	visit func(php.Vertex) bool
}

func (v *phpVisitor) EnterNode(n php.Vertex) bool { return v.visit(n) }
func phpWalk(n php.Vertex, visit func(php.Vertex) bool) {
	traverser.NewTraverser(&phpVisitor{visit: visit}).Traverse(n)
}
func (f *phpFile) text(n php.Vertex) string {
	if n == nil || n.GetPosition() == nil {
		return ""
	}
	p := n.GetPosition()
	if p.StartPos < 0 || p.EndPos > len(f.bytes) || p.StartPos > p.EndPos {
		return ""
	}
	return string(f.bytes[p.StartPos:p.EndPos])
}
func (f *phpFile) load() *phpClass {
	if f.loaded {
		return f.class
	}
	f.loaded = true
	f.bytes, _ = os.ReadFile(f.full)
	root, err := parser.Parse(f.bytes, conf.Config{Version: &version.Version{Major: 8, Minor: 1}})
	if err != nil || root == nil {
		return nil
	}
	names := nsresolver.NewNamespaceResolver()
	traverser.NewTraverser(names).Traverse(root)
	phpWalk(root, func(n php.Vertex) bool {
		c, ok := n.(*php.StmtClass)
		if !ok {
			return true
		}
		if !strings.EqualFold(f.text(c.Name), strings.TrimSuffix(filepath.Base(f.full), ".php")) {
			return false
		}
		f.class = &phpClass{phpFile: f, name: names.ResolvedNames[c], parent: names.ResolvedNames[c.Extends], names: names.ResolvedNames, methods: map[string]*php.StmtClassMethod{}}
		for _, member := range c.Stmts {
			if fn, ok := member.(*php.StmtClassMethod); ok {
				f.class.methods[strings.ToLower(f.text(fn.Name))] = fn
			}
		}
		return false
	})
	return f.class
}

var phpModule = regexp.MustCompile(`(?s)['"]([\w-]+)['"]\s*=>\s*(?:\[|array\s*\()\s*['"]class['"]\s*=>\s*['"]([\w\\]+)\\\w+['"]`)
var phpPrefix = regexp.MustCompile(`['"]tablePrefix['"]\s*=>\s*['"]([\w.]+)['"]`)

func indexPHP(paths []string, ws Workspace) *phpIndex {
	p := &phpIndex{files: map[string][]*phpFile{}, modules: map[string]map[string]bool{}, prefixes: map[string]string{}}
	for i, root := range paths {
		repos := map[string]int{}
		for j, r := range ws.Repositories {
			if r.Root == i {
				repos[filepath.Join(root, r.Path)] = j
			}
		}
		dirs := map[string]int{filepath.Dir(root): -1}
		filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			id := dirs[filepath.Dir(file)]
			if d.IsDir() {
				if file != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor" || d.Name() == "node_modules" || d.Name() == "target" || d.Name() == "runtime") {
					return fs.SkipDir
				}
				if repo, ok := repos[file]; ok {
					id = repo
				}
				dirs[file] = id
				return nil
			}
			if filepath.Ext(file) != ".php" || !d.Type().IsRegular() {
				return nil
			}
			if info, e := d.Info(); e != nil || info.Size() > 4<<20 {
				return nil
			}
			base := root
			if id >= 0 {
				base = filepath.Join(root, ws.Repositories[id].Path)
			}
			f := &phpFile{full: file, base: base, service: filepath.Base(base), loc: Location{Root: i, Repo: id, Path: relative(root, file)}}
			key := strings.ToLower(strings.TrimSuffix(d.Name(), ".php"))
			p.files[key] = append(p.files[key], f)
			if strings.Contains("/"+relative(root, file), "/config/") {
				data, _ := os.ReadFile(file)
				for _, m := range phpModule.FindAllSubmatch(data, -1) {
					k := base + "|" + string(m[1])
					if p.modules[k] == nil {
						p.modules[k] = map[string]bool{}
					}
					p.modules[k][strings.ToLower(strings.ReplaceAll(string(m[2]), `\\`, `\`))] = true
				}
				if m := phpPrefix.FindSubmatch(data); m != nil {
					prefix := string(m[1])
					if old, ok := p.prefixes[key]; ok && old != prefix {
						prefix = ""
					}
					p.prefixes[key] = prefix
				}
			}
			return nil
		})
	}
	return p
}
func (p *phpIndex) class(owner *phpClass, name string) *phpClass {
	if name == "" {
		return nil
	}
	if name == "self" || name == "static" {
		return owner
	}
	if name == "parent" {
		name = owner.parent
	}
	var other *phpClass
	for _, file := range p.files[strings.ToLower(name[strings.LastIndex(name, `\`)+1:])] {
		c := file.load()
		if c == nil || !strings.EqualFold(c.name, name) {
			continue
		}
		if c.loc.Root == owner.loc.Root && c.loc.Repo == owner.loc.Repo {
			return c
		}
		if other != nil {
			return nil
		}
		other = c
	}
	return other
}
func (p *phpIndex) method(c *phpClass, name string) phpMethod {
	for i := 0; i < 12 && c != nil; i++ {
		if fn := c.methods[strings.ToLower(name)]; fn != nil {
			return phpMethod{c, fn}
		}
		c = p.class(c, c.parent)
	}
	return phpMethod{}
}
func (p *phpIndex) routes(route string) []phpMethod {
	parts := strings.Split(strings.Trim(route, "/"), "/")
	if len(parts) < 2 {
		return nil
	}
	compact := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "") }
	var found []phpMethod
	for _, file := range p.files[compact(parts[len(parts)-2])+"controller"] {
		c := file.load()
		if c == nil {
			continue
		}
		if len(parts) > 2 {
			prefix := strings.Join(parts[:len(parts)-2], "/")
			ns := strings.ToLower(c.name)
			if j := strings.LastIndex(ns, `\controllers\`); j >= 0 {
				ns = ns[:j]
			} else {
				continue
			}
			if !p.modules[file.base+"|"+prefix][ns] {
				continue
			}
		} else if strings.Contains(strings.ToLower(c.name), `\modules\`) {
			continue
		}
		if m := p.method(c, "action"+compact(parts[len(parts)-1])); m.fn != nil {
			found = append(found, m)
		}
	}
	return found
}
