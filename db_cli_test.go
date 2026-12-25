package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chowyu12/logicmap/internal/analysis"
)

func TestDatabaseOutputs(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(`package shop
 func Setup(r Router){r.GET("/orders",Orders)}
 func Orders(){db.Query("select id, amount from orders where amount > ? order by id desc limit 12",minimum)}
 `), 0600); err != nil {
		t.Fatal(err)
	}
	for _, base := range [][]string{{"trace", "-func", "Orders"}, {"api", "trace", "GET", "/orders"}} {
		for _, mode := range []string{"-db", "-flow", "-flow-html"} {
			var buf bytes.Buffer
			if err := run(append(base, mode, root), &buf); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(buf.String(), "orders") || !strings.Contains(buf.String(), "降序") {
				t.Fatal(buf.String())
			}
			if mode == "-flow-html" && !strings.Contains(buf.String(), "筛选条件") {
				t.Fatal(buf.String())
			}
		}
		var buf bytes.Buffer
		if err := run(append(base, "-db", "-json", root), &buf); err != nil {
			t.Fatal(err)
		}
		var nodes []analysis.FlowNode
		if err := json.Unmarshal(buf.Bytes(), &nodes); err != nil || len(nodes) != 1 || nodes[0].Database == nil {
			t.Fatal(buf.String())
		}
	}
}
