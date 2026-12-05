package trino

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
)

// Bounds on what one query's stage tree returns: a very wide plan is cut, and
// the cut is reported, never silent.
const (
	// MaxStages is how many stages are read.
	MaxStages = 200
	// MaxOperatorsPerStage is how many operators of a stage are kept, the ones
	// that used the most CPU first.
	MaxOperatorsPerStage = 25
)

// Stage is one stage of an executed query, as the coordinator measured it. A nil
// number is one Trino did not report.
type Stage struct {
	ID        string
	State     string
	ParentID  string
	SubStages []string
	Tasks     int

	CPUMs, ScheduledMs, BlockedMs *int64
	InputRows, InputBytes         *int64
	OutputRows, OutputBytes       *int64
	PeakMemoryBytes, SpilledBytes *int64
	TaskCPUMsMin, TaskCPUMsMax    *int64
	Operators                     []Operator
	OperatorsTruncated            bool
}

// Operator is one operator of a stage. Trino aggregates an operator over the
// drivers and tasks of the stage.
type Operator struct {
	Type                          string
	PlanNodeID                    string
	CPUMs, WallMs, BlockedMs      *int64
	InputRows, InputBytes         *int64
	OutputRows, OutputBytes       *int64
	PeakMemoryBytes, SpilledBytes *int64
}

// StageTree is the stages of one query, the output stage first and each stage
// followed by what feeds it.
type StageTree struct {
	Stages []Stage
	// Truncated: the query has more stages than MaxStages.
	Truncated bool
}

// The documents below name only the numbers the profile shows. The stage's
// plan, the operators' info, the tables and the failure cause can carry
// literals, policy predicates and connector internals: they are never named,
// so they are never decoded.
type stagesDoc struct {
	Stages *struct {
		OutputStageID string     `json:"outputStageId"`
		Stages        []stageDoc `json:"stages"`
	} `json:"stages"`
	// OutputStage is the shape before Trino 478: stages nested in subStages. It is
	// kept raw and read as a stream (legacyReader), so each nested stage is decoded
	// once instead of being copied again at every level of the tree.
	OutputStage json.RawMessage `json:"outputStage"`
}

type stageDoc struct {
	StageID    string `json:"stageId"`
	State      string `json:"state"`
	StageStats struct {
		TotalTasks                int    `json:"totalTasks"`
		TotalCPUTime              string `json:"totalCpuTime"`
		TotalScheduledTime        string `json:"totalScheduledTime"`
		TotalBlockedTime          string `json:"totalBlockedTime"`
		PeakUserMemoryReservation string `json:"peakUserMemoryReservation"`
		SpilledDataSize           string `json:"spilledDataSize"`
		ProcessedInputDataSize    string `json:"processedInputDataSize"`
		ProcessedInputPositions   *int64 `json:"processedInputPositions"`
		OutputDataSize            string `json:"outputDataSize"`
		OutputPositions           *int64 `json:"outputPositions"`
		OperatorSummaries         []struct {
			OperatorType              string `json:"operatorType"`
			PlanNodeID                string `json:"planNodeId"`
			AddInputCPU               string `json:"addInputCpu"`
			GetOutputCPU              string `json:"getOutputCpu"`
			FinishCPU                 string `json:"finishCpu"`
			AddInputWall              string `json:"addInputWall"`
			GetOutputWall             string `json:"getOutputWall"`
			FinishWall                string `json:"finishWall"`
			BlockedWall               string `json:"blockedWall"`
			InputPositions            *int64 `json:"inputPositions"`
			InputDataSize             string `json:"inputDataSize"`
			OutputPositions           *int64 `json:"outputPositions"`
			OutputDataSize            string `json:"outputDataSize"`
			PeakUserMemoryReservation string `json:"peakUserMemoryReservation"`
			SpilledDataSize           string `json:"spilledDataSize"`
		} `json:"operatorSummaries"`
	} `json:"stageStats"`
	Tasks []struct {
		Stats struct {
			TotalCPUTime string `json:"totalCpuTime"`
		} `json:"stats"`
	} `json:"tasks"`
	// SubStages holds the ids of the stages this one is fed from (Trino 478 on).
	SubStages []json.RawMessage `json:"subStages"`
}

// maxStagesBytes bounds the document: it carries every stage's plan, which this
// reads past without keeping.
const maxStagesBytes = 64 << 20

// GetQueryStages reads one query's stages and operators from /v1/query/{id}. An
// unknown query is ErrQueryGone; a query with no stages (it never reached
// execution) has an empty tree.
func (c *Client) GetQueryStages(ctx context.Context, queryID string) (*StageTree, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/query/"+url.PathEscape(queryID), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Trino-User", c.user)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("trino get query stages: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, ErrQueryGone
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("trino get query stages: status %d", resp.StatusCode)
	}
	tree, err := ParseStages(io.LimitReader(resp.Body, maxStagesBytes))
	if err != nil {
		return nil, fmt.Errorf("trino decode query stages: %w", err)
	}
	return tree, nil
}

// ParseStages reads the stages of a /v1/query/{id} document, in either shape.
func ParseStages(r io.Reader) (*StageTree, error) {
	var doc stagesDoc
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, err
	}
	tree := &StageTree{}
	switch {
	case doc.Stages != nil && len(doc.Stages.Stages) > 0:
		byID := make(map[string]*stageDoc, len(doc.Stages.Stages))
		for i := range doc.Stages.Stages {
			byID[doc.Stages.Stages[i].StageID] = &doc.Stages.Stages[i]
		}
		root := byID[doc.Stages.OutputStageID]
		if root == nil {
			root = &doc.Stages.Stages[0]
		}
		seen := map[string]bool{}
		var walk func(s *stageDoc, parent string)
		walk = func(s *stageDoc, parent string) {
			if seen[s.StageID] {
				return
			}
			seen[s.StageID] = true
			if len(tree.Stages) >= MaxStages {
				tree.Truncated = true
				return
			}
			tree.Stages = append(tree.Stages, stageFrom(s, parent, subStageIDs(s)))
			for _, id := range subStageIDs(s) {
				if child := byID[id]; child != nil {
					walk(child, s.StageID)
				}
			}
		}
		walk(root, "")
	case len(doc.OutputStage) > 0 && string(doc.OutputStage) != "null":
		lr := &legacyReader{dec: json.NewDecoder(bytes.NewReader(doc.OutputStage))}
		root, err := lr.value()
		if err != nil {
			return nil, err
		}
		tree.Truncated = lr.truncated
		var flatten func(n *legacyNode, parent string)
		flatten = func(n *legacyNode, parent string) {
			ids := make([]string, 0, len(n.kids))
			for _, k := range n.kids {
				ids = append(ids, k.doc.StageID)
			}
			tree.Stages = append(tree.Stages, stageFrom(&n.doc, parent, ids))
			for _, k := range n.kids {
				flatten(k, n.doc.StageID)
			}
		}
		if root != nil {
			flatten(root, "")
		}
	}
	return tree, nil
}

// legacyNode is a stage of the nested shape (before Trino 478) with the stages it
// is fed from.
type legacyNode struct {
	doc  stageDoc
	kids []*legacyNode
}

// legacyReader reads the nested shape from a token stream. Only the fields
// stageDoc names are decoded, each once; everything else (the stage's plan, its
// tables, failure cause) is skipped as it is read and never kept. Stages beyond
// MaxStages are skipped unread and flagged.
type legacyReader struct {
	dec       *json.Decoder
	count     int
	truncated bool
}

// value reads the next JSON value: a stage when it is an object, nil otherwise.
func (l *legacyReader) value() (*legacyNode, error) {
	tok, err := l.dec.Token()
	if err != nil {
		return nil, err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil, nil
	}
	if d == '[' {
		return nil, l.skipRest()
	}
	if d != '{' {
		return nil, nil
	}
	if l.count >= MaxStages {
		l.truncated = true
		return nil, l.skipRest()
	}
	l.count++
	n := &legacyNode{}
	for l.dec.More() {
		keyTok, err := l.dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := keyTok.(string)
		switch key {
		case "stageId":
			err = l.dec.Decode(&n.doc.StageID)
		case "state":
			err = l.dec.Decode(&n.doc.State)
		case "stageStats":
			err = l.dec.Decode(&n.doc.StageStats)
		case "tasks":
			err = l.dec.Decode(&n.doc.Tasks)
		case "subStages":
			err = l.subStages(n)
		default:
			_, err = l.skipValue()
		}
		if err != nil {
			return nil, err
		}
	}
	if _, err := l.dec.Token(); err != nil { // the closing brace
		return nil, err
	}
	if n.doc.StageID == "" {
		return nil, nil
	}
	return n, nil
}

func (l *legacyReader) subStages(n *legacyNode) error {
	tok, err := l.dec.Token()
	if err != nil {
		return err
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		if ok {
			return l.skipRest()
		}
		return nil
	}
	for l.dec.More() {
		child, err := l.value()
		if err != nil {
			return err
		}
		if child != nil {
			n.kids = append(n.kids, child)
		}
	}
	_, err = l.dec.Token() // the closing bracket
	return err
}

// skipValue reads one value and drops it.
func (l *legacyReader) skipValue() (json.Token, error) {
	tok, err := l.dec.Token()
	if err != nil {
		return nil, err
	}
	if _, ok := tok.(json.Delim); ok {
		return tok, l.skipRest()
	}
	return tok, nil
}

// skipRest drops the tokens up to the delimiter that closes the one just read.
func (l *legacyReader) skipRest() error {
	for depth := 1; depth > 0; {
		tok, err := l.dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok {
			if d == '{' || d == '[' {
				depth++
			} else {
				depth--
			}
		}
	}
	return nil
}

// subStageIDs are the ids a stage lists as fed from: strings from Trino 478 on.
func subStageIDs(s *stageDoc) []string {
	ids := make([]string, 0, len(s.SubStages))
	for _, raw := range s.SubStages {
		var id string
		if json.Unmarshal(raw, &id) == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func stageFrom(s *stageDoc, parent string, subs []string) Stage {
	st := s.StageStats
	out := Stage{
		ID: s.StageID, State: s.State, ParentID: parent, SubStages: subs,
		Tasks:           max(st.TotalTasks, len(s.Tasks)),
		CPUMs:           durationMs64(st.TotalCPUTime),
		ScheduledMs:     durationMs64(st.TotalScheduledTime),
		BlockedMs:       durationMs64(st.TotalBlockedTime),
		InputRows:       st.ProcessedInputPositions,
		InputBytes:      dataSize(st.ProcessedInputDataSize),
		OutputRows:      st.OutputPositions,
		OutputBytes:     dataSize(st.OutputDataSize),
		PeakMemoryBytes: dataSize(st.PeakUserMemoryReservation),
		SpilledBytes:    dataSize(st.SpilledDataSize),
	}
	for _, t := range s.Tasks {
		ms := durationMs64(t.Stats.TotalCPUTime)
		if ms == nil {
			continue
		}
		if out.TaskCPUMsMin == nil || *ms < *out.TaskCPUMsMin {
			v := *ms
			out.TaskCPUMsMin = &v
		}
		if out.TaskCPUMsMax == nil || *ms > *out.TaskCPUMsMax {
			v := *ms
			out.TaskCPUMsMax = &v
		}
	}
	ops := make([]Operator, 0, len(st.OperatorSummaries))
	for _, o := range st.OperatorSummaries {
		ops = append(ops, Operator{
			Type: o.OperatorType, PlanNodeID: o.PlanNodeID,
			CPUMs:           sumMs(o.AddInputCPU, o.GetOutputCPU, o.FinishCPU),
			WallMs:          sumMs(o.AddInputWall, o.GetOutputWall, o.FinishWall),
			BlockedMs:       durationMs64(o.BlockedWall),
			InputRows:       o.InputPositions,
			InputBytes:      dataSize(o.InputDataSize),
			OutputRows:      o.OutputPositions,
			OutputBytes:     dataSize(o.OutputDataSize),
			PeakMemoryBytes: dataSize(o.PeakUserMemoryReservation),
			SpilledBytes:    dataSize(o.SpilledDataSize),
		})
	}
	slices.SortStableFunc(ops, func(a, b Operator) int { return cmpPtr(b.CPUMs, a.CPUMs) })
	if len(ops) > MaxOperatorsPerStage {
		ops = ops[:MaxOperatorsPerStage]
		out.OperatorsTruncated = true
	}
	out.Operators = ops
	return out
}

// sumMs adds the durations that parse; nil when none does.
func sumMs(values ...string) *int64 {
	var total int64
	var found bool
	for _, v := range values {
		if ms := durationMs64(v); ms != nil {
			total += *ms
			found = true
		}
	}
	if !found {
		return nil
	}
	return &total
}

// cmpPtr orders a missing number last.
func cmpPtr(a, b *int64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	case *a < *b:
		return -1
	case *a > *b:
		return 1
	}
	return 0
}
