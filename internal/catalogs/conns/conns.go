// Package conns stores catalog connections (#360): it lists the ones a user
// may see, creates, updates and deletes them. The caller checks access and
// builds the stored columns, sealing the credentials with the keyring.
package conns

import (
	"context"
	"errors"

	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/engines/manage"
)

// Store reads and writes connections, and lists engines to tell which
// connections back one; *repo.Repo implements it.
type Store interface {
	ListVisibleCatalogConnections(ctx context.Context, arg db.ListVisibleCatalogConnectionsParams) ([]db.CatalogConnection, error)
	CreateCatalogConnection(ctx context.Context, arg db.CreateCatalogConnectionParams) (db.CatalogConnection, error)
	UpdateCatalogConnection(ctx context.Context, arg db.UpdateCatalogConnectionParams) (db.CatalogConnection, error)
	DeleteCatalogConnection(ctx context.Context, id db.UUID) error
	CatalogConnectionBacksEngine(ctx context.Context, id db.UUID) (bool, error)
	CatalogConnectionFeedsEngine(ctx context.Context, id db.UUID) (bool, error)
}

var (
	// ErrNameTaken: another connection has the name.
	ErrNameTaken = errors.New("a connection with this name already exists")
	// ErrBacksEngine: an engine runs on the connection.
	ErrBacksEngine = errors.New("an engine runs on this connection; delete the engine first")
	// ErrFeedsEngine: an engine uses the connection's catalogs (ADR 0032).
	ErrFeedsEngine = errors.New("an engine uses the catalogs of this connection; delete the engine first")
)

// Service manages connections.
type Service struct{ store Store }

// New builds the service.
func New(store Store) *Service { return &Service{store: store} }

// List returns every connection to an admin, and to anyone else the ones
// they may see.
func (s *Service) List(ctx context.Context, userID db.UUID, admin bool) ([]db.CatalogConnection, error) {
	return s.store.ListVisibleCatalogConnections(ctx, db.ListVisibleCatalogConnectionsParams{IsAdmin: admin, UserID: userID})
}

// Create stores a connection.
func (s *Service) Create(ctx context.Context, arg db.CreateCatalogConnectionParams) (db.CatalogConnection, error) {
	c, err := s.store.CreateCatalogConnection(ctx, arg)
	if isUniqueViolation(err) {
		return db.CatalogConnection{}, ErrNameTaken
	}
	return c, err
}

// Update changes a connection; nil fields keep their value. A name another
// connection has is ErrNameTaken.
func (s *Service) Update(ctx context.Context, arg db.UpdateCatalogConnectionParams) (db.CatalogConnection, error) {
	c, err := s.store.UpdateCatalogConnection(ctx, arg)
	if isUniqueViolation(err) {
		return db.CatalogConnection{}, ErrNameTaken
	}
	return c, err
}

// isUniqueViolation reports a unique index violation; the name is the only
// unique column a write can collide on.
func isUniqueViolation(err error) bool {
	pgErr, ok := db.AsPGError(err)
	return ok && pgErr.Code == "23505"
}

// Delete removes a connection and, by cascade, its catalogs. A connection
// an engine runs on is ErrBacksEngine, and one whose catalogs an engine uses
// is ErrFeedsEngine. The engine is looked up rather than
// read from the violated constraint's name, which MySQL and MariaDB do not
// report and other references to the connection share.
func (s *Service) Delete(ctx context.Context, id db.UUID) error {
	err := s.store.DeleteCatalogConnection(ctx, id)
	if !manage.IsFKViolation(err) {
		return err
	}
	backs, lookupErr := s.store.CatalogConnectionBacksEngine(ctx, id)
	if lookupErr != nil {
		return errors.Join(err, lookupErr)
	}
	if backs {
		return ErrBacksEngine
	}
	feeds, lookupErr := s.store.CatalogConnectionFeedsEngine(ctx, id)
	if lookupErr != nil {
		return errors.Join(err, lookupErr)
	}
	if feeds {
		return ErrFeedsEngine
	}
	return err
}
