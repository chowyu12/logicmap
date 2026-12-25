package analysis

import (
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

var (
	apiType   = regexp.MustCompile(`^(?:type\s+)?([A-Za-z_]\w*)\s*\{`)
	apiRoute  = regexp.MustCompile(`(?i)^([a-z]+)\s+(/[^\s(]*)(?:\s*\(([^)]*)\))?(?:\s+returns\s*\(([^)]*)\))?`)
	apiOption = regexp.MustCompile(`\b(prefix|group)\s*:\s*([^\s,)]+)`)
)

// Read declaration metadata only. Imports are never followed outside the workspace.
func (idx *apiIndex) contract(root, repo int, rel, module string, b []byte) {
	var prefix, group, doc, handler, typ string
	var server, service bool
	for i, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		if typ != "" {
			if strings.HasPrefix(line, "}") {
				typ = ""
				continue
			}
			code, comment, _ := strings.Cut(line, "//")
			fields := strings.Fields(code)
			if len(fields) < 2 {
				continue
			}
			name := fields[0]
			var def string
			if _, tag, ok := strings.Cut(code, "`"); ok {
				tags := reflect.StructTag(strings.SplitN(tag, "`", 2)[0])
				for _, key := range []string{"json", "form", "path", "header"} {
					if v := strings.Split(tags.Get(key), ",")[0]; v != "" {
						name = v
						for _, opt := range strings.Split(tags.Get(key), ",")[1:] {
							if value, ok := strings.CutPrefix(opt, "default="); ok {
								def = value
							}
						}
						break
					}
				}
			}
			if name != "-" {
				key := contractType{repo, module, typ}
				idx.schemas[key] = append(idx.schemas[key], APIField{name, fields[1], strings.TrimSpace(comment), def})
			}
			continue
		}
		if strings.HasPrefix(line, "@server") {
			server = true
			prefix = ""
			group = ""
		}
		if server {
			for _, m := range apiOption.FindAllStringSubmatch(line, -1) {
				val := strings.Trim(m[2], "\"")
				if m[1] == "prefix" {
					prefix = val
				} else {
					group = val
				}
			}
			if strings.Contains(line, ")") {
				server = false
			}
			continue
		}
		if strings.HasPrefix(line, "service ") {
			service = true
			continue
		}
		if !service {
			if m := apiType.FindStringSubmatch(line); m != nil && !strings.Contains(line, "}") {
				typ = m[1]
			}
			continue
		}
		if line == "}" {
			service = false
			prefix = ""
			group = ""
			doc = ""
			handler = ""
			continue
		}
		if strings.HasPrefix(line, "@doc") {
			doc = strings.TrimSpace(strings.TrimPrefix(line, "@doc"))
			if val, err := strconv.Unquote(doc); err == nil {
				doc = val
			}
			continue
		}
		if strings.HasPrefix(line, "@handler ") {
			handler = strings.TrimSpace(strings.TrimPrefix(line, "@handler"))
			continue
		}
		if m := apiRoute.FindStringSubmatch(line); m != nil && verb(strings.ToUpper(m[1])) {
			a := API{Repo: repo, Method: strings.ToUpper(m[1]), Path: joinURL(prefix, m[2]), Handler: handler, Group: group, Description: doc, Request: strings.TrimSpace(m[3]), Response: strings.TrimSpace(m[4]), Definition: &Location{root, repo, rel, handler, i + 1}}
			idx.definitions = append(idx.definitions, route{API: a, module: module})
			doc = ""
			handler = ""
		}
	}
}
