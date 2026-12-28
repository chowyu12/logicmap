package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/chowyu12/logicmap/internal/analysis"
)

func TestApolloHTML(t *testing.T) {
	var b bytes.Buffer
	if err := writeApolloHTML(&b, analysis.CallerReport{Apollo: &analysis.ApolloTarget{Key: "</script><script>evil()"}}); err != nil {
		t.Fatal(err)
	}
	s := b.String()
	if strings.Contains(s, "<script>evil") || !strings.Contains(s, `\u003c/script\u003e`) || !strings.Contains(s, "function mountApollo(") {
		t.Fatal("invalid or unsafe HTML")
	}
	for _, args := range [][]string{{"-flow-html", "-rpc", "Data.Read"}, {"-flow-html", "-apollo", "routing.*", "-json"}} {
		if err := callers(args, io.Discard); err == nil || !strings.Contains(err.Error(), "-flow-html") {
			t.Fatalf("expected flag error for %v, got %v", args, err)
		}
	}
}
