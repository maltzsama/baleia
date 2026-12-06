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
	LockMonitoringSetting(ctx context.Context, fn func(ctx context.Context, cur model.MonitoringSetting, save repo.MonitoringSave) error) error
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
	return pollintervals.Of(row), row.UpdatedAt, nil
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
	next := pollintervals.Intervals{
		Cluster: time.Duration(request.Body.ClusterPollSeconds) * time.Second,
		Query:   time.Duration(request.Body.QueryPollSeconds) * time.Second,
	}
	var updatedBy db.UUID
	if uid, err := uuidFromString(auth.UserIDFromContext(ctx)); err == nil {
		updatedBy = uid
	}

	// Everything from reading the stored value to writing the new one happens
	// under the settings row's lock, which the worker's boot reconciliation
	// takes too: neither can overwrite what the other just did.
	var (
		old, saved  pollintervals.Intervals
		row         model.MonitoringSetting
		unavailable bool
		// moved is set once the schedules run the new intervals; restored once
		// they are back, so a failure is not undone twice.
		moved, restored bool
	)
	err := store.LockMonitoringSetting(ctx, func(section context.Context, cur model.MonitoringSetting, save repo.MonitoringSave) error {
		old = pollintervals.Of(cur)
		if h.settings.Ops.SchedulesEnabled {
			if h.pollSchedules == nil {
				unavailable = true
				return errScheduleUnavailable
			}
			if err := h.applyPollSchedules(section, next); err != nil {
				h.logger.WarnContext(ctx, "monitoring settings: update poll schedules", "error", err)
				// The cluster schedule may have moved before the query one failed.
				h.restorePollSchedules(section, old)
				unavailable = true
				return errScheduleUnavailable
			}
		}
		moved = h.settings.Ops.SchedulesEnabled
		var err error
		row, err = save(request.Body.ClusterPollSeconds, request.Body.QueryPollSeconds, updatedBy)
		if err != nil {
			// The schedules already run at the new cadence; put them back.
			h.restorePollSchedules(section, old)
			restored = true
			return err
		}
		saved = pollintervals.Of(row)
		return nil
	})
	if unavailable {
		return PutMonitoringSettings503JSONResponse{ServiceUnavailableJSONResponse: ServiceUnavailableJSONResponse{Code: ErrorCodeServiceUnavailable, Message: "the schedule service is unavailable"}}, nil
	}
	if err != nil {
		// The commit itself can fail after the schedules moved, and it can fail
		// after the database committed: reconcile the schedules to whatever the
		// row holds now, under the lock, instead of guessing which it is.
		if moved && !restored {
			h.reconcilePollSchedules(ctx, store)
		}
		return nil, err
	}
	h.audited(ctx, audit.Event{
		Action: audit.MonitoringSettingsUpdate, ResourceType: "monitoring_settings",
		Changes: map[string]audit.Change{
			"cluster_poll_seconds": {From: int(old.Cluster / time.Second), To: row.ClusterPollSeconds},
			"query_poll_seconds":   {From: int(old.Query / time.Second), To: row.QueryPollSeconds},
		},
	}.Allowed())
	return PutMonitoringSettings200JSONResponse(monitoringSettingsResource(saved, row.UpdatedAt)), nil
}

// errScheduleUnavailable ends the locked section when the schedules could not
// be moved; the handler answers it with 503 and nothing is saved.
var errScheduleUnavailable = errors.New("schedules unavailable")

// scheduleCallBudget bounds one call that moves the poller schedules. The
// locked section lasts a minute, so an update and a restore after it both fit
// inside the lock.
const scheduleCallBudget = 20 * time.Second

// applyPollSchedules moves the poller schedules to polls within the budget,
// on section, the context the lock lives on.
func (h *OpsHandlers) applyPollSchedules(section context.Context, polls pollintervals.Intervals) error {
	callCtx, cancel := context.WithTimeout(section, scheduleCallBudget)
	defer cancel()
	return h.pollSchedules.ApplyPollIntervals(callCtx, polls)
}

// restorePollSchedules puts the poller schedules back to old after a save that
// did not complete, inside the locked section and with a budget of its own.
func (h *OpsHandlers) restorePollSchedules(section context.Context, old pollintervals.Intervals) {
	if !h.settings.Ops.SchedulesEnabled || h.pollSchedules == nil {
		return
	}
	if err := h.applyPollSchedules(section, old); err != nil {
		h.logger.WarnContext(section, "monitoring settings: restore poll schedules", "error", err)
	}
}

// reconcilePollSchedules moves the poller schedules to the intervals the
// stored row holds, under the settings lock so a concurrent save cannot land
// between the read and the update.
func (h *OpsHandlers) reconcilePollSchedules(ctx context.Context, store monitoringSettingsStore) {
	if !h.settings.Ops.SchedulesEnabled || h.pollSchedules == nil {
		return
	}
	err := store.LockMonitoringSetting(ctx, func(section context.Context, cur model.MonitoringSetting, _ repo.MonitoringSave) error {
		return h.applyPollSchedules(section, pollintervals.Of(cur))
	})
	if err != nil {
		h.logger.WarnContext(ctx, "monitoring settings: reconcile poll schedules", "error", err)
	}
}
