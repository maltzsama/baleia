//go:build sqee2e

package sqe_test

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	namespace = "baleia-sqe-e2e"
	// The counter of the scan tasks a worker has finished.
	fragments = "sqe_worker_fragments_executed_total"
)

// The pods of the workers, as sqe-workers.yaml names them. The last one is lost:
// a StatefulSet scaled down takes that one first.
var workerPods = []string{"sqe-worker-0", "sqe-worker-1"}

// The rows of e2e.big, 1 to bigRows, written a file at a time. It is big enough
// to keep both workers, on their CPU limit, busy for over ten seconds.
const (
	bigRows = 100_000_000
	bigFile = 25_000_000
)

// bigSQL reads every row: a row lost or read twice changes its answer.
const bigSQL = "SELECT count(*) AS c, sum(n) AS s FROM big"

var bigAnswer = fmt.Sprintf("%d %d", bigRows, bigRows*(bigRows+1)/2)

// lossLimit is how long a query that lost a worker may take to end. The
// coordinator notices a silent worker by its HTTP/2 keepalive, 30s and 10s
// more, and the other worker may then read the whole table alone, about 30s.
// Twice that sum leaves room for a slow runner.
const lossLimit = 140 * time.Second

// kubectl runs kubectl on the namespace of the suite.
func kubectl(t *testing.T, args ...string) []byte {
	t.Helper()
	args = append([]string{"--context", env(t, "SQE_E2E_KUBE_CONTEXT"), "-n", namespace}, args...)
	// A cleanup scales the workers back after the test's context ends.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "kubectl", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("kubectl %v: %v: %s", args, err, out)
	}
	return out
}

// workerFragments reads the counter of one worker through the API server, which
// still works once the pod has been replaced.
func workerFragments(t *testing.T, pod string) float64 {
	t.Helper()
	body := kubectl(t, "get", "--raw", "/api/v1/namespaces/"+namespace+"/pods/"+pod+":9090/proxy/metrics")
	v, err := strconv.ParseFloat(series(t, body, fragments), 64)
	if err != nil {
		t.Fatalf("%s of %s: %v", fragments, pod, err)
	}
	return v
}

func allFragments(t *testing.T) []float64 {
	t.Helper()
	var all []float64
	for _, pod := range workerPods {
		all = append(all, workerFragments(t, pod))
	}
	return all
}

// failedFragments counts the scan tasks that SQE has seen fail, of every kind.
func failedFragments(t *testing.T) (total float64) {
	t.Helper()
	const name = "sqe_worker_fragment_failures_total"
	body := kubectl(t, "get", "--raw", "/api/v1/namespaces/"+namespace+"/services/sqe:9090/proxy/metrics")
	for line := range strings.Lines(string(body)) {
		if !strings.HasPrefix(line, name) {
			continue
		}
		fields := strings.Fields(line)
		v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		total += v
	}
	return total
}

// bothWorkers waits until SQE counts two healthy workers. SQE sets the metric
// when it plans a query, so each poll runs one.
func bothWorkers(t *testing.T, s stack, target map[string]string) {
	t.Helper()
	eventually(t, "SQE to have both workers", func() bool {
		s.user.run(s.workspace, "SELECT 1", target)
		return metric(t, "sqe_healthy_workers") == "2"
	})
}

// big fills e2e.big, keeping what an earlier run wrote.
func (s stack) big(t *testing.T, target map[string]string) {
	t.Helper()
	s.user.run(s.workspace, "CREATE TABLE IF NOT EXISTS big (n BIGINT)", target)
	rows := s.user.query(s.workspace, "SELECT count(*) AS c FROM big", target)
	have, ok := rows[0]["c"].(float64)
	if !ok {
		t.Fatalf("the rows of big = %v", rows)
	}
	for from := int(have); from < bigRows; from += bigFile {
		s.user.run(s.workspace, fmt.Sprintf("INSERT INTO big SELECT n FROM generate_series(%d, %d) AS g(n)", from+1, from+bigFile), target)
	}
}

// readsBig runs bigSQL and checks that every row was read once.
func readsBig(t *testing.T, s stack, target map[string]string) {
	t.Helper()
	rows := s.user.query(s.workspace, bigSQL, target)
	if got := answer(rows); got != bigAnswer {
		t.Fatalf("%s = %s, want %s", bigSQL, got, bigAnswer)
	}
}

func answer(rows []map[string]any) string {
	if len(rows) != 1 {
		return fmt.Sprint(rows)
	}
	return fmt.Sprintf("%.0f %.0f", rows[0]["c"], rows[0]["s"])
}

// checkDistributed: SQE has both workers, a scan of e2e.numbers runs on them,
// and each of them reads a part of e2e.big.
func checkDistributed(t *testing.T, s stack, target map[string]string) {
	t.Helper()
	bothWorkers(t, s, target)
	before := allFragments(t)
	sameRows(t, s, target)
	// A worker counts a task after it has sent the last row.
	eventually(t, "a scan of numbers on a worker", func() bool {
		now := allFragments(t)
		return now[0]+now[1] > before[0]+before[1]
	})
	s.big(t, target)
	before = allFragments(t)
	readsBig(t, s, target)
	eventually(t, "a scan of big on both workers", func() bool {
		now := allFragments(t)
		return now[0] > before[0] && now[1] > before[1]
	})
}

// startBig submits bigSQL and waits until both workers have read a part of it
// and it still runs.
func startBig(t *testing.T, s stack, target map[string]string) execution {
	t.Helper()
	before := allFragments(t)
	e := s.user.submit(s.workspace, bigSQL, target)
	eventually(t, "both workers to run "+bigSQL, func() bool {
		now := allFragments(t)
		var state execution
		s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/executions/"+e.ID, nil, &state)
		if state.terminal() {
			t.Fatalf("%s ended %s %s before both workers ran it", bigSQL, state.Status, state.ErrorCode)
		}
		return now[0] > before[0] && now[1] > before[1]
	})
	return e
}

// scanTasks is how many scan tasks the two workers have finished.
func scanTasks(t *testing.T) float64 {
	t.Helper()
	all := allFragments(t)
	return all[0] + all[1]
}

// checkCancelledWorkers cancels a query while both workers run it: SQE ends it,
// and the log says how much of the table the workers went on to read.
func checkCancelledWorkers(t *testing.T, s stack, target map[string]string) {
	t.Helper()
	bothWorkers(t, s, target)
	before := scanTasks(t)
	readsBig(t, s, target)
	// Every task of a full read, once the last one is counted.
	full := settled(t) - before

	cancelled := metric(t, cancelledQueries)
	before = scanTasks(t)
	e := startBig(t, s, target)
	s.user.do(http.MethodPost, "/workspaces/"+s.workspace+"/executions/"+e.ID+"/cancel", nil, nil)
	if state := s.user.ended(s.workspace, e.ID); state.Status != "cancelled" {
		t.Fatalf("the cancelled query on the workers ended %s %s", state.Status, state.ErrorCode)
	}
	eventually(t, "SQE to end the cancelled query", func() bool {
		return metric(t, "sqe_active_queries") == "0" && metric(t, cancelledQueries) != cancelled
	})
	t.Logf("cancel: the workers finished %.0f scan tasks of the %.0f of a full read", settled(t)-before, full)
	readsBig(t, s, target)
}

// settled waits until the workers finish no more scan tasks, for three seconds,
// and returns how many they have finished.
func settled(t *testing.T) float64 {
	t.Helper()
	last, since := scanTasks(t), time.Now()
	eventually(t, "the workers to go quiet", func() bool {
		if now := scanTasks(t); now != last {
			last, since = now, time.Now()
		}
		return time.Since(since) > 3*time.Second
	})
	return last
}

// checkLostWorker deletes a worker in the middle of a query. The query may
// finish, with every row read once, or fail with a code. The next one runs on
// the worker that is left, and the lost one comes back.
func checkLostWorker(t *testing.T, s stack, target map[string]string) {
	t.Helper()
	bothWorkers(t, s, target)
	failed := failedFragments(t)
	e := startBig(t, s, target)

	restore := func() { kubectl(t, "scale", "statefulset/sqe-worker", "--replicas=2") }
	t.Cleanup(restore)
	start := time.Now()
	kubectl(t, "delete", "pod", workerPods[1], "--grace-period=0", "--force")
	// Holds the replacement back, so that one worker is left for what follows.
	kubectl(t, "scale", "statefulset/sqe-worker", "--replicas=1")

	var state execution
	for !state.terminal() {
		if time.Since(start) > lossLimit {
			t.Fatalf("the query that lost a worker was still %s after %s", state.Status, lossLimit)
		}
		s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/executions/"+e.ID, nil, &state)
		time.Sleep(500 * time.Millisecond)
	}
	took := time.Since(start).Round(100 * time.Millisecond)
	// Proof that the loss hit the query, and not after it had read everything.
	if failedFragments(t) == failed {
		t.Errorf("SQE saw no scan task fail: the worker was lost too late to prove anything")
	}
	switch state.Status {
	case "finished":
		got := answer(s.user.rows(s.workspace, e.ID, 1))
		if got != bigAnswer {
			t.Fatalf("WRONG RESULT: the query that lost a worker finished with %s, want %s", got, bigAnswer)
		}
		t.Logf("lost worker: finished with every row, %s after the loss", took)
	case "failed":
		var statements []struct {
			Code    string `json:"error_code"`
			Message string `json:"error_message"`
		}
		s.user.do(http.MethodGet, "/workspaces/"+s.workspace+"/executions/"+e.ID+"/statements", nil, &statements)
		if len(statements) != 1 || statements[0].Code == "" || statements[0].Message == "" {
			t.Fatalf("the query that lost a worker failed without a code or a message: %+v", statements)
		}
		t.Logf("lost worker: failed %s %q, %s after the loss", statements[0].Code, statements[0].Message, took)
	default:
		t.Fatalf("the query that lost a worker ended %s %s", state.Status, state.ErrorCode)
	}

	// One worker is left.
	before := workerFragments(t, workerPods[0])
	readsBig(t, s, target)
	eventually(t, "a scan on the worker that is left", func() bool { return workerFragments(t, workerPods[0]) > before })

	restore()
	kubectl(t, "rollout", "status", "statefulset/sqe-worker", "--timeout=3m")
	checkDistributed(t, s, target)
}
