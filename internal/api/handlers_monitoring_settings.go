package api

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/pollintervals"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	"github.com/maltzsama/baleia/internal/temporal/schedules"
	"github.com/maltzsama/baleia/internal/temporal/schedulespecs"
	"github.com/maltzsama/baleia/internal/workbench/executions"
)

// monitoringSettingsStore persists the Lens poll intervals (#1335).
type monitoringSettingsStore interface {
	GetMonitoringSetting(ctx context.Context) (model.MonitoringSetting, error)
	SetMonitoringSetting(ctx context.Context, clusterSeconds, querySeconds int, updatedBy db.UUID) (model.MonitoringSetting, error)
}

// pollScheduler moves the two Lens poller schedules to new intervals.
type pollScheduler interface {
	ApplyPollIntervals(ctx context.Context, polls pollintervals.Intervals) error
}

// ApplyPollIntervals updates the poller schedules on the Temporal server.
func (t temporalSchedules) ApplyPollIntervals(ctx context.Context, polls pollintervals.Intervals) error {
	return schedules.Ensure(ctx, t.client, executions.TaskQueue, []schedules.Spec{
		schedulespecs.ClusterPoller(polls.Cluster),
		schedulespecs.QueryPoller(polls.Query),
	})
}

// monitoringSettings returns the GORM-backed poll interval store, constructing
// one for handlers built by tests without NewAPI.
func (h *core) monitoringSettings() monitoringSettingsStore {
	if s, ok := h.queries.(monitoringSettingsStore); ok {
		return s
	}
	if h.store != nil {
		return repo.New(h.store)
	}
	return nil
}

func monitoringSettingsResource(polls pollintervals.Intervals, updatedAt *time.Time) MonitoringSettings {
	return MonitoringSettings{
		ClusterPollSeconds: int(polls.Cluster / time.Second),
		QueryPollSeconds:   int(polls.Query / time.Second),
		MinSeconds:         int(pollintervals.Floor / time.Second),
		MaxSeconds:         int(pollintervals.Ceiling / time.Second),
		DefaultSeconds:     int(pollintervals.Default / time.Second),
		UpdatedAt:          updatedAt,
	}
}

// storedPollIntervals reads the saved intervals; absent means the defaults.
func storedPollIntervals(ctx context.Context, store monitoringSettingsStore) (pollintervals.Intervals, *time.Time, error) {
	row, err := store.GetMonitoringSetting(ctx)
	if errors.Is(err, db.ErrNoRows) {
		return pollintervals.Intervals{}.Resolved(), nil, nil
	}
	if err != nil {
		return pollintervals.Intervals{}, nil, err
	}
	at := row.UpdatedAt
	return pollintervals.Of(row), &at, nil
}

// GetMonitoringSettings — GET /admin/monitoring-settings (#1335). Admins read
// how often the Lens pollers run.
func (h *OpsHandlers) GetMonitoringSettings(ctx context.Context, _ GetMonitoringSettingsRequestObject) (GetMonitoringSettingsResponseObject, error) {
	if auth.RoleFromContext(ctx) != "admin" {
		return GetMonitoringSettings403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "administrator role required"}}, nil
	}
	store := h.monitoringSettings()
	if store == nil {
		return nil, errors.New("monitoring settings are unavailable without the store")
	}
	polls, at, err := storedPollIntervals(ctx, store)
	if err != nil {
		return nil, err
	}
	return GetMonitoringSettings200JSONResponse(monitoringSettingsResource(polls, at)), nil
}

// PutMonitoringSettings — PUT /admin/monitoring-settings (#1335). The new
// intervals reach the Temporal schedules first and are saved only once that
// worked, so a Temporal outage leaves the page and the schedules in step.
func (h *OpsHandlers) PutMonitoringSettings(ctx context.Context, request PutMonitoringSettingsRequestObject) (PutMonitoringSettingsResponseObject, error) {
	if auth.RoleFromContext(ctx) != "admin" {
		return PutMonitoringSettings403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "administrator role required"}}, nil
	}
	if request.Body == nil {
		return PutMonitoringSettings422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"intervals are required",
			FieldError{Field: "cluster_poll_seconds", Code: FieldCodeRequired},
			FieldError{Field: "query_poll_seconds", Code: FieldCodeRequired},
		)}, nil
	}
	var bad []FieldError
	for _, f := range []struct {
		name    string
		seconds int
	}{
		{"cluster_poll_seconds", request.Body.ClusterPollSeconds},
		{"query_poll_seconds", request.Body.QueryPollSeconds},
	} {
		if f.seconds < int(pollintervals.Floor/time.Second) || f.seconds > int(pollintervals.Ceiling/time.Second) {
			bad = append(bad, FieldError{Field: f.name, Code: FieldCodeOutOfRange, Params: &map[string]string{
				"min": strconv.Itoa(int(pollintervals.Floor / time.Second)),
				"max": strconv.Itoa(int(pollintervals.Ceiling / time.Second)),
			}})
		}
	}
	if len(bad) > 0 {
		return PutMonitoringSettings422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields("poll interval out of range", bad...)}, nil
	}
	store := h.monitoringSettings()
	if store == nil {
		return nil, errors.New("monitoring settings are unavailable without the store")
	}
	old, _, err := storedPollIntervals(ctx, store)
	if err != nil {
		return nil, err
	}
	next := pollintervals.Intervals{
		Cluster: time.Duration(request.Body.ClusterPollSeconds) * time.Second,
		Query:   time.Duration(request.Body.QueryPollSeconds) * time.Second,
	}

	if h.settings.Ops.SchedulesEnabled {
		if h.pollSchedules == nil {
			return PutMonitoringSettings503JSONResponse{ServiceUnavailableJSONResponse: ServiceUnavailableJSONResponse{Code: ErrorCodeServiceUnavailable, Message: "the schedule service is unavailable"}}, nil
		}
		if err := h.pollSchedules.ApplyPollIntervals(ctx, next); err != nil {
			h.logger.WarnContext(ctx, "monitoring settings: update poll schedules", "error", err)
			// The cluster schedule may have moved before the query one failed.
			h.restorePollSchedules(ctx, old)
			return PutMonitoringSettings503JSONResponse{ServiceUnavailableJSONResponse: ServiceUnavailableJSONResponse{Code: ErrorCodeServiceUnavailable, Message: "the schedule service is unavailable"}}, nil
		}
	}

	var updatedBy db.UUID
	if uid, err := uuidFromString(auth.UserIDFromContext(ctx)); err == nil {
		updatedBy = uid
	}
	row, err := store.SetMonitoringSetting(ctx, request.Body.ClusterPollSeconds, request.Body.QueryPollSeconds, updatedBy)
	if err != nil {
		// The schedules already run at the new cadence; put them back so
		// the next worker boot has nothing to correct.
		h.restorePollSchedules(ctx, old)
		return nil, err
	}
	h.audited(ctx, audit.Event{
		Action: audit.MonitoringSettingsUpdate, ResourceType: "monitoring_settings",
		Changes: map[string]audit.Change{
			"cluster_poll_seconds": {From: int(old.Cluster / time.Second), To: row.ClusterPollSeconds},
			"query_poll_seconds":   {From: int(old.Query / time.Second), To: row.QueryPollSeconds},
		},
	}.Allowed())
	at := row.UpdatedAt
	return PutMonitoringSettings200JSONResponse(monitoringSettingsResource(pollintervals.Of(row), &at)), nil
}

// restorePollSchedules puts the poller schedules back to old after a save that
// did not complete. It runs on a context the request cannot cancel, because a
// canceled request is one way the save fails, with its own deadline.
func (h *OpsHandlers) restorePollSchedules(ctx context.Context, old pollintervals.Intervals) {
	if !h.settings.Ops.SchedulesEnabled || h.pollSchedules == nil {
		return
	}
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := h.pollSchedules.ApplyPollIntervals(restoreCtx, old); err != nil {
		h.logger.WarnContext(ctx, "monitoring settings: restore poll schedules", "error", err)
	}
}
