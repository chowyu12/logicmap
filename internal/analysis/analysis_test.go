package analysis

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBranches(t *testing.T) {
	f, err := parse("x.go", []byte(`package x
func (s *Service) Run(){
 if v:=read(); v>0 {
   if v>2 { return }
   emit()
 } else { emit() }
 finish()
}`), "Run")
	if err != nil {
		t.Fatal(err)
	}
	g := f.Functions[0]
	if g.Name != "(*Service).Run" || g.Nodes[g.Entry].Text != "v:=read()" {
		t.Fatal(g)
	}
	follow := func(yes map[string]bool) string {
		id := g.Entry
		path := ""
		for range len(g.Nodes) {
			n := g.Nodes[id]
			path += n.Text + ";"
			if n.Kind == "exit" {
				return path
			}
			for _, edge := range g.Edges {
				if edge.From == id && (edge.Label == "" || (edge.Label == "是") == yes[n.Text]) {
					id = edge.To
					break
				}
			}
		}
		t.Fatal("no exit")
		return ""
	}
	if got := follow(map[string]bool{"v>0": true, "v>2": true}); got != "v:=read();v>0;v>2;return;结束;" {
		t.Fatal(got)
	}
	if got := follow(nil); got != "v:=read();v>0;emit();finish();结束;" {
		t.Fatal(got)
	}
	if got := follow(map[string]bool{"v>0": true}); got != "v:=read();v>0;v>2;emit();finish();结束;" {
		t.Fatal(got)
	}
}
func TestScan(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{"valid.go": "package p;func F(){for{}}", "bad.go": "invalid", "skip_test.go": "invalid", "vendor/unused.go": "invalid"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := Scan(root, "")
	if err != nil || len(r.Files) != 1 || len(r.Warnings) != 1 {
		t.Fatal(r, err)
	}
	g := r.Files[0].Functions[0]
	if g.Nodes[g.Entry].Kind != "opaque" {
		t.Fatal(g)
	}
}
