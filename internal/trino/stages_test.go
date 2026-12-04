package trino

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// The documents follow Trino 484's QueryInfo (StagesInfo, StageInfo, StageStats,
// OperatorStats and TaskStats): durations and sizes are strings, a stage id is
// "<queryId>.<n>", and a stage lists the ids of the stages that feed it. The
// plan and the operator info carry a literal on purpose: it must never come out.
const stagesDocNew = `{
  "queryId": "q1",
  "stages": {
    "outputStageId": "q1.0",
    "stages": [
      {"stageId": "q1.0", "state": "FINISHED",
       "plan": {"root": {"@type": "filter", "predicate": "region = 'secret-eu'"}},
       "subStages": ["q1.1", "q1.2"],
       "stageStats": {"totalTasks": 1, "totalCpuTime": "120.00ms", "totalScheduledTime": "300.00ms", "totalBlockedTime": "0.00ns",
         "peakUserMemoryReservation": "2.00MB", "spilledDataSize": "0B",
         "processedInputPositions": 40, "processedInputDataSize": "1.00kB", "outputPositions": 7, "outputDataSize": "512B",
         "operatorSummaries": []},
       "tasks": [{"stats": {"totalCpuTime": "120.00ms"}}]},
      {"stageId": "q1.1", "state": "FINISHED", "subStages": [],
       "stageStats": {"totalTasks": 3, "totalCpuTime": "9.00s", "totalScheduledTime": "12.00s", "totalBlockedTime": "1.50s",
         "peakUserMemoryReservation": "1.50GB", "spilledDataSize": "2.00GB",
         "processedInputPositions": 3000000, "processedInputDataSize": "300.00MB", "outputPositions": 1000, "outputDataSize": "10.00kB",
         "operatorSummaries": [
           {"operatorType": "TableScanOperator", "planNodeId": "1", "addInputCpu": "1.00s", "getOutputCpu": "2.00s", "finishCpu": "0.00ns",
            "addInputWall": "1.00s", "getOutputWall": "3.00s", "finishWall": "0.00ns", "blockedWall": "0.50s",
            "inputPositions": 3000000, "inputDataSize": "300.00MB", "outputPositions": 3000000, "outputDataSize": "300.00MB",
            "peakUserMemoryReservation": "10.00MB", "spilledDataSize": "0B", "info": {"splits": "secret-table"}},
           {"operatorType": "HashAggregationOperator", "planNodeId": "2", "addInputCpu": "5.00s", "getOutputCpu": "1.00s", "finishCpu": "0.00ns",
            "addInputWall": "5.00s", "getOutputWall": "1.00s", "finishWall": "0.00ns", "blockedWall": "0.00ns",
            "inputPositions": 3000000, "inputDataSize": "300.00MB", "outputPositions": 1000, "outputDataSize": "10.00kB",
            "peakUserMemoryReservation": "1.40GB", "spilledDataSize": "2.00GB"}]},
       "tasks": [{"stats": {"totalCpuTime": "1.00s"}}, {"stats": {"totalCpuTime": "1.00s"}}, {"stats": {"totalCpuTime": "7.00s"}}]},
      {"stageId": "q1.2", "state": "FINISHED", "subStages": [],
       "stageStats": {"totalTasks": 1, "totalCpuTime": "50.00ms"}, "tasks": []}
    ]
  }
}`

// Before Trino 478 the output stage is nested and subStages holds whole stages.
const stagesDocLegacy = `{
  "queryId": "q1",
  "outputStage": {"stageId": "q1.0", "state": "FINISHED",
    "stageStats": {"totalTasks": 1, "totalCpuTime": "10.00ms"},
    "subStages": [{"stageId": "q1.1", "state": "FINISHED", "stageStats": {"totalTasks": 2, "totalCpuTime": "20.00ms"}, "subStages": []}]}
}`

func TestParseStages(t *testing.T) {
	t.Parallel()
	tree, err := ParseStages(strings.NewReader(stagesDocNew))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(tree.Stages); got != 3 || tree.Truncated {
		t.Fatalf("stages = %d truncated=%v", got, tree.Truncated)
	}
	if tree.Stages[0].ID != "q1.0" || tree.Stages[0].ParentID != "" {
		t.Errorf("output stage first: %+v", tree.Stages[0])
	}
	scan := tree.Stages[1]
	if scan.ID != "q1.1" || scan.ParentID != "q1.0" {
		t.Errorf("child stage: %+v", scan)
	}
	if v := scan.CPUMs; v == nil || *v != 9000 {
		t.Errorf("cpu ms = %v", v)
	}
	if v := scan.SpilledBytes; v == nil || *v != 2<<30 {
		t.Errorf("spilled = %v", v)
	}
	if v := scan.InputRows; v == nil || *v != 3_000_000 {
		t.Errorf("input rows = %v", v)
	}
	if scan.Tasks != 3 || scan.TaskCPUMsMin == nil || *scan.TaskCPUMsMin != 1000 || *scan.TaskCPUMsMax != 7000 {
		t.Errorf("tasks = %d min/max = %v/%v", scan.Tasks, scan.TaskCPUMsMin, scan.TaskCPUMsMax)
	}
	// Operators are sorted by CPU, the aggregation (6s) before the scan (3s), and an
	// operator's CPU is the sum of its three phases.
	if len(scan.Operators) != 2 || scan.Operators[0].Type != "HashAggregationOperator" {
		t.Fatalf("operators: %+v", scan.Operators)
	}
	if v := scan.Operators[0].CPUMs; v == nil || *v != 6000 {
		t.Errorf("aggregation cpu = %v", v)
	}
	// A stage that reported nothing keeps nil, never zero.
	if tree.Stages[2].PeakMemoryBytes != nil || tree.Stages[2].InputRows != nil {
		t.Errorf("unreported values must stay nil: %+v", tree.Stages[2])
	}
}

func TestParseStagesNeverReadsPlansOrOperatorInfo(t *testing.T) {
	t.Parallel()
	tree, err := ParseStages(strings.NewReader(stagesDocNew))
	if err != nil {
		t.Fatal(err)
	}
	dump := strings.ToLower(strings.Join(func() []string {
		var out []string
		for _, s := range tree.Stages {
			out = append(out, s.ID, s.State)
			for _, o := range s.Operators {
				out = append(out, o.Type, o.PlanNodeID)
			}
		}
		return out
	}(), " "))
	for _, leak := range []string{"secret-eu", "secret-table", "region"} {
		if strings.Contains(dump, leak) {
			t.Errorf("%q leaked into the stage tree", leak)
		}
	}
}

func TestParseStagesLegacyShape(t *testing.T) {
	t.Parallel()
	tree, err := ParseStages(strings.NewReader(stagesDocLegacy))
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Stages) != 2 || tree.Stages[1].ParentID != "q1.0" || tree.Stages[1].Tasks != 2 {
		t.Fatalf("legacy stages: %+v", tree.Stages)
	}
}

func TestParseStagesBoundsAreReported(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString(`{"stages":{"outputStageId":"q.0","stages":[`)
	n := MaxStages + 5
	for i := range n {
		if i > 0 {
			b.WriteString(",")
		}
		subs := "[]"
		if i+1 < n {
			subs = `["q.` + itoa(i+1) + `"]`
		}
		b.WriteString(`{"stageId":"q.` + itoa(i) + `","state":"FINISHED","subStages":` + subs + `,"stageStats":{}}`)
	}
	b.WriteString("]}}")
	tree, err := ParseStages(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Stages) != MaxStages || !tree.Truncated {
		t.Errorf("stages=%d truncated=%v", len(tree.Stages), tree.Truncated)
	}

	var ops strings.Builder
	ops.WriteString(`{"stages":{"outputStageId":"q.0","stages":[{"stageId":"q.0","subStages":[],"stageStats":{"operatorSummaries":[`)
	for i := range MaxOperatorsPerStage + 3 {
		if i > 0 {
			ops.WriteString(",")
		}
		ops.WriteString(`{"operatorType":"Op` + itoa(i) + `","getOutputCpu":"` + itoa(i) + `.00ms"}`)
	}
	ops.WriteString("]}}]}}")
	tree, err = ParseStages(strings.NewReader(ops.String()))
	if err != nil {
		t.Fatal(err)
	}
	st := tree.Stages[0]
	if len(st.Operators) != MaxOperatorsPerStage || !st.OperatorsTruncated {
		t.Errorf("operators=%d truncated=%v", len(st.Operators), st.OperatorsTruncated)
	}
	if st.Operators[0].CPUMs == nil || *st.Operators[0].CPUMs != int64(MaxOperatorsPerStage+2) {
		t.Errorf("the most expensive operators are the ones kept: %+v", st.Operators[0])
	}
}

// The nested shape is read as a stream: a deep chain keeps its parents in order,
// a stage's plan and every key that is not named are skipped (whatever they
// hold), and stages beyond the bound are dropped and flagged.
func TestParseStagesLegacyDeepChainIsReadOnce(t *testing.T) {
	t.Parallel()
	const depth = 250
	filler := strings.Repeat(`{"plan":{"jsonRepresentation":"literal 'secret'","nested":[1,[2,{"a":null}]]}},`, 20)
	var b strings.Builder
	b.WriteString(`{"queryId":"q","outputStage":`)
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, `{"stageId":"q.%d","state":"FINISHED","plan":{"jsonRepresentation":"secret"},"tables":{"x":[%s{}]},"stageStats":{"totalTasks":1,"totalCpuTime":"%d.00ms"},"tasks":[],"failureCause":null,"subStages":[`, i, filler, i+1)
	}
	b.WriteString(strings.Repeat(`]}`, depth))
	b.WriteString(`}`)
	tree, err := ParseStages(strings.NewReader(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Stages) != MaxStages || !tree.Truncated {
		t.Fatalf("stages = %d truncated = %v", len(tree.Stages), tree.Truncated)
	}
	for i, st := range tree.Stages {
		wantParent := ""
		if i > 0 {
			wantParent = fmt.Sprintf("q.%d", i-1)
		}
		if st.ID != fmt.Sprintf("q.%d", i) || st.ParentID != wantParent {
			t.Fatalf("stage %d = %s (parent %q)", i, st.ID, st.ParentID)
		}
	}
	if got := tree.Stages[7].CPUMs; got == nil || *got != 8 {
		t.Errorf("cpu of stage 7 = %v", got)
	}
	if strings.Contains(fmt.Sprintf("%+v", tree), "secret") {
		t.Error("a skipped value reached the result")
	}
}

func TestParseStagesLegacyToleratesOddSubStages(t *testing.T) {
	t.Parallel()
	tree, err := ParseStages(strings.NewReader(`{"outputStage":{"stageId":"q.0","subStages":null,"tasks":[]}}`))
	if err != nil || len(tree.Stages) != 1 {
		t.Fatalf("null subStages: %v %+v", err, tree)
	}
	tree, err = ParseStages(strings.NewReader(`{"outputStage":{"stageId":"q.0","subStages":["q.1",{"stageId":"q.1"},[{"stageId":"x"}],7]}}`))
	if err != nil || len(tree.Stages) != 2 || tree.Stages[1].ID != "q.1" {
		t.Fatalf("mixed subStages: %v %+v", err, tree)
	}
	if _, err := ParseStages(strings.NewReader(`{"outputStage":{"stageId":"q.0","subStages":[{"stageId":`)); err == nil {
		t.Error("a truncated document is an error")
	}
}

func TestParseStagesWithoutStages(t *testing.T) {
	t.Parallel()
	tree, err := ParseStages(strings.NewReader(`{"queryId":"q","state":"FAILED"}`))
	if err != nil || len(tree.Stages) != 0 {
		t.Fatalf("tree=%+v err=%v", tree, err)
	}
}

func TestGetQueryStages(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/query/q1":
			if r.Header.Get("X-Trino-User") == "" {
				http.Error(w, "no user", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(stagesDocNew))
		case "/v1/query/gone":
			http.NotFound(w, r)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "admin")
	tree, err := c.GetQueryStages(context.Background(), "q1")
	if err != nil || len(tree.Stages) != 3 {
		t.Fatalf("tree=%v err=%v", tree, err)
	}
	if _, err := c.GetQueryStages(context.Background(), "gone"); !errors.Is(err, ErrQueryGone) {
		t.Errorf("gone: %v", err)
	}
	if _, err := c.GetQueryStages(context.Background(), "x"); err == nil {
		t.Error("a server error must be an error")
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
