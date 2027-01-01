package repo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/datapolicy"
	"github.com/maltzsama/baleia/internal/store/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GetRego returns a catalog's hosted Rego draft, or datapolicy.ErrNotFound.
func (r *DataPolicies) GetRego(ctx context.Context, catalogID uuid.UUID) (datapolicy.RegoDraft, error) {
	var row model.DataPolicyRego
	err := r.db.WithContext(ctx).Where("catalog_id = ?", catalogID.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return datapolicy.RegoDraft{}, datapolicy.ErrNotFound
	}
	if err != nil {
		return datapolicy.RegoDraft{}, err
	}
	return fromRegoRow(row)
}

// SaveRego stores a catalog's Rego draft and marks it pending; the worker
// checks it next. It fails with datapolicy.ErrVersionConflict when another
// save landed first (draft.Version names the version read, zero for a first
// save). The previous validation is cleared because the text changed.
func (r *DataPolicies) SaveRego(ctx context.Context, d datapolicy.RegoDraft) (datapolicy.RegoDraft, error) {
	var out datapolicy.RegoDraft
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing model.DataPolicyRego
		err := tx.Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
			Where("catalog_id = ?", d.CatalogID.String()).First(&existing).Error
		d.Validation, d.Errors = datapolicy.ValidationPending, []datapolicy.RegoError{}
		if d.UpdatedAt.IsZero() {
			d.UpdatedAt = time.Now().UTC()
		}
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			if d.Version != 0 {
				return datapolicy.ErrVersionConflict
			}
			d.Version = 1
			d.Generation = uuid.NewString()
			row, err := toRegoRow(d)
			if err != nil {
				return err
			}
			if err := tx.Create(&row).Error; err != nil {
				if errors.Is(err, gorm.ErrDuplicatedKey) {
					return datapolicy.ErrVersionConflict
				}
				return err
			}
			out, err = fromRegoRow(row)
			return err
		case err != nil:
			return err
		default:
			if d.Version != existing.Version {
				return datapolicy.ErrVersionConflict
			}
			d.Version = existing.Version + 1
			d.Generation = existing.Generation
			row, err := toRegoRow(d)
			if err != nil {
				return err
			}
			res := tx.Model(&model.DataPolicyRego{}).
				Where("catalog_id = ? AND version = ?", d.CatalogID.String(), existing.Version).
				Updates(map[string]any{
					"package": row.Package, "policy": row.Policy, "tests": row.Tests,
					"test_user": row.TestUser, "protected_schema": row.ProtectedSchema, "protected_table": row.ProtectedTable,
					"validation": row.Validation, "rego_allow": row.RegoAllow, "errors": row.Errors,
					"version": row.Version, "updated_by": row.UpdatedBy, "updated_at": row.UpdatedAt,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return datapolicy.ErrVersionConflict
			}
			out, err = fromRegoRow(row)
			return err
		}
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return datapolicy.RegoDraft{}, err
	}
	return out, nil
}

// DeleteRego discards a catalog's Rego draft, so the catalog returns to the
// form.
func (r *DataPolicies) DeleteRego(ctx context.Context, catalogID uuid.UUID) error {
	return r.db.WithContext(ctx).Where("catalog_id = ?", catalogID.String()).Delete(&model.DataPolicyRego{}).Error
}

// RecordRegoValidation stores the worker's outcome for a draft generation and
// version. A save that landed meanwhile, or a delete followed by a re-save,
// makes it a no-op: the newer text is checked on its own.
func (r *DataPolicies) RecordRegoValidation(ctx context.Context, catalogID uuid.UUID, version int64, validation datapolicy.Validation, errs []datapolicy.RegoError, allow bool, generation string) error {
	if errs == nil {
		errs = []datapolicy.RegoError{}
	}
	raw, err := json.Marshal(errs)
	if err != nil {
		return fmt.Errorf("encode rego errors: %w", err)
	}
	return r.db.WithContext(ctx).Model(&model.DataPolicyRego{}).
		Where("catalog_id = ? AND version = ? AND generation = ?", catalogID.String(), version, generation).
		Updates(map[string]any{"validation": string(validation), "errors": model.JSON(raw), "rego_allow": allow}).Error
}

// DeleteByCatalog removes every form policy of a catalog: publishing its Rego
// replaces them (ADR 0034: a catalog uses the form or Rego, not both).
func (r *DataPolicies) DeleteByCatalog(ctx context.Context, catalogID uuid.UUID) error {
	return r.db.WithContext(ctx).Where("catalog_id = ?", catalogID.String()).Delete(&model.DataPolicy{}).Error
}

func toRegoRow(d datapolicy.RegoDraft) (model.DataPolicyRego, error) {
	errs := d.Errors
	if errs == nil {
		errs = []datapolicy.RegoError{}
	}
	raw, err := json.Marshal(errs)
	if err != nil {
		return model.DataPolicyRego{}, fmt.Errorf("encode rego errors: %w", err)
	}
	validation := d.Validation
	if validation == "" {
		validation = datapolicy.ValidationPending
	}
	return model.DataPolicyRego{
		CatalogID:       model.UUID(d.CatalogID.String()),
		Package:         model.Text(d.Package),
		Policy:          d.Policy,
		Tests:           d.Tests,
		TestUser:        model.Text(d.TestUser),
		ProtectedSchema: model.Text(d.ProtectedSchema),
		ProtectedTable:  model.Text(d.ProtectedTable),
		Validation:      model.Text(validation),
		RegoAllow:       d.RegoAllow,
		Errors:          model.JSON(raw),
		Generation:      d.Generation,
		Version:         d.Version,
		UpdatedBy:       model.UUID(d.UpdatedBy.String()),
		UpdatedAt:       d.UpdatedAt,
	}, nil
}

func fromRegoRow(row model.DataPolicyRego) (datapolicy.RegoDraft, error) {
	catalogID, err := uuid.Parse(string(row.CatalogID))
	if err != nil {
		return datapolicy.RegoDraft{}, fmt.Errorf("data policy rego %s: %w", row.CatalogID, err)
	}
	updatedBy, err := uuid.Parse(string(row.UpdatedBy))
	if err != nil {
		return datapolicy.RegoDraft{}, fmt.Errorf("data policy rego %s author: %w", row.CatalogID, err)
	}
	errs := []datapolicy.RegoError{}
	if len(row.Errors) > 0 {
		if err := json.Unmarshal(row.Errors, &errs); err != nil {
			return datapolicy.RegoDraft{}, fmt.Errorf("decode rego errors: %w", err)
		}
	}
	return datapolicy.RegoDraft{
		CatalogID: catalogID, Package: string(row.Package), Policy: row.Policy, Tests: row.Tests,
		TestUser: string(row.TestUser), ProtectedSchema: string(row.ProtectedSchema), ProtectedTable: string(row.ProtectedTable),
		Validation: datapolicy.Validation(row.Validation), Errors: errs, RegoAllow: row.RegoAllow, Version: row.Version,
		Generation: row.Generation, UpdatedBy: updatedBy, UpdatedAt: row.UpdatedAt.UTC(),
	}, nil
}
