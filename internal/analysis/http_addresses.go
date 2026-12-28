package analysis

import (
	"bytes"
	"go/ast"
	"net/url"
	"strings"
)

type HTTPAddress struct {
	Method, Address string
	Count           int
}

// Only expose the base and path. Never emit userinfo, fragments or query strings.
func httpBase(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, "{}$*") {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

type baseBinding struct{ field, key string }

// Resolve an injected base from assignments in the same module. Ambiguous
// assignments must not silently select one configuration item.
func (c *redisConfigs) baseBinding(f *source, name string) baseBinding {
	scope := c.scope(f)
	choices := map[baseBinding]bool{}
	bind := func(lhs, rhs ast.Expr) {
		if shortName(lhs) != name {
			return
		}
		if ix, ok := rhs.(*ast.IndexExpr); ok && baseKeyName.MatchString(lit(ix.Index)) {
			choices[baseBinding{shortName(ix.X), lit(ix.Index)}] = true
		}
	}
	for _, u := range c.resolver.dirs {
		if u.repo != f.repo {
			continue
		}
		for _, src := range u.files {
			if c.scope(src) != scope || !bytes.Contains(src.data, []byte(name)) || strings.HasSuffix(src.path, ".pb.go") || !c.resolver.parseSource(src) {
				continue
			}
			ast.Inspect(src.tree, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.AssignStmt:
					for i, lhs := range v.Lhs {
						if i < len(v.Rhs) {
							bind(lhs, v.Rhs[i])
						}
					}
				case *ast.KeyValueExpr:
					bind(v.Key, v.Value)
				}
				return true
			})
		}
	}
	if len(choices) == 1 {
		for v := range choices {
			return v
		}
	}
	return baseBinding{}
}

func (b *flowBuilder) addressList(c *redisConfigs) {
	c.resolver = b.resolver
	c.namespaces = map[configScope]map[string]string{}
	type fieldKey struct {
		scope configScope
		name  string
	}
	bindings := map[fieldKey]baseBinding{}
	for site, r := range b.resources {
		if r.System != "HTTP" {
			continue
		}
		f := b.methods[site.id].src
		field := ""
		if r.BaseField != "" {
			k := fieldKey{c.scope(f), r.BaseField}
			v, ok := bindings[k]
			if !ok {
				v = c.baseBinding(f, r.BaseField)
				bindings[k] = v
			}
			field, r.BaseKey = v.field, v.key
		}
		prefix := r.origin
		if r.BaseKey != "" {
			_, value := c.lookup(f, field, r.BaseKey)
			prefix = httpBase(value)
			if prefix == "" {
				prefix = "${" + r.BaseKey + "}"
			}
		} else if r.BaseField != "" {
			prefix = "${" + r.BaseField + "}"
		} else if prefix == "" {
			prefix = r.Host
		}
		r.Address = prefix + r.Key
		if r.Address == "" {
			r.Address = "运行时地址未确定"
		}
	}
}

func (g *CallGraph) collectAddresses() {
	seen := map[[2]string]int{}
	for _, v := range g.Flow.Nodes {
		r := v.Resource
		if r == nil || r.System != "HTTP" {
			continue
		}
		key := [2]string{r.Operation, r.Address}
		if i, ok := seen[key]; ok {
			g.HTTPAddresses[i].Count++
			continue
		}
		seen[key] = len(g.HTTPAddresses)
		g.HTTPAddresses = append(g.HTTPAddresses, HTTPAddress{r.Operation, r.Address, 1})
	}
}
