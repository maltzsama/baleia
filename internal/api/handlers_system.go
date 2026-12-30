package api

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/auth"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/version"
	"go.temporal.io/sdk/client"
	"gorm.io/gorm"
)

// systemStatusSectionTimeout bounds each dependency probe (#260). Baleia and
// SMTP are read from memory and do not need a timeout.
const systemStatusSectionTimeout = 2 * time.Second

// processStartedAt is the API process start time reported in the baleia
// section. Initialisation time is close enough to process start.
var processStartedAt = time.Now().UTC()

// GetBIGateway — GET /admin/bi-gateway (#711). Admins read the global switch
// and the gateway readiness (#1102); a missing singleton means enabled.
func (h *OpsHandlers) GetBIGateway(ctx context.Context, _ GetBIGatewayRequestObject) (GetBIGatewayResponseObject, error) {
	if auth.RoleFromContext(ctx) != "admin" {
		return GetBIGateway403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "administrator role required"}}, nil
	}
	if h.biSettings() == nil {
		return nil, errors.New("bi gateway settings are unavailable without the store")
	}
	status, err := h.biGatewayStatus(ctx)
	if err != nil {
		return nil, err
	}
	return GetBIGateway200JSONResponse(status), nil
}

// PutBIGateway — PUT /admin/bi-gateway (#711). Admins turn the global gateway
// on or off at runtime; the change applies at the next request.
func (h *OpsHandlers) PutBIGateway(ctx context.Context, request PutBIGatewayRequestObject) (PutBIGatewayResponseObject, error) {
	if auth.RoleFromContext(ctx) != "admin" {
		return PutBIGateway403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "administrator role required"}}, nil
	}
	if request.Body == nil {
		return PutBIGateway422JSONResponse{UnprocessableEntityJSONResponse: unprocessableFields(
			"enabled is required", FieldError{Field: "enabled", Code: FieldCodeRequired},
		)}, nil
	}
	store := h.biSettings()
	if store == nil {
		return nil, errors.New("bi gateway settings are unavailable without the store")
	}
	old := true
	if prev, err := store.GetBIGatewaySetting(ctx); err == nil {
		old = prev.Enabled
	} else if !errors.Is(err, db.ErrNoRows) {
		return nil, err
	}
	var updatedBy db.UUID
	if uid, err := uuidFromString(auth.UserIDFromContext(ctx)); err == nil {
		updatedBy = uid
	}
	setting, err := store.SetBIGatewayEnabled(ctx, db.SetBIGatewayEnabledParams{Enabled: request.Body.Enabled, UpdatedBy: updatedBy})
	if err != nil {
		return nil, err
	}
	h.audited(ctx, audit.Event{
		Action: audit.BIGatewayUpdate, ResourceType: "bi_gateway",
		Changes: map[string]audit.Change{"enabled": {From: old, To: setting.Enabled}},
	}.Allowed())
	status, err := h.biGatewayStatus(ctx)
	if err != nil {
		return nil, err
	}
	return PutBIGateway200JSONResponse(status), nil
}

// GetSystemStatus — GET /admin/system/status (#260). Admins only. Each
// dependency is probed independently: a slow or broken section becomes
// `unknown` with a stable code, and the response is still 200.
func (h *OpsHandlers) GetSystemStatus(ctx context.Context, _ GetSystemStatusRequestObject) (GetSystemStatusResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return GetSystemStatus401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	if err := p.RequireAdmin(); err != nil {
		return GetSystemStatus403JSONResponse{ForbiddenJSONResponse: ForbiddenJSONResponse{Code: ErrorCodeForbidden, Message: "administrator role required"}}, nil
	}

	status := SystemStatus{
		Baleia: baleiaStatusSection(),
		Smtp:   smtpStatusSection(h.settings.Mail),
	}
	h.probeDependencies(ctx, &status)
	h.probePlatform(ctx, &status)
	return GetSystemStatus200JSONResponse(status), nil
}

// probeDependencies fills the three network-backed sections concurrently so a
// slow dependency costs one section timeout, not the sum of them (#260).
func (h *OpsHandlers) probeDependencies(ctx context.Context, status *SystemStatus) {
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); status.Database = h.databaseStatusSection(ctx) }()
	go func() { defer wg.Done(); status.Temporal = h.temporalStatusSection(ctx) }()
	go func() { defer wg.Done(); status.ObjectStorage = h.objectStorageStatusSection(ctx) }()
	wg.Wait()
}

func baleiaStatusSection() SystemStatusSection {
	latency := 0
	startedAt := processStartedAt
	v, commit := version.Version, version.Commit
	return SystemStatusSection{
		Status:    Ok,
		LatencyMs: &latency,
		Version:   &v,
		Commit:    &commit,
		StartedAt: &startedAt,
	}
}

func (h *OpsHandlers) databaseStatusSection(ctx context.Context) SystemStatusSection {
	var migrationVersion int64
	section := runStatusSection(ctx, systemStatusSectionTimeout, "database_unavailable", func(ctx context.Context) error {
		v, err := h.schema.SchemaVersion(ctx)
		migrationVersion = v
		return err
	})
	if section.Status == Ok {
		section.MigrationVersion = &migrationVersion
	}
	return section
}

func (h *core) temporalStatusSection(ctx context.Context) SystemStatusSection {
	return runStatusSection(ctx, systemStatusSectionTimeout, "temporal_unavailable", func(ctx context.Context) error {
		if h.temporalClient == nil {
			return errors.New("no temporal client")
		}
		_, err := h.temporalClient.CheckHealth(ctx, &client.CheckHealthRequest{})
		return err
	})
}

func (h *OpsHandlers) objectStorageStatusSection(ctx context.Context) SystemStatusSection {
	return runStatusSection(ctx, systemStatusSectionTimeout, "object_storage_unavailable", func(ctx context.Context) error {
		if h.s3 == nil {
			return errors.New("no object storage client")
		}
		if err := h.s3.Health(ctx); err != nil {
			return err
		}
		// A store of their own for the data policy bundles is checked too.
		if own, ok := h.bundles.(*datapolicy.FallbackStore); ok {
			return own.Health(ctx)
		}
		return nil
	})
}

func smtpStatusSection(mail MailSettings) SystemStatusSection {
	configured := mail.SMTPHost != "" && mail.SMTPFrom != ""
	latency := 0
	section := SystemStatusSection{Status: Ok, LatencyMs: &latency, Configured: &configured}
	if !configured {
		code := "smtp_not_configured"
		section.Status = Unknown
		section.ErrorCode = &code
	}
	return section
}

// runStatusSection runs one probe under timeout. The raw error is discarded;
// only the stable code is exposed (#260).
func runStatusSection(ctx context.Context, timeout time.Duration, errorCode string, probe func(context.Context) error) SystemStatusSection {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	err := probe(ctx)
	latency := int(time.Since(start).Milliseconds())
	section := SystemStatusSection{Status: Ok, LatencyMs: &latency}
	if err != nil {
		section.Status = Unknown
		section.ErrorCode = &errorCode
	}
	return section
}

// schemaVersioner reports the migration version applied to Baleia's database.
type schemaVersioner interface {
	SchemaVersion(ctx context.Context) (int64, error)
}

// storeSchema reads the version from the store's schema_migrations ledger on
// Baleia's GORM store.
type storeSchema struct{ db *gorm.DB }

func (s storeSchema) SchemaVersion(ctx context.Context) (int64, error) {
	var v int64
	// Raw SQL on purpose: the schema ledger is the store's own table, not
	// part of any query package.
	err := s.db.WithContext(ctx).Raw(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations WHERE NOT dirty`).Scan(&v).Error
	return v, err
}
