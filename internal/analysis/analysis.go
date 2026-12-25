// Package analysis builds a per-function statement graph without loading or executing a module.
package analysis

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"

	"path/filepath"
	"strings"
)

type Report struct {
	Version  int
	Project  string
	Files    []File
	Warnings []string
}
type File struct {
	Path, Package string
	Source        []string
	Functions     []Function
}
type Function struct {
	Name             string
	Line, End, Entry int
	Nodes            []Node
	Edges            []Edge
}
type Node struct {
	Kind, Text string
	Line, End  int
}
type Edge struct {
	From, To int
	Label    string
}

func Scan(path, filter string) (Report, error) { return ScanMany([]string{path}, filter) }

func ScanMany(paths []string, filter string) (Report, error) {
	roots, err := Roots(paths)
	if err != nil {
		return Report{}, err
	}
	report := Report{Version: 1, Project: filepath.Base(roots[0])}
	if len(roots) > 1 {
		report.Project = fmt.Sprintf("%d 个目录", len(roots))
	}
	warn := func(msg string) { report.Warnings = append(report.Warnings, msg) }
	for i, root := range roots {
		err := walk(root, nil, func(p string, src []byte) error {
			rel := relative(root, p)
			if rel == "." {
				rel = filepath.Base(root)
			}
			if len(roots) > 1 {
				rel = fmt.Sprintf("%d-%s/%s", i+1, filepath.Base(root), rel)
			}
			file, err := parse(rel, src, filter)
			if err != nil {
				warn(err.Error())
				return nil
			}
			if len(file.Functions) > 0 {
				report.Files = append(report.Files, file)
			}
			return nil
		}, warn)
		if err != nil {
			return report, err
		}
	}
	if len(report.Files) == 0 {
		if len(report.Warnings) > 0 {
			return report, fmt.Errorf("无法解析 Go 源码: %s", report.Warnings[0])
		}
		return report, fmt.Errorf("未找到匹配的 Go 函数")
	}
	return report, nil
}

func parse(path string, src []byte, filter string) (File, error) {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, path, src, parser.SkipObjectResolution)
	if err != nil {
		return File{}, err
	}
	file := File{Path: path, Package: f.Name.Name, Source: strings.Split(string(src), "\n")}
	pos := func(p token.Pos) token.Position { return set.PositionFor(p, false) }
	text := func(n ast.Node) string { return string(src[pos(n.Pos()).Offset:pos(n.End()).Offset]) }
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		name := functionName(fn, text)
		if filter != "" && filter != name && filter != fn.Name.Name {
			continue
		}
		g := Function{Name: name, Line: pos(fn.Pos()).Line, End: pos(fn.End()).Line}
		add := func(kind, label string, n ast.Node) int {
			g.Nodes = append(g.Nodes, Node{kind, label, pos(n.Pos()).Line, pos(n.End()).Line})
			return len(g.Nodes) - 1
		}
		exit := add("exit", "结束", fn.Body)
		g.Nodes[exit].Line = g.End
		link := func(a, b int, label string) { g.Edges = append(g.Edges, Edge{a, b, label}) }
		// Build backwards so both arms share their continuation.
		var block func([]ast.Stmt, int) int
		block = func(list []ast.Stmt, next int) int {
			for i := len(list) - 1; i >= 0; i-- {
				stmt := list[i]
				switch s := stmt.(type) {
				case *ast.BlockStmt:
					next = block(s.List, next)
				case *ast.IfStmt:
					id := add("if", text(s.Cond), s.Cond)
					link(id, block(s.Body.List, next), "是")
					other := next
					if s.Else != nil {
						other = block([]ast.Stmt{s.Else}, next)
					}
					link(id, other, "否")
					next = id
					if s.Init != nil {
						next = block([]ast.Stmt{s.Init}, next)
					}
				default:
					kind, label := "statement", text(stmt)
					switch stmt.(type) {
					case *ast.ReturnStmt:
						kind = "return"
						next = exit
					case *ast.ExprStmt:
						kind = "call"
					case *ast.AssignStmt:
						kind = "assign"
					case *ast.DeferStmt:
						kind = "defer"
					case *ast.GoStmt:
						kind = "go"
					case *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.BranchStmt, *ast.LabeledStmt:
						kind = "opaque"
						label = strings.SplitN(label, "\n", 2)[0] + " …"
					}
					id := add(kind, label, stmt)
					link(id, next, "")
					next = id
				}
			}
			return next
		}
		g.Entry = block(fn.Body.List, exit)
		file.Functions = append(file.Functions, g)
	}
	return file, nil
}
