package analysis

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func TestConfigReloadBeforeRebuild(t *testing.T) {
	for _, tc := range []struct{ read, want string }{
		{`s.Config=ap.Manager.GetConfig("eu")`, "变更刷新"},
		{`s.Other=ap.Manager.GetConfig("eu")`, "刷新风险"},
		{``, "刷新风险"},
		{`s.Config=ap.Manager.GetConfig("other")`, ""},
	} {
		src := &source{set: token.NewFileSet(), imports: map[string]string{"ap": "test.org/infra/utils/v3/config"}}
		file, err := parser.ParseFile(src.set, "loader.go", `package example
 func (s *Store) Watch(){
 changes:=ap.Manager.OnChange()
 for <-changes{
 `+tc.read+`
 s.rebuild()
 }
 }`, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := (&shardRule{namespace: "eu"}).refresh(src, file.Decls[0].(*ast.FuncDecl), "Config", "rebuild")
		if tc.want == "" && got != "" || !strings.HasPrefix(got, tc.want) {
			t.Fatalf("%q: %s", tc.read, got)
		}
	}
}
