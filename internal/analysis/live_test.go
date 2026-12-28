package analysis

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Exercise command execution without a cluster, a shell or external binaries.
func TestLiveProvider(t *testing.T) {
	if os.Getenv("LOGICMAP_TEST_PROVIDER") != "yes" {
		return
	}
	args := os.Args
	if len(args) < 2 {
		os.Exit(2)
	}
	os.Stdout.WriteString(args[len(args)-1])
	os.Exit(0)
}
func testProvider(t *testing.T, data string) liveQuery {
	t.Helper()
	t.Setenv("LOGICMAP_TEST_PROVIDER", "yes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return liveQuery{Command: []string{exe, "-test.run=^TestLiveProvider$", "--", data}, Rows: "data.rows"}
}
func TestLiveDeployment(t *testing.T) {
	var rows []workload
	q := testProvider(t, `{"data":{"rows":[{"metadata":{"name":"ledger","generation":3},"spec":{"replicas":2,"template":{"spec":{"containers":[{"image":"x/sidecar:2"},{"image":"x/ledger:main-0123abc"}]}}},"status":{"replicas":2,"updatedReplicas":2,"availableReplicas":2,"observedGeneration":3}}]}}`)
	if err := q.read(context.Background(), &rows); err != nil {
		t.Fatal(err)
	}
	s := liveService{Workload: "ledger", Image: "x/ledger", TagPattern: "^main-([a-f0-9]+)$"}
	if rev, err := s.revision(rows); err != nil || rev != "0123abc" {
		t.Fatal(rev, err)
	}
	rows[0].Status.UpdatedReplicas = 1
	if _, err := s.revision(rows); err == nil {
		t.Fatal("mixed rollout")
	}
	rows = nil
	if err := json.Unmarshal([]byte(`[{"name":"ledger","replicas":1,"available_replicas":1,"updated_replicas":1,"images":["x/ledger:main-abc1234"]}]`), &rows); err != nil {
		t.Fatal(err)
	}
	if rev, err := s.revision(rows); err != nil || rev != "abc1234" {
		t.Fatal(rev, err)
	}
}
func TestLiveGateway(t *testing.T) {
	run := liveRun{now: time.Unix(7200, 0), snapshot: &routeSnapshot{}, summary: &LiveSummary{}, profile: liveProfile{Hours: 1, Gateway: testProvider(t, `{"data":{"rows":[{"method":"GET","host":"billing.test","path":"/read","service":"ledger","hits":"{{from}}"}]}}`)}}
	if err := run.gateway([]string{"/read", "/read"}, []string{"billing.test"}); err != nil || run.summary.Paths != 1 || run.snapshot.Routes[0].Hits != 3600 {
		t.Fatal(err)
	}
	if run.gateway([]string{"/other"}, []string{"billing.test"}) == nil || len(run.snapshot.Routes) > 0 {
		t.Fatal("stale route")
	}
	if run.gateway([]string{"/read'--"}, []string{"billing.test"}) == nil {
		t.Fatal("unsafe path")
	}
	if _, err := loadProfile("../workspace"); err == nil {
		t.Fatal("untrusted profile")
	}
	if _, err := Trace(nil, TraceOptions{LiveProfile: "test", HTTPConfig: "snapshot"}); err == nil {
		t.Fatal("mixed data sources")
	}
}

func TestGatewayFallback(t *testing.T) {
	first := testProvider(t, `{"data":{"rows":[{"host":"a.test","path":"/same","method":"GET","service":"orders","hits":2}]}}`)
	second := testProvider(t, `{"data":{"rows":[{"host":"b.test","path":"/same","method":"GET","service":"b.test","hits":3}]}}`)
	second.Name = "secondary"
	second.Hours = 1
	run := liveRun{profile: liveProfile{Gateway: first, GatewayFallback: &second, Hours: 24}, summary: &LiveSummary{}, snapshot: &routeSnapshot{}}
	query := func() error {
		return run.gateway([]string{"/same"}, []string{"a.test", "b.test"}, gatewayRoute{Host: "b.test", Path: "/same", Method: "GET"})
	}
	if err := query(); err != nil || run.summary.Routes != 2 || run.snapshot.Routes[1].Gateway != "secondary" || run.snapshot.Routes[1].Hours != 1 {
		t.Fatal(err, run.summary)
	}
	second.Command = nil
	if err := query(); err != nil || run.summary.Routes != 1 || run.summary.GatewayWarning == "" {
		t.Fatal(err, run.summary)
	}
}
