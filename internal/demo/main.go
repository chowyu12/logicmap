package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
)

type Step struct {
	Name      string
	Line, End int
	Neg       bool
	Branch    []Step
}
type Snapshot struct {
	Source []string
	Flows  map[string][]Step
}

func analyze(path string) Snapshot {
	src, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, path, src, 0)
	if err != nil {
		panic(err)
	}
	snap := Snapshot{strings.Split(string(src), "\n"), map[string][]Step{}}
	var walk func(*ast.BlockStmt) []Step
	walk = func(b *ast.BlockStmt) []Step {
		var out []Step
		for _, stmt := range b.List {
			n := Step{Line: fs.Position(stmt.Pos()).Line, End: fs.Position(stmt.End()).Line}
			switch v := stmt.(type) {
			case *ast.IfStmt:
				if v.Else != nil || v.Init != nil {
					panic("unsupported if")
				}
				cond := v.Cond
				if u, ok := cond.(*ast.UnaryExpr); ok && u.Op == token.NOT {
					n.Neg = true
					cond = u.X
				}
				n.Name = cond.(*ast.CallExpr).Fun.(*ast.SelectorExpr).Sel.Name
				n.Branch = walk(v.Body)
			case *ast.ExprStmt:
				n.Name = v.X.(*ast.CallExpr).Fun.(*ast.SelectorExpr).Sel.Name
			case *ast.ReturnStmt:
				n.Name, err = strconv.Unquote(v.Results[0].(*ast.BasicLit).Value)
				if err != nil {
					panic(err)
				}
			default:
				panic("unsupported statement")
			}
			out = append(out, n)
		}
		return out
	}
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			snap.Flows[fn.Name.Name] = walk(fn.Body)
		}
	}
	return snap
}
func main() {
	data, err := json.Marshal([]Snapshot{analyze("sample/order.go"), analyze("sample/order.go.base")})
	if err != nil {
		panic(err)
	}
	if err = os.WriteFile("data.json", data, 0644); err != nil {
		panic(err)
	}
}
