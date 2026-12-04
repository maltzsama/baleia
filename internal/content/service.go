// Package content owns the writes to saved content (#34, ADR 0013). Every
// create, update, delete, restore and import of a saved query or a semantic
// metric writes exactly one content version in the same transaction as the
// entity; a no-op update writes none.
//
// The service is the only writer: handlers must not call UpdateSavedQuery /
// DeleteSavedQuery / the metric equivalents on the store directly.
package content

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/semantic"
)

// Entity types and snapshot schemas.
const (
	SavedQueryV1     = "saved_query/v1"
	SemanticMetricV1 = "semantic_metric/v1"
	SemanticModelV1  = "semantic_model/v1"

	EntitySavedQuery     = "saved_query"
	EntitySemanticMetric = "semantic_metric"
	EntitySemanticModel  = "semantic_model"
)

var (
	// ErrNotFound means the entity or version does not exist.
	ErrNotFound = errors.New("content not found")
	// ErrNameConflict means the restore name/slug is already taken.
	ErrNameConflict = errors.New("content name conflict")
	// ErrSpaceMissing means the snapshot's space no longer exists and the
	// caller did not choose another one.
	ErrSpaceMissing = errors.New("space no longer exists")
	// ErrVersionConflict means the caller edited a stale content version.
	ErrVersionConflict = errors.New("version_conflict")
)

// VersionConflict is the typed ErrVersionConflict: the current version and
// who/ when wrote it, for the 409 body.
type VersionConflict struct {
	Current   int32
	UpdatedBy db.UUID
	UpdatedAt time.Time
}

func (e *VersionConflict) Error() string { return "version_conflict" }
func (e *VersionConflict) Unwrap() error { return ErrVersionConflict }

// Service writes content and its versions in one transaction.
type Service struct {
	store Store
	tx    Tx
}

// New returns a Service over a store and the transaction runner it writes
// through (ADR 0020). A nil tx writes directly to the store.
func New(store Store, tx Tx) *Service { return &Service{store: store, tx: tx} }

// WithStore returns a Service that writes through store and never opens its
// own transaction; the bundle importer uses it to make the whole import
// atomic.
func (s *Service) WithStore(store Store) *Service { return &Service{store: store} }

func (s *Service) inTx(ctx context.Context, fn func(Store) error) error {
	if s.tx == nil {
		return fn(s.store)
	}
	return s.tx(ctx, fn)
}

// ── snapshots ───────────────────────────────────────────────────────────────────

// SavedQuerySnapshot is the on-disk shape of a saved query version.
type SavedQuerySnapshot struct {
	Schema          string     `json:"schema"`
	Slug            string     `json:"slug"`
	Name            string     `json:"name"`
	SQL             string     `json:"sql"`
	FolderID        *uuid.UUID `json:"folder_id"`
	SpaceID         uuid.UUID  `json:"space_id"`
	TargetBindingID *uuid.UUID `json:"target_binding_id"`
	TargetSchema    *string    `json:"target_schema"`
	// Parameters are the definitions of the query's named parameters (#1216);
	// versions from before them have none.
	Parameters json.RawMessage `json:"parameters,omitempty"`
}

// SemanticMetricSnapshot is the on-disk shape of a metric version.
type SemanticMetricSnapshot struct {
	Schema        string          `json:"schema"`
	Slug          string          `json:"slug"`
	Label         string          `json:"label"`
	Description   string          `json:"description"`
	Certified     bool            `json:"certified"`
	SpaceID       uuid.UUID       `json:"space_id"`
	CatalogID     uuid.UUID       `json:"catalog_id"`
	Namespace     []string        `json:"namespace"`
	Table         string          `json:"table"`
	BindingID     *uuid.UUID      `json:"binding_id"`
	Definition    json.RawMessage `json:"definition"`
	FormatVersion int             `json:"format_version"`
	OwnerUserID   *uuid.UUID      `json:"owner_user_id"`
}

// SemanticModelSnapshot is the on-disk shape of a model version.
type SemanticModelSnapshot struct {
	Schema        string          `json:"schema"`
	Slug          string          `json:"slug"`
	Label         string          `json:"label"`
	Description   string          `json:"description"`
	Certified     bool            `json:"certified"`
	SpaceID       uuid.UUID       `json:"space_id"`
	CatalogID     uuid.UUID       `json:"catalog_id"`
	BindingID     *uuid.UUID      `json:"binding_id"`
	Definition    json.RawMessage `json:"definition"`
	FormatVersion int             `json:"format_version"`
	OwnerUserID   *uuid.UUID      `json:"owner_user_id"`
}

func savedQuerySnapshot(q db.SavedQuery) ([]byte, error) {
	s := SavedQuerySnapshot{
		Schema: SavedQueryV1, Slug: q.Slug, Name: q.Name, SQL: q.Sql,
		SpaceID: uuid.UUID(q.SpaceID.Bytes), TargetSchema: q.TargetSchema,
	}
	if len(q.Parameters) > 0 && string(q.Parameters) != "[]" {
		s.Parameters = json.RawMessage(q.Parameters)
	}
	if q.FolderID.Valid {
		id := uuid.UUID(q.FolderID.Bytes)
		s.FolderID = &id
	}
	if q.TargetBindingID.Valid {
		id := uuid.UUID(q.TargetBindingID.Bytes)
		s.TargetBindingID = &id
	}
	return json.Marshal(s)
}

func metricSnapshot(m db.SemanticMetric) ([]byte, error) {
	s := SemanticMetricSnapshot{
		Schema: SemanticMetricV1, Slug: m.Slug, Label: m.Label, Description: m.Description,
		Certified: m.Certified, SpaceID: uuid.UUID(m.SpaceID.Bytes),
		CatalogID: uuid.UUID(m.CatalogID.Bytes), Namespace: m.Namespace,
		Table: m.TableName, Definition: m.Definition, FormatVersion: int(m.FormatVersion),
	}
	if m.BindingID.Valid {
		id := uuid.UUID(m.BindingID.Bytes)
		s.BindingID = &id
	}
	if m.OwnerUserID.Valid {
		id := uuid.UUID(m.OwnerUserID.Bytes)
		s.OwnerUserID = &id
	}
	return json.Marshal(s)
}

func ParseSavedQuerySnapshot(raw []byte) (SavedQuerySnapshot, error) {
	var s SavedQuerySnapshot
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return SavedQuerySnapshot{}, fmt.Errorf("saved_query snapshot: %w", err)
	}
	return s, nil
}

func ParseMetricSnapshot(raw []byte) (SemanticMetricSnapshot, error) {
	var s SemanticMetricSnapshot
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return SemanticMetricSnapshot{}, fmt.Errorf("semantic_metric snapshot: %w", err)
	}
	return s, nil
}

func modelSnapshot(m db.SemanticModel) ([]byte, error) {
	s := SemanticModelSnapshot{
		Schema: SemanticModelV1, Slug: m.Slug, Label: m.Label, Description: m.Description,
		Certified: m.Certified, SpaceID: uuid.UUID(m.SpaceID.Bytes),
		CatalogID: uuid.UUID(m.CatalogID.Bytes), Definition: m.Definition,
		FormatVersion: int(m.FormatVersion),
	}
	if m.BindingID.Valid {
		id := uuid.UUID(m.BindingID.Bytes)
		s.BindingID = &id
	}
	if m.OwnerUserID.Valid {
		id := uuid.UUID(m.OwnerUserID.Bytes)
		s.OwnerUserID = &id
	}
	return json.Marshal(s)
}

// ParseModelSnapshot decodes a stored model version and rejects unknown fields.
func ParseModelSnapshot(raw []byte) (SemanticModelSnapshot, error) {
	var s SemanticModelSnapshot
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return SemanticModelSnapshot{}, fmt.Errorf("semantic_model snapshot: %w", err)
	}
	return s, nil
}

// ── saved queries ───────────────────────────────────────────────────────────────

// CreateSavedQuery creates a query and its version 1.
func (s *Service) CreateSavedQuery(ctx context.Context, actor db.UUID, in db.CreateSavedQueryParams) (db.SavedQuery, error) {
	var out db.SavedQuery
	err := s.inTx(ctx, func(q Store) error {
		var err error
		out, err = q.CreateSavedQuery(ctx, in)
		if err != nil {
			return err
		}
		snap, err := savedQuerySnapshot(out)
		if err != nil {
			return err
		}
		_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: out.WorkspaceID, SpaceID: out.SpaceID, EntityType: EntitySavedQuery,
			EntityID: out.ID, Version: 1, ChangeKind: "create", Snapshot: snap, AuthorID: actor,
		})
		return err
	})
	return out, err
}

// UpdateSavedQuery writes the change and one update version, or nothing for a
// no-op (changed=false). A non-nil expectedVersion rejects a stale edit.
func (s *Service) UpdateSavedQuery(ctx context.Context, actor db.UUID, in db.UpdateSavedQueryParams, expectedVersion *int32) (db.SavedQuery, bool, error) {
	var out db.SavedQuery
	changed := false
	err := s.inTx(ctx, func(q Store) error {
		current, err := q.GetSavedQueryForUpdate(ctx, db.GetSavedQueryForUpdateParams{ID: in.ID, WorkspaceID: in.WorkspaceID})
		if err != nil {
			return err
		}
		if expectedVersion != nil {
			latest, err := q.LatestContentVersion(ctx, db.LatestContentVersionParams{
				WorkspaceID: in.WorkspaceID, EntityType: EntitySavedQuery, EntityID: in.ID,
			})
			if err != nil && !errors.Is(err, db.ErrNoRows) {
				return err
			}
			currentVersion := int32(0)
			if err == nil {
				currentVersion = latest.Version
			}
			if currentVersion != *expectedVersion {
				return &VersionConflict{Current: currentVersion, UpdatedBy: current.UpdatedBy, UpdatedAt: current.UpdatedAt.Time}
			}
		}
		if in.Parameters == nil {
			in.Parameters = current.Parameters
		}
		if !savedQueryDiffers(current, in) {
			out = current
			return nil
		}
		out, err = q.UpdateSavedQuery(ctx, in)
		if err != nil {
			return err
		}
		next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: EntitySavedQuery, EntityID: in.ID})
		if err != nil {
			return err
		}
		snap, err := savedQuerySnapshot(out)
		if err != nil {
			return err
		}
		_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: out.WorkspaceID, SpaceID: out.SpaceID, EntityType: EntitySavedQuery,
			EntityID: out.ID, Version: next, ChangeKind: "update", Snapshot: snap, AuthorID: actor,
		})
		changed = true
		return err
	})
	return out, changed, err
}

// DeleteSavedQuery records the last state and then deletes the row.
func (s *Service) DeleteSavedQuery(ctx context.Context, actor db.UUID, workspaceID, id db.UUID) error {
	return s.inTx(ctx, func(q Store) error {
		current, err := q.GetSavedQueryForUpdate(ctx, db.GetSavedQueryForUpdateParams{ID: id, WorkspaceID: workspaceID})
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: EntitySavedQuery, EntityID: id})
		if err != nil {
			return err
		}
		snap, err := savedQuerySnapshot(current)
		if err != nil {
			return err
		}
		if _, err := q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: workspaceID, SpaceID: current.SpaceID, EntityType: EntitySavedQuery,
			EntityID: id, Version: next, ChangeKind: "delete", Snapshot: snap, AuthorID: actor,
		}); err != nil {
			return err
		}
		n, err := q.DeleteSavedQuery(ctx, db.DeleteSavedQueryParams{ID: id, WorkspaceID: workspaceID})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RestoreSavedQuery writes a version's snapshot back (existing entity) or
// recreates the entity with its original id (deleted one). spaceID lets the
// caller pick a live space when the snapshot's space is gone.
func (s *Service) RestoreSavedQuery(ctx context.Context, actor db.UUID, workspaceID, id db.UUID, version int32, newName *string, spaceID *db.UUID) (db.SavedQuery, error) {
	var out db.SavedQuery
	err := s.inTx(ctx, func(q Store) error {
		v, err := q.GetContentVersion(ctx, db.GetContentVersionParams{
			WorkspaceID: workspaceID, EntityType: EntitySavedQuery, EntityID: id, Version: version,
		})
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		snap, err := ParseSavedQuerySnapshot(v.Snapshot)
		if err != nil {
			return err
		}
		targetSpace := spaceIDValue(spaceID, snap.SpaceID)
		if _, err := q.GetSpace(ctx, db.GetSpaceParams{WorkspaceID: workspaceID, ID: targetSpace}); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return ErrSpaceMissing
			}
			return err
		}
		folder := folderIfLive(ctx, q, workspaceID, snap.FolderID)
		targetBinding := uuidValue(snap.TargetBindingID)
		name := snap.Name
		if newName != nil && *newName != "" {
			name = *newName
		}

		if _, err := q.GetSavedQueryForUpdate(ctx, db.GetSavedQueryForUpdateParams{ID: id, WorkspaceID: workspaceID}); err == nil {
			out, err = q.UpdateSavedQuery(ctx, db.UpdateSavedQueryParams{
				WorkspaceID: workspaceID, ID: id, Name: name, Sql: snap.SQL, FolderID: folder,
				SpaceID: targetSpace, Slug: snap.Slug, TargetBindingID: targetBinding,
				TargetSchema: snap.TargetSchema, Parameters: snap.Parameters, UpdatedBy: actor,
			})
			if err != nil {
				return uniqueAsConflict(err)
			}
		} else if errors.Is(err, db.ErrNoRows) {
			createdBy := actor
			if v.AuthorID.Valid {
				createdBy = v.AuthorID
			}
			out, err = q.RestoreSavedQuery(ctx, db.RestoreSavedQueryParams{
				ID: id, WorkspaceID: workspaceID, SpaceID: targetSpace, FolderID: folder,
				CreatedBy: createdBy, UpdatedBy: actor, Name: name, Slug: snap.Slug, Sql: snap.SQL,
				TargetBindingID: targetBinding, TargetSchema: snap.TargetSchema, Parameters: snap.Parameters,
			})
			if err != nil {
				return uniqueAsConflict(err)
			}
		} else {
			return err
		}
		return s.writeVersion(ctx, q, out.WorkspaceID, out.SpaceID, EntitySavedQuery, id, "restore", actor, &version, func() ([]byte, error) {
			return savedQuerySnapshot(out)
		})
	})
	return out, err
}

// ImportSavedQuery updates an existing query from a bundle and records an
// 'import' version.
func (s *Service) ImportSavedQuery(ctx context.Context, actor db.UUID, in db.UpdateSavedQueryParams) (db.SavedQuery, error) {
	var out db.SavedQuery
	err := s.inTx(ctx, func(q Store) error {
		var err error
		out, err = q.UpdateSavedQuery(ctx, in)
		if err != nil {
			return err
		}
		return s.writeVersion(ctx, q, out.WorkspaceID, out.SpaceID, EntitySavedQuery, out.ID, "import", actor, nil, func() ([]byte, error) {
			return savedQuerySnapshot(out)
		})
	})
	return out, err
}

// ── semantic metrics ───────────────────────────────────────────────────────────

// CreateSemanticMetric creates a metric and its version 1.
func (s *Service) CreateSemanticMetric(ctx context.Context, actor db.UUID, in db.CreateSemanticMetricParams) (db.SemanticMetric, error) {
	var out db.SemanticMetric
	err := s.inTx(ctx, func(q Store) error {
		var err error
		out, err = q.CreateSemanticMetric(ctx, in)
		if err != nil {
			return err
		}
		snap, err := metricSnapshot(out)
		if err != nil {
			return err
		}
		_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: out.WorkspaceID, SpaceID: out.SpaceID, EntityType: EntitySemanticMetric,
			EntityID: out.ID, Version: 1, ChangeKind: "create", Snapshot: snap, AuthorID: actor,
		})
		return err
	})
	return out, err
}

// UpdateSemanticMetric writes the change and one update version (none for a
// no-op). A non-nil expectedVersion rejects a stale edit.
func (s *Service) UpdateSemanticMetric(ctx context.Context, actor db.UUID, in db.UpdateSemanticMetricParams, expectedVersion *int32) (db.SemanticMetric, bool, error) {
	var out db.SemanticMetric
	changed := false
	err := s.inTx(ctx, func(q Store) error {
		current, err := q.GetSemanticMetricForUpdate(ctx, db.GetSemanticMetricForUpdateParams{ID: in.ID, WorkspaceID: in.WorkspaceID})
		if err != nil {
			return err
		}
		if expectedVersion != nil {
			latest, err := q.LatestContentVersion(ctx, db.LatestContentVersionParams{
				WorkspaceID: in.WorkspaceID, EntityType: EntitySemanticMetric, EntityID: in.ID,
			})
			if err != nil && !errors.Is(err, db.ErrNoRows) {
				return err
			}
			currentVersion := int32(0)
			if err == nil {
				currentVersion = latest.Version
			}
			if currentVersion != *expectedVersion {
				return &VersionConflict{Current: currentVersion, UpdatedBy: current.UpdatedBy, UpdatedAt: current.UpdatedAt.Time}
			}
		}
		if !metricDiffers(current, in) {
			out = current
			return nil
		}
		out, err = q.UpdateSemanticMetric(ctx, in)
		if err != nil {
			return err
		}
		next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: EntitySemanticMetric, EntityID: in.ID})
		if err != nil {
			return err
		}
		snap, err := metricSnapshot(out)
		if err != nil {
			return err
		}
		_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: out.WorkspaceID, SpaceID: out.SpaceID, EntityType: EntitySemanticMetric,
			EntityID: out.ID, Version: next, ChangeKind: "update", Snapshot: snap, AuthorID: actor,
		})
		changed = true
		return err
	})
	return out, changed, err
}

// ImportSemanticMetric updates an existing metric from a bundle and records an
// 'import' version.
func (s *Service) ImportSemanticMetric(ctx context.Context, actor db.UUID, in db.UpdateSemanticMetricParams) (db.SemanticMetric, error) {
	var out db.SemanticMetric
	err := s.inTx(ctx, func(q Store) error {
		var err error
		out, err = q.UpdateSemanticMetric(ctx, in)
		if err != nil {
			return err
		}
		return s.writeVersion(ctx, q, out.WorkspaceID, out.SpaceID, EntitySemanticMetric, out.ID, "import", actor, nil, func() ([]byte, error) {
			return metricSnapshot(out)
		})
	})
	return out, err
}

// DeleteSemanticMetric records the last state and deletes the row.
func (s *Service) DeleteSemanticMetric(ctx context.Context, actor db.UUID, workspaceID, id db.UUID) error {
	return s.inTx(ctx, func(q Store) error {
		current, err := q.GetSemanticMetricForUpdate(ctx, db.GetSemanticMetricForUpdateParams{ID: id, WorkspaceID: workspaceID})
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: EntitySemanticMetric, EntityID: id})
		if err != nil {
			return err
		}
		snap, err := metricSnapshot(current)
		if err != nil {
			return err
		}
		if _, err := q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: workspaceID, SpaceID: current.SpaceID, EntityType: EntitySemanticMetric,
			EntityID: id, Version: next, ChangeKind: "delete", Snapshot: snap, AuthorID: actor,
		}); err != nil {
			return err
		}
		n, err := q.DeleteSemanticMetric(ctx, db.DeleteSemanticMetricParams{WorkspaceID: workspaceID, ID: id})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RestoreSemanticMetric writes a version's snapshot back or recreates a deleted
// metric with its original id. The caller validates the definition first.
func (s *Service) RestoreSemanticMetric(ctx context.Context, actor db.UUID, workspaceID, id db.UUID, version int32, newSlug *string, spaceID *db.UUID) (db.SemanticMetric, error) {
	var out db.SemanticMetric
	err := s.inTx(ctx, func(q Store) error {
		v, err := q.GetContentVersion(ctx, db.GetContentVersionParams{
			WorkspaceID: workspaceID, EntityType: EntitySemanticMetric, EntityID: id, Version: version,
		})
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		snap, err := ParseMetricSnapshot(v.Snapshot)
		if err != nil {
			return err
		}
		targetSpace := spaceIDValue(spaceID, snap.SpaceID)
		if _, err := q.GetSpace(ctx, db.GetSpaceParams{WorkspaceID: workspaceID, ID: targetSpace}); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return ErrSpaceMissing
			}
			return err
		}
		slug := snap.Slug
		if newSlug != nil && *newSlug != "" {
			slug = *newSlug
		}
		binding := uuidValue(snap.BindingID)
		owner := uuidValue(snap.OwnerUserID)

		if _, err := q.GetSemanticMetricForUpdate(ctx, db.GetSemanticMetricForUpdateParams{ID: id, WorkspaceID: workspaceID}); err == nil {
			out, err = q.UpdateSemanticMetric(ctx, db.UpdateSemanticMetricParams{
				WorkspaceID: workspaceID, ID: id, SpaceID: targetSpace, Slug: slug, Label: snap.Label,
				Description: snap.Description, Certified: snap.Certified, CatalogID: uuidValue(&snap.CatalogID),
				Namespace: snap.Namespace, TableName: snap.Table, BindingID: binding,
				Definition: snap.Definition, FormatVersion: int32(snap.FormatVersion), OwnerUserID: owner,
				UpdatedBy: actor,
			})
			if err != nil {
				return uniqueAsConflict(err)
			}
		} else if errors.Is(err, db.ErrNoRows) {
			updatedBy := actor
			if !updatedBy.Valid {
				updatedBy = v.AuthorID
			}
			out, err = q.RestoreSemanticMetric(ctx, db.RestoreSemanticMetricParams{
				ID: id, WorkspaceID: workspaceID, SpaceID: targetSpace, Slug: slug, Label: snap.Label,
				Description: snap.Description, Certified: snap.Certified, CatalogID: uuidValue(&snap.CatalogID),
				Namespace: snap.Namespace, TableName: snap.Table, BindingID: binding,
				Definition: snap.Definition, FormatVersion: int32(snap.FormatVersion),
				OwnerUserID: owner, UpdatedBy: updatedBy,
			})
			if err != nil {
				return uniqueAsConflict(err)
			}
		} else {
			return err
		}
		return s.writeVersion(ctx, q, out.WorkspaceID, out.SpaceID, EntitySemanticMetric, id, "restore", actor, &version, func() ([]byte, error) {
			return metricSnapshot(out)
		})
	})
	return out, err
}

// ── semantic models ────────────────────────────────────────────────────────────

// CreateSemanticModel creates a model and its version 1.
func (s *Service) CreateSemanticModel(ctx context.Context, actor db.UUID, in db.CreateSemanticModelParams) (db.SemanticModel, error) {
	var out db.SemanticModel
	err := s.inTx(ctx, func(q Store) error {
		var err error
		out, err = q.CreateSemanticModel(ctx, in)
		if err != nil {
			return err
		}
		snap, err := modelSnapshot(out)
		if err != nil {
			return err
		}
		_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: out.WorkspaceID, SpaceID: out.SpaceID, EntityType: EntitySemanticModel,
			EntityID: out.ID, Version: 1, ChangeKind: "create", Snapshot: snap, AuthorID: actor,
		})
		return err
	})
	return out, err
}

// UpdateSemanticModel writes the change and one update version (none for a
// no-op). A non-nil expectedVersion rejects a stale edit.
func (s *Service) UpdateSemanticModel(ctx context.Context, actor db.UUID, in db.UpdateSemanticModelParams, expectedVersion *int32) (db.SemanticModel, bool, error) {
	var out db.SemanticModel
	changed := false
	err := s.inTx(ctx, func(q Store) error {
		current, err := q.GetSemanticModelForUpdate(ctx, db.GetSemanticModelForUpdateParams{ID: in.ID, WorkspaceID: in.WorkspaceID})
		if err != nil {
			return err
		}
		if expectedVersion != nil {
			latest, err := q.LatestContentVersion(ctx, db.LatestContentVersionParams{
				WorkspaceID: in.WorkspaceID, EntityType: EntitySemanticModel, EntityID: in.ID,
			})
			if err != nil && !errors.Is(err, db.ErrNoRows) {
				return err
			}
			currentVersion := int32(0)
			if err == nil {
				currentVersion = latest.Version
			}
			if currentVersion != *expectedVersion {
				return &VersionConflict{Current: currentVersion, UpdatedBy: current.UpdatedBy, UpdatedAt: current.UpdatedAt.Time}
			}
		}
		if !modelDiffers(current, in) {
			out = current
			return nil
		}
		out, err = q.UpdateSemanticModel(ctx, in)
		if err != nil {
			return err
		}
		next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: EntitySemanticModel, EntityID: in.ID})
		if err != nil {
			return err
		}
		snap, err := modelSnapshot(out)
		if err != nil {
			return err
		}
		_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: out.WorkspaceID, SpaceID: out.SpaceID, EntityType: EntitySemanticModel,
			EntityID: out.ID, Version: next, ChangeKind: "update", Snapshot: snap, AuthorID: actor,
		})
		changed = true
		return err
	})
	return out, changed, err
}

// ImportSemanticModel updates an existing model from a bundle and records an
// 'import' version.
func (s *Service) ImportSemanticModel(ctx context.Context, actor db.UUID, in db.UpdateSemanticModelParams) (db.SemanticModel, error) {
	var out db.SemanticModel
	err := s.inTx(ctx, func(q Store) error {
		var err error
		out, err = q.UpdateSemanticModel(ctx, in)
		if err != nil {
			return err
		}
		return s.writeVersion(ctx, q, out.WorkspaceID, out.SpaceID, EntitySemanticModel, out.ID, "import", actor, nil, func() ([]byte, error) {
			return modelSnapshot(out)
		})
	})
	return out, err
}

// DeleteSemanticModel records the last state and deletes the row.
func (s *Service) DeleteSemanticModel(ctx context.Context, actor db.UUID, workspaceID, id db.UUID) error {
	return s.inTx(ctx, func(q Store) error {
		current, err := q.GetSemanticModelForUpdate(ctx, db.GetSemanticModelForUpdateParams{ID: id, WorkspaceID: workspaceID})
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: EntitySemanticModel, EntityID: id})
		if err != nil {
			return err
		}
		snap, err := modelSnapshot(current)
		if err != nil {
			return err
		}
		if _, err := q.InsertContentVersion(ctx, db.InsertContentVersionParams{
			WorkspaceID: workspaceID, SpaceID: current.SpaceID, EntityType: EntitySemanticModel,
			EntityID: id, Version: next, ChangeKind: "delete", Snapshot: snap, AuthorID: actor,
		}); err != nil {
			return err
		}
		n, err := q.DeleteSemanticModel(ctx, db.DeleteSemanticModelParams{WorkspaceID: workspaceID, ID: id})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// RestoreSemanticModel writes a version's snapshot back or recreates a deleted
// model with its original id.
func (s *Service) RestoreSemanticModel(ctx context.Context, actor db.UUID, workspaceID, id db.UUID, version int32, newSlug *string, spaceID *db.UUID) (db.SemanticModel, error) {
	var out db.SemanticModel
	err := s.inTx(ctx, func(q Store) error {
		v, err := q.GetContentVersion(ctx, db.GetContentVersionParams{
			WorkspaceID: workspaceID, EntityType: EntitySemanticModel, EntityID: id, Version: version,
		})
		if errors.Is(err, db.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		snap, err := ParseModelSnapshot(v.Snapshot)
		if err != nil {
			return err
		}
		targetSpace := spaceIDValue(spaceID, snap.SpaceID)
		if _, err := q.GetSpace(ctx, db.GetSpaceParams{WorkspaceID: workspaceID, ID: targetSpace}); err != nil {
			if errors.Is(err, db.ErrNoRows) {
				return ErrSpaceMissing
			}
			return err
		}
		slug := snap.Slug
		if newSlug != nil && *newSlug != "" {
			slug = *newSlug
		}
		binding := uuidValue(snap.BindingID)
		owner := uuidValue(snap.OwnerUserID)

		if _, err := q.GetSemanticModelForUpdate(ctx, db.GetSemanticModelForUpdateParams{ID: id, WorkspaceID: workspaceID}); err == nil {
			out, err = q.UpdateSemanticModel(ctx, db.UpdateSemanticModelParams{
				WorkspaceID: workspaceID, ID: id, SpaceID: targetSpace, Slug: slug, Label: snap.Label,
				Description: snap.Description, Certified: snap.Certified, CatalogID: uuidValue(&snap.CatalogID),
				BindingID: binding, Definition: snap.Definition, FormatVersion: int32(snap.FormatVersion),
				OwnerUserID: owner, UpdatedBy: actor,
			})
			if err != nil {
				return uniqueAsConflict(err)
			}
		} else if errors.Is(err, db.ErrNoRows) {
			updatedBy := actor
			if !updatedBy.Valid {
				updatedBy = v.AuthorID
			}
			out, err = q.RestoreSemanticModel(ctx, db.RestoreSemanticModelParams{
				ID: id, WorkspaceID: workspaceID, SpaceID: targetSpace, Slug: slug, Label: snap.Label,
				Description: snap.Description, Certified: snap.Certified, CatalogID: uuidValue(&snap.CatalogID),
				BindingID: binding, Definition: snap.Definition, FormatVersion: int32(snap.FormatVersion),
				OwnerUserID: owner, UpdatedBy: updatedBy,
			})
			if err != nil {
				return uniqueAsConflict(err)
			}
		} else {
			return err
		}
		return s.writeVersion(ctx, q, out.WorkspaceID, out.SpaceID, EntitySemanticModel, id, "restore", actor, &version, func() ([]byte, error) {
			return modelSnapshot(out)
		})
	})
	return out, err
}

// ── helpers ─────────────────────────────────────────────────────────────────────

func (s *Service) writeVersion(ctx context.Context, q Store, workspaceID, spaceID db.UUID, entityType string, entityID db.UUID, kind string, actor db.UUID, restoredFrom *int32, snap func() ([]byte, error)) error {
	next, err := q.NextContentVersion(ctx, db.NextContentVersionParams{EntityType: entityType, EntityID: entityID})
	if err != nil {
		return err
	}
	raw, err := snap()
	if err != nil {
		return err
	}
	_, err = q.InsertContentVersion(ctx, db.InsertContentVersionParams{
		WorkspaceID: workspaceID, SpaceID: spaceID, EntityType: entityType, EntityID: entityID,
		Version: next, ChangeKind: kind, Snapshot: raw, AuthorID: actor, RestoredFrom: restoredFrom,
	})
	return err
}

func folderIfLive(ctx context.Context, q Store, workspaceID db.UUID, folder *uuid.UUID) db.UUID {
	if folder == nil {
		return db.UUID{}
	}
	id := db.UUID{Bytes: *folder, Valid: true}
	if _, err := q.GetQueryFolderByID(ctx, db.GetQueryFolderByIDParams{ID: id, WorkspaceID: workspaceID}); err != nil {
		return db.UUID{}
	}
	return id
}

func spaceIDValue(chosen *db.UUID, fallback uuid.UUID) db.UUID {
	if chosen != nil && chosen.Valid {
		return *chosen
	}
	return db.UUID{Bytes: fallback, Valid: true}
}

func uuidValue(id *uuid.UUID) db.UUID {
	if id == nil {
		return db.UUID{}
	}
	return db.UUID{Bytes: *id, Valid: true}
}

func savedQueryDiffers(cur db.SavedQuery, in db.UpdateSavedQueryParams) bool {
	return cur.Name != in.Name || cur.Sql != in.Sql || cur.Slug != in.Slug ||
		!sameUUID(cur.FolderID, in.FolderID) || !sameUUID(cur.SpaceID, in.SpaceID) ||
		!sameUUID(cur.TargetBindingID, in.TargetBindingID) || !sameStringPtr(cur.TargetSchema, in.TargetSchema) ||
		!reflect.DeepEqual(normalizeParameters(storedParameters(cur.Parameters)), normalizeParameters(storedParameters(in.Parameters)))
}

func metricDiffers(cur db.SemanticMetric, in db.UpdateSemanticMetricParams) bool {
	return cur.Slug != in.Slug || cur.Label != in.Label || cur.Description != in.Description ||
		cur.Certified != in.Certified || !sameUUID(cur.SpaceID, in.SpaceID) ||
		!sameUUID(cur.CatalogID, in.CatalogID) || !sameStrings(cur.Namespace, in.Namespace) ||
		cur.TableName != in.TableName || !sameUUID(cur.BindingID, in.BindingID) ||
		!bytes.Equal(cur.Definition, in.Definition) || cur.FormatVersion != in.FormatVersion ||
		!sameUUID(cur.OwnerUserID, in.OwnerUserID)
}

func modelDiffers(cur db.SemanticModel, in db.UpdateSemanticModelParams) bool {
	return cur.Slug != in.Slug || cur.Label != in.Label || cur.Description != in.Description ||
		cur.Certified != in.Certified || !sameUUID(cur.SpaceID, in.SpaceID) ||
		!sameUUID(cur.CatalogID, in.CatalogID) || !sameUUID(cur.BindingID, in.BindingID) ||
		!sameModelDefinition(cur.Definition, in.Definition) || cur.FormatVersion != in.FormatVersion ||
		!sameUUID(cur.OwnerUserID, in.OwnerUserID)
}

// sameModelDefinition compares two stored model definitions semantically:
// PostgreSQL returns jsonb with its own key order and spacing, so a byte
// comparison would report a change for an unchanged definition.
func sameModelDefinition(a, b []byte) bool {
	var ma, mb semantic.Model
	if json.Unmarshal(a, &ma) != nil || json.Unmarshal(b, &mb) != nil {
		return false
	}
	return reflect.DeepEqual(ma, mb)
}

func sameUUID(a, b db.UUID) bool {
	if a.Valid != b.Valid {
		return false
	}
	return !a.Valid || a.Bytes == b.Bytes
}

func sameStringPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func uniqueAsConflict(err error) error {
	if pgErr, ok := db.AsPGError(err); ok && pgErr.Code == "23505" {
		return ErrNameConflict
	}
	return err
}
