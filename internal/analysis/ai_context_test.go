package analysis

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAIEvidence(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{"go.mod": "module shop", "orders.go": `package shop
func routes(r Router){r.GET("/orders",orders)}
func orders(){total:=amount(3);client.FetchQuote(total)}
func amount(n int)int{return n*10}
type Pricing struct{}
func (p Pricing)FetchQuote(price int)int{return price}
func unrelated()int{return 10}
`})
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%s %v", b, e)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=ci@example.test", "-c", "commit.gpgsign=false", "commit", "-qm", "original")
	file := filepath.Join(root, "orders.go")
	b, _ := os.ReadFile(file)
	if e := os.WriteFile(file, []byte(strings.ReplaceAll(string(b), "10", "12")), 0600); e != nil {
		t.Fatal(e)
	}
	paths := []string{root}
	g, err := Trace(paths, TraceOptions{HTTPMethod: "GET", URL: "/orders", Repo: -1, Root: -1, Depth: 32, Logic: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"gaps", "impact", "ask"} {
		c, e := TraceContext(paths, g, mode, "amount")
		if e != nil {
			t.Fatal(e)
		}
		var found bool
		for i, ev := range c.Evidence {
			if ev.ID != i+1 || strings.Contains(ev.Text, "unrelated") {
				t.Fatal(ev)
			}
			if mode == "impact" && ev.Kind == "Git" && strings.Contains(ev.Text, "n*10") && strings.Contains(ev.Text, "n*12") || mode == "gaps" && ev.Kind == "待核实的同名实现" && strings.Contains(ev.Site, "Pricing") || mode == "ask" && ev.Kind == "可达路径" && strings.Contains(ev.Text, "amount") {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s %#v", mode, c)
		}
	}
}
func TestAIMasking(t *testing.T) {
	for _, input := range []string{"密码：private-data", "将password设为「private-data」", "Authorization: Bearer private-data", "apiKey = private-data", "https://private-data@db.example.test"} {
		if strings.Contains(RedactAI(input), "private-data") {
			t.Fatal("sensitive field disclosed")
		}
	}
	if strings.Contains(scrubSource([]byte("func f(){s:=\"private-data\"} // private-data")), "private-data") {
		t.Fatal("literal disclosed")
	}
}
