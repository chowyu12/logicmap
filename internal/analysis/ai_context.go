package analysis

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/mod/module"
)

// Only this projection goes to a model, never the workspace or live configuration.
type AIEvidence struct {
	ID               int
	Site, Kind, Text string
}
type AIContext struct {
	local    *sqlLocal
	Target   string
	Evidence []AIEvidence
	Partial  bool
}
type selection struct {
	AIContext
	roots []string
	left  int
	seen  map[string]bool
}

func selectContext(paths, names []string, target string) (*selection, error) {
	roots, err := Roots(paths)
	if err != nil {
		return nil, err
	}
	if len(names) < len(roots) {
		return nil, fmt.Errorf("根目录发生变化，请重新分析")
	}
	for _, label := range names[len(roots):] {
		pkg, v, _ := strings.Cut(strings.TrimPrefix(label, "Go 缓存 · "), "@")
		p, e := module.EscapePath(pkg)
		ver, ev := module.EscapeVersion(v)
		dir := ""
		if e == nil && ev == nil && module.Check(pkg, v) == nil {
			dir = filepath.Join(moduleCache(), p+"@"+ver)
		}
		roots = append(roots, dir)
	}
	return &selection{AIContext: AIContext{Target: RedactAI(target)}, roots: roots, left: 24000, seen: map[string]bool{}}, nil
}

var sensitiveAI = regexp.MustCompile("(?i)(password|passwd|pwd|secret|api[_-]?key|private[_-]?key|access[_-]?key|token|authorization|cookie|credential|dsn|密码|密钥|令牌).{0,12}(?:[:=：]|设为|设置为|等于|「|为).*|bearer +[^ ]+|sk-[[:alnum:]_-]{12,}|[[:alpha:]]+://[^ /]+|-----BEGIN [^-]+-----[\\s\\S]*?-----END [^-]+-----")

func RedactAI(s string) string { return sensitiveAI.ReplaceAllString(s, "[已隐藏]") }
func clipAI(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
func (s *selection) add(n Location, kind, text string) {
	site := fmt.Sprintf("[%d] %s:%d %s", n.Root, n.Path, n.Line, n.Name)
	key := site + kind + text
	if s.seen[key] || text == "" {
		return
	}
	s.seen[key] = true
	text = RedactAI(text)
	if s.left < len(site)+120 || len(s.Evidence) >= 150 {
		s.Partial = true
		return
	}
	if len(text) > s.left-len(site) {
		s.Partial = true
		text = clipAI(text, s.left-len(site))
	}
	s.left -= len(text) + len(site)
	s.Evidence = append(s.Evidence, AIEvidence{len(s.Evidence) + 1, RedactAI(site), kind, text})
}
func (s *selection) dir(n Location) string {
	if n.Root < 0 || n.Root >= len(s.roots) {
		return ""
	}
	return s.roots[n.Root]
}

// Mask comments and non-query string constants before selecting source lines.
func scrubSource(data []byte) string {
	fs := token.NewFileSet()
	f := fs.AddFile("", -1, len(data))
	var sc scanner.Scanner
	sc.Init(f, data, nil, scanner.ScanComments)
	var buf strings.Builder
	off := 0
	for {
		p, k, v := sc.Scan()
		if k == token.EOF {
			break
		}
		if k != token.COMMENT && k != token.STRING {
			continue
		}
		a := f.Offset(p)
		b := a + len(v)
		if k == token.STRING && sqlLiteral.MatchString(v) && !sensitiveAI.MatchString(v) {
			continue
		}
		buf.Write(data[off:a])
		if k == token.STRING {
			buf.WriteString("\"…\"")
		}
		buf.WriteString(strings.Repeat("\n", strings.Count(v, "\n")))
		off = b
	}
	buf.Write(data[off:])
	return RedactAI(buf.String())
}

var sqlLiteral = regexp.MustCompile("(?i)\\b(select|from|where|join|group by|order by|limit|offset|and|or|insert into|update|delete from)\\b")

func (s *selection) source(n Location, focus, limit int) {
	dir := s.dir(n)
	if dir == "" || s.left < 150 || !filepath.IsLocal(n.Path) || filepath.Ext(n.Path) != ".go" {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	data, err := root.ReadFile(n.Path)
	if err != nil {
		return
	}
	data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, n.Path, data, parser.SkipObjectResolution)
	if err != nil {
		return
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fs.Position(fn.Pos()).Line != n.Line {
			continue
		}
		start, end := fs.Position(fn.Pos()), fs.Position(fn.End())
		lines := strings.Split(scrubSource(data[start.Offset:end.Offset]), "\n")
		lo, hi := 0, len(lines)
		if hi > limit {
			lo = max(0, min(hi-limit, focus-start.Line-limit*2/3))
			hi = lo + limit
			s.Partial = true
		}
		n.Line += lo
		s.add(n, "源码", clipAI(strings.Join(lines[lo:hi], "\n"), 3500))
		return
	}
}
func (s *selection) query(n Location, q *DatabaseQuery) {
	if q == nil {
		return
	}
	s.add(n, "数据操作", strings.TrimSpace(q.Operation+" "+strings.Join(q.Tables, ",")+" "+strings.Join(q.Writes, ",")))
	if len(q.Filters) > 0 {
		s.add(n, "筛选候选", clipAI(strings.Join(q.Filters, "；"), 3000))
	}
	if q.SQL != "" {
		s.add(n, "SQL 模板", q.SQL)
	} else if len(q.Columns) > 0 {
		s.add(n, "字段", strings.Join(q.Columns, ","))
	}
}
func SQLContext(paths []string, g CallerReport, index int) (AIContext, error) {
	if index < 1 || index > len(g.Matches) {
		return AIContext{}, fmt.Errorf("请选择 1 至 %d 之间的反查路径", len(g.Matches))
	}
	p := g.Matches[index-1]
	if p.Query == nil || len(p.Nodes) < 2 {
		return AIContext{}, fmt.Errorf("当前路径没有 SQL 证据")
	}
	s, e := selectContext(paths, g.Roots, p.Method+" "+p.Path)
	if e != nil {
		return AIContext{}, e
	}
	for i, n := range p.Nodes {
		if i >= len(p.Edges) || i+1 >= len(p.Nodes) {
			break
		}
		edge := p.Edges[i]
		n.Line = edge.Line
		s.add(n, "调用", fmt.Sprintf("→ %s %s 候选=%t", p.Nodes[i+1].Name, edge.RPC, edge.Candidate))
	}
	last := len(p.Nodes) - 2
	n := p.Nodes[last]
	n.Line = p.Edges[last].Line
	s.query(n, p.Query)
	s.local = sqlLocalContext(s, g, index-1)
	for i := last; i >= max(0, last-2); i-- {
		s.source(p.Nodes[i], p.Edges[i].Line, 65)
	}
	for _, loc := range p.Query.Evidence {
		s.add(loc, "构造位置", loc.Name)
		s.source(loc, loc.Line, 28)
	}
	return s.AIContext, nil
}
func TraceContext(paths []string, g CallGraph, mode, question string) (AIContext, error) {
	if g.API == nil || len(g.Nodes) == 0 {
		return AIContext{}, fmt.Errorf("无可用 API 入口")
	}
	s, err := selectContext(paths, g.Roots, g.API.Method+" "+g.API.Path)
	if err != nil {
		return AIContext{}, err
	}
	s.Partial = g.Truncated
	s.add(g.Nodes[0], "入口", g.API.Handler+" "+g.API.Request+" → "+g.API.Response)
	if mode == "impact" {
		if err = s.changes(g); err != nil {
			return AIContext{}, err
		}
	}
	if mode == "ask" {
		s.searchQuestion(g, question)
	}
	if mode == "gaps" || mode == "ask" {
		var selected []Gap
		gaps := slices.Clone(g.Gaps)
		priority := func(gap Gap) int {
			if strings.Contains(gap.Name, ".") || strings.Contains(gap.Reason, "工作区外") {
				return 0
			}
			if strings.Contains(strings.ToLower(question), strings.ToLower(gap.Name)) {
				return 1
			}
			return 2
		}
		slices.SortStableFunc(gaps, func(a, b Gap) int { return priority(a) - priority(b) })
		count := 0
		for _, gap := range gaps {
			n := g.Nodes[gap.From]
			line := n
			n.Line = gap.Line
			if strings.HasSuffix(n.Path, ".pb.go") {
				continue
			}
			s.add(n, "未解析", gap.Name+" "+gap.Reason)
			selected = append(selected, gap)
			if count < 5 {
				s.source(line, gap.Line, 7)
			}
			count++
			if count >= 32 {
				s.Partial = true
				break
			}
		}
		if mode == "gaps" {
			s.gapCandidates(paths, g, selected)
		}
		if mode == "gaps" && count == 0 {
			s.add(g.Nodes[0], "范围", "未发现非生成代码缺口")
		}
	}
	if service := g.ServiceFlow; service != nil {
		tasks := make(map[int][]string)
		for _, edge := range service.Edges {
			if edge.Task != "" {
				tasks[edge.From] = append(tasks[edge.From], edge.Task)
			}
		}
		for _, v := range service.Nodes {
			if v.Function < 0 || v.Function >= len(g.Nodes) || len(tasks[v.ID]) == 0 && v.Kind != "汇合" {
				continue
			}
			n := g.Nodes[v.Function]
			n.Line = v.Line
			s.add(n, "并发与等待", v.Text+" "+strings.Join(tasks[v.ID], "；"))
		}
	}
	for _, e := range g.Edges {
		if e.RPC == "" {
			continue
		}
		n := g.Nodes[e.From]
		n.Line = e.Line
		dest := "实现未找到"
		if e.To >= 0 {
			dest = g.Nodes[e.To].Name
		}
		s.add(n, "gRPC", fmt.Sprintf("%s → %s 候选=%t", e.RPC, dest, e.Candidate))
	}
	if g.Flow != nil {
		for _, v := range g.Flow.Nodes {
			if v.Function < 0 || v.Function >= len(g.Nodes) {
				continue
			}
			n := g.Nodes[v.Function]
			n.Line = v.Line
			if v.Database != nil {
				s.add(n, "数据库", v.Database.Operation+" "+strings.Join(v.Database.Tables, ",")+" "+clipAI(strings.Join(v.Database.Filters, "；"), 350))
			}
			if r := v.Resource; r != nil {
				s.add(n, "依赖", r.System+" "+r.Operation+" "+r.Key)
			}
		}
	}
	if g.Flow != nil {
		g.StageFlow = g.Flow.CoreFlow().StageFlow(g.API)
	}
	if g.StageFlow != nil {
		for _, v := range g.StageFlow.Nodes {
			if v.Function < 0 || v.Function >= len(g.Nodes) {
				continue
			}
			n := g.Nodes[v.Function]
			n.Line = v.Line
			if s.left < 6500 {
				s.Partial = true
				break
			}
			s.add(n, "阶段", v.Text)
		}
	}
	for i, n := range g.Nodes {
		if i == 0 || strings.HasSuffix(n.Path, ".pb.go") {
			continue
		}
		if mode == "ask" && len(n.Name) > 3 && strings.Contains(strings.ToLower(question), strings.ToLower(n.Name)) {
			s.source(n, n.Line, 55)
		}
	}
	for _, edge := range g.Edges {
		if edge.To < 0 || edge.RPC == "" && (!edge.Candidate || mode != "gaps") {
			continue
		}
		n := g.Nodes[edge.From]
		n.Line = edge.Line
		if s.left < 4800 {
			s.Partial = true
			break
		}
		s.add(n, "路径", fmt.Sprintf("%s → %s 候选=%t", n.Name, g.Nodes[edge.To].Name, edge.Candidate))
	}
	s.source(g.Nodes[0], g.Nodes[0].Line, 35)
	for i, n := range g.Nodes {
		if i == 0 || strings.HasSuffix(n.Path, ".pb.go") || strings.HasPrefix(n.Name, "New") {
			continue
		}
		if n.Repo == g.Nodes[0].Repo {
			s.source(n, n.Line, 48)
		}
		if s.left < 180 {
			break
		}
	}
	return s.AIContext, nil
}

var hunk = regexp.MustCompile(`(?m)^@@ -([0-9]+)(?:,([0-9]+))? [+]([0-9]+)(?:,([0-9]+))? @@`)

func (s *selection) changes(g CallGraph) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	seen := map[int]bool{}
	checked := 0
	for _, loc := range g.Nodes {
		if loc.Repo < 0 || seen[loc.Repo] {
			continue
		}
		seen[loc.Repo] = true
		repo := g.Repositories[loc.Repo]
		if !repo.Git || repo.Cached {
			continue
		}
		dir := filepath.Join(s.dir(loc), repo.Path)
		diff := func(args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames"}, args...)...)
			return cmd.Output()
		}
		names, err := diff("--name-only", "-z", "HEAD", "--")
		if err != nil {
			s.Partial = true
			continue
		}
		checked++
		for _, name := range strings.Split(string(names), "\x00") {
			if !strings.HasSuffix(name, ".go") {
				continue
			}
			var nodes []Location
			for _, n := range g.Nodes {
				if n.Repo == loc.Repo && n.Path == filepath.ToSlash(filepath.Join(repo.Path, name)) {
					nodes = append(nodes, n)
				}
			}
			if len(nodes) == 0 {
				continue
			}
			slices.SortFunc(nodes, func(a, b Location) int { return a.Line - b.Line })
			patch, err := diff("-U0", "HEAD", "--", name)
			if err != nil {
				s.Partial = true
				continue
			}
			now, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				s.Partial = true
				continue
			}
			old, _ := exec.CommandContext(ctx, "git", "-C", dir, "show", "--no-textconv", "HEAD:"+name).Output()
			current, before := maskedLines(now), maskedLines(old)
			ranges := map[int]int{}
			fs := token.NewFileSet()
			if tree, e := parser.ParseFile(fs, name, now, parser.SkipObjectResolution); e == nil {
				for _, decl := range tree.Decls {
					if fn, ok := decl.(*ast.FuncDecl); ok {
						ranges[fs.Position(fn.Pos()).Line] = fs.Position(fn.End()).Line
					}
				}
			}
			for _, m := range hunk.FindAllSubmatch(patch, -1) {
				value := func(i int) int {
					if len(m[i]) == 0 {
						return 1
					}
					v, _ := strconv.Atoi(string(m[i]))
					return v
				}
				line, size := value(3), value(4)
				for _, n := range nodes {
					if line > ranges[n.Line] || line+max(size, 1)-1 < n.Line {
						continue
					}
					site := n
					site.Line = line
					s.add(site, "Git", "HEAD 删除行："+chunk(before, value(1), value(2))+"\n工作区新增行："+chunk(current, line, size))
					s.route(g, slices.Index(g.Nodes, n))
					s.source(n, line, 18)
				}
			}
		}
	}
	if checked == 0 {
		return fmt.Errorf("当前调用链没有可对比 HEAD 的本地 Git 仓库")
	}
	if len(s.Evidence) == 1 {
		return fmt.Errorf("已检查 %d 个仓库，当前 API 可达的 Go 函数内没有检测到已跟踪变更", checked)
	}
	return nil
}

// Follow actual graph edges back to the entry; names alone never create edges.
func (s *selection) route(g CallGraph, target int) {
	prev := map[int]CallEdge{}
	for _, e := range g.Edges {
		if _, ok := prev[e.To]; !ok && e.To > 0 {
			prev[e.To] = e
		}
	}
	var links []string
	for len(links) < len(g.Nodes) && target != 0 {
		edge, ok := prev[target]
		if !ok {
			return
		}
		links = append(links, fmt.Sprintf("%s L%d → %s %s 候选=%t", g.Nodes[edge.From].Name, edge.Line, g.Nodes[target].Name, edge.RPC, edge.Candidate))
		target = edge.From
	}
	slices.Reverse(links)
	s.add(g.Nodes[0], "可达路径", strings.Join(links, "\n"))
}
func (s *selection) searchQuestion(g CallGraph, question string) {
	lower := strings.ToLower(question)
	matches := func(text string) bool {
		for _, term := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') }) {
			if len(term) >= 4 && strings.Contains(lower, term) {
				return true
			}
		}
		return false
	}
	if g.Flow != nil {
		for _, v := range g.Flow.Nodes {
			if v.Function < 0 || v.Function >= len(g.Nodes) {
				continue
			}
			if v.Database != nil && matches(strings.Join(v.Database.Tables, ",")+" "+strings.Join(v.Database.Columns, ",")) {
				n := g.Nodes[v.Function]
				s.route(g, v.Function)
				s.query(n, v.Database)
				s.source(n, v.Line, 35)
			}
			if r := v.Resource; r != nil && matches(r.Key+" "+r.System+" "+r.Operation) {
				s.route(g, v.Function)
				s.source(g.Nodes[v.Function], v.Line, 20)
			}
			if s.left < 15000 {
				break
			}
		}
	}
	for i, n := range g.Nodes {
		if s.left < 14000 {
			break
		}
		if matches(n.Name) && !strings.HasSuffix(n.Path, ".pb.go") {
			s.route(g, i)
			s.source(n, n.Line, 40)
		}
	}
}
func shortSymbol(name string) string { return name[strings.LastIndex(name, ".")+1:] }
func (s *selection) gapCandidates(paths []string, g CallGraph, gaps []Gap) {
	if len(gaps) == 0 {
		return
	}
	ws, err := Index(paths)
	if err != nil {
		s.Partial = true
		return
	}
	wanted := map[string]bool{}
	candidates := map[string][]Location{}
	for _, gap := range gaps {
		wanted[shortSymbol(gap.Name)] = true
	}
	for _, f := range ws.Files {
		if f.Generated {
			continue
		}
		for _, sym := range f.Symbols {
			key := shortSymbol(sym.Name)
			if !wanted[key] || len(candidates[key]) >= 4 {
				continue
			}
			candidates[key] = append(candidates[key], Location{ws.Repositories[f.Repo].Root, f.Repo, f.Path, sym.Name, sym.Line})
		}
	}
	for _, gap := range gaps {
		locs := candidates[shortSymbol(gap.Name)]
		if len(locs) > 3 || len(locs) == 0 {
			continue
		}
		for _, loc := range locs {
			if s.left < 12500 {
				s.Partial = true
				return
			}
			s.add(loc, "待核实的同名实现", fmt.Sprintf("%s:%d %s 仅名称匹配，须核对类型和入参", g.Nodes[gap.From].Path, gap.Line, gap.Name))
			s.source(loc, loc.Line, 8)
		}
	}
}
func maskedLines(data []byte) []string {
	return strings.Split(scrubSource([]byte(strings.ReplaceAll(string(data), "\r\n", "\n"))), "\n")
}
func chunk(lines []string, start, count int) string {
	if start < 1 || start > len(lines) || count == 0 {
		return ""
	}
	return clipAI(strings.Join(lines[start-1:min(start-1+count, len(lines))], "\n"), 800)
}

// Check only literal relation names. SQL fragments and value semantics remain
// model suggestions, even if all visible names are supported by static analysis.
func (c AIContext) SQLWarning(text string) string {
	if text == "" {
		return ""
	}
	q := shapeSQL(text)
	if q == nil {
		return "SQL 片段未识别出可独立核对的表名"
	}
	var tables []string
	for _, ev := range c.Evidence {
		if ev.Kind != "数据操作" {
			continue
		}
		parts := strings.Fields(ev.Text)
		if len(parts) > 0 {
			tables = append(tables, strings.Split(parts[len(parts)-1], ",")...)
		}
	}
	for _, t := range q.Tables {
		if !slices.Contains(tables, t) {
			return "模型提及静态表组以外的表，请核实 " + t
		}
	}
	return ""
}
