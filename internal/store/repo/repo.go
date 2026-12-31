package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/db"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// Repo is the GORM-backed store for the domains migrated off sqlc. Embedding
// the per-domain stores lets one value satisfy the narrow interfaces of the
// services that need several of them.
var _ db.Querier = (*Repo)(nil)

type Repo struct {
	*Users
	*Providers
	*Sessions
	*APIKeys
	*Teams
	*Agents
	*Webhooks
	// enqueue records a durable notification in the writer's transaction
	// (ADR 0022); nil when no shared layer is configured.
	enqueue func(tx *gorm.DB, channel, payload string) error
	// searchBuilds makes the searches of one scope share its index rebuild
	// (ADR 0023).
	searchBuilds singleflight.Group
	// vocabularies keep each scope's distinct terms in memory for the fuzzy
	// fallback of a search (ADR 0023).
	vocabularies vocabularies
	// externalDataPolicies reports whether an external OPA governs
	// (BALEIA_DATA_POLICIES=external): every catalog is withheld from federated
	// engines that do not ask an OPA. Nil means no.
	externalDataPolicies func() bool
}

// Option configures a Repo when it is built.
type Option func(*Repo)

// WithDataPoliciesExternal tells the stores whether an external OPA governs
// (BALEIA_DATA_POLICIES=external). Pass it to New so every transaction the
// Repo opens and every store it builds carry the mode too.
func WithDataPoliciesExternal(external func() bool) Option {
	return func(r *Repo) { r.externalDataPolicies = external }
}

// SetEnqueue wires the durable notification hook. Call it once, at startup.
func (r *Repo) SetEnqueue(fn func(tx *gorm.DB, channel, payload string) error) { r.enqueue = fn }

// enqueueTx records a notification in tx when a hook is set. A failed insert
// fails the surrounding transaction, so a write never commits without its
// notification (PostgreSQL aborts the transaction; returning the error keeps
// the same contract on MySQL/MariaDB).
func (r *Repo) enqueueTx(tx *gorm.DB, channel, payload string) error {
	if r.enqueue == nil {
		return nil
	}
	return r.enqueue(tx, channel, payload)
}

// New builds every domain store over one connection.
func New(db *gorm.DB, opts ...Option) *Repo {
	r := &Repo{
		Users:     NewUsers(db),
		Providers: NewProviders(db),
		Sessions:  NewSessions(db),
		APIKeys:   NewAPIKeys(db),
		Teams:     NewTeams(db),
		Agents:    NewAgents(db),
		Webhooks:  NewWebhooks(db),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// tx returns a store bound to tx that carries the options of r.
func (r *Repo) tx(tx *gorm.DB) *Repo {
	out := New(tx)
	out.externalDataPolicies = r.externalDataPolicies
	return out
}

// externalDataPoliciesOn reports whether an external OPA governs.
func (r *Repo) externalDataPoliciesOn() bool {
	return r.externalDataPolicies != nil && r.externalDataPolicies()
}

// dataPoliciesStore returns a data policy store that carries the Repo's mode.
func (r *Repo) dataPoliciesStore() *DataPolicies {
	dp := NewDataPolicies(r.Users.db)
	dp.SetDataPoliciesExternal(r.externalDataPolicies)
	return dp
}

// policiedWithheld reports the catalogs the published revision holds policies
// for, and every catalog when it cannot be read.
func (r *Repo) policiedWithheld(ctx context.Context) func(uuid.UUID) bool {
	published, err := r.dataPoliciesStore().publishedCatalogs(ctx)
	if err != nil {
		r.Users.db.Logger.Warn(ctx, "the published data policies cannot be read; catalogs are withheld from engines that do not apply them: %v", err)
		return func(uuid.UUID) bool { return true }
	}
	return func(id uuid.UUID) bool { return published[id] }
}
