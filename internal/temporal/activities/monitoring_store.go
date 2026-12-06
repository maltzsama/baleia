package activities

import (
	"context"
	"time"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/monitoring"
)

// monitoringStore is the monitoring and maintenance persistence the worker
// needs: the narrow monitoring service store plus the snapshot, health, run and
// binding writes it shares with sqlc. *repo.Repo implements it (#773).
type monitoringStore interface {
	monitoring.Store
	UpsertTrinoQuerySnapshot(ctx context.Context, arg db.UpsertTrinoQuerySnapshotParams) (db.TrinoQuerySnapshot, error)
	SetTrinoQueryProfile(ctx context.Context, arg db.SetTrinoQueryProfileParams) error
	InsertClusterSnapshot(ctx context.Context, arg db.InsertClusterSnapshotParams) (db.ClusterSnapshot, error)
	ListTableHealthCatalogs(ctx context.Context, restKinds, engineKinds []string) ([]db.ListEnabledIcebergCatalogsRow, error)
	ListTableMaintenancePolicies(ctx context.Context, catalogID db.UUID) ([]db.TableMaintenancePolicy, error)
	ListSnapshotTablesWithColumns(ctx context.Context, catalogID db.UUID) ([]db.SnapshotTable, error)
	UpsertTableHealthSnapshot(ctx context.Context, arg db.UpsertTableHealthSnapshotParams) (db.TableHealthSnapshot, error)
	GetCatalogConnectionByID(ctx context.Context, id db.UUID) (db.CatalogConnection, error)
	ListManagedMaintenancePolicies(ctx context.Context, catalogID db.UUID) ([]db.TableMaintenancePolicy, error)
	GetMaintenanceRun(ctx context.Context, id db.UUID) (db.MaintenanceRun, error)
	GetBinding(ctx context.Context, id db.UUID) (db.CatalogBinding, error)
	SetMaintenanceRunAttempts(ctx context.Context, arg db.SetMaintenanceRunAttemptsParams) error
}

// clusterPruner removes cluster samples past their retention; *repo.Repo
// implements it. It is asked for apart from monitoringStore so a store without
// it still polls.
type clusterPruner interface {
	DeleteClusterSnapshotsBefore(ctx context.Context, before time.Time) (int64, error)
}

// monitoring returns the GORM store.
func (a *Activities) monitoring() monitoringStore {
	s, ok := a.store.(monitoringStore)
	if !ok {
		return nil
	}
	return s
}
