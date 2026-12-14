package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/maltzsama/baleia/internal/connections"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/identity/account"
	"github.com/maltzsama/baleia/internal/identity/apikeys"
	identityldap "github.com/maltzsama/baleia/internal/identity/ldap"
	"github.com/maltzsama/baleia/internal/identity/login"
	"github.com/maltzsama/baleia/internal/identity/oidclogin"
	"github.com/maltzsama/baleia/internal/identity/passwordreset"
	"github.com/maltzsama/baleia/internal/identity/providers"
	"github.com/maltzsama/baleia/internal/identity/session"
	"github.com/maltzsama/baleia/internal/identity/setup"
	"github.com/maltzsama/baleia/internal/identity/users"
	"github.com/maltzsama/baleia/internal/mail"
	"github.com/maltzsama/baleia/internal/store/repo"
)

// AuthHandlers serves sign-in, sessions, users, API keys and identity providers (#365).
type AuthHandlers struct {
	*core
	// loginDelay slows repeated login failures per account (#51).
	loginDelayStore *LoginDelay
	loginDelayOnce  sync.Once
	// mailer sends password-reset and invite e-mails (#51) localized by the
	// recipient's preference (#67). Tests inject a fake so the paths run
	// without an SMTP server.
	mailer MailSender
	// oidc runs the OIDC authorization-code login (#278).
	oidc *oidclogin.Service
	// logins verifies passwords and directory binds (#51, #255).
	logins *login.Service
	// sessions issues, rotates and ends sign-in sessions (#51).
	sessions *session.Service
	// resets runs the e-mailed password reset (#51).
	resets *passwordreset.Service
	// providers manages the OIDC and LDAP identity providers (#280, #286).
	providers *providers.Service
	// apiKeys manages personal API keys (#276).
	apiKeys *apikeys.Service
	// users administers accounts (#258).
	users *users.Service
	// accounts is the signed-in user's own account.
	accounts *account.Service
	// setup creates the first administrator.
	setup *setup.Service
	// prober probes a provider configuration without persisting anything
	// (#286); tests give a fake so the handler runs without a network.
	prober identityProviderProber
}

// identityProviderProber checks a provider configuration end to end.
type identityProviderProber interface {
	Probe(ctx context.Context, cfg providerConfig, testUsername string) IdentityProviderTestResult
}

// networkProber reaches the provider over the network, through the dialer.
type networkProber struct{ dialer *connections.Dialer }

func (p networkProber) Probe(ctx context.Context, cfg providerConfig, testUsername string) IdentityProviderTestResult {
	return defaultIdentityProviderProbe(ctx, p.dialer, cfg, testUsername)
}

func newAuthHandlers(c *core) *AuthHandlers {
	a := &AuthHandlers{
		core:     c,
		prober:   networkProber{dialer: c.dialer},
		sessions: newSessions(c),
	}
	if c.store != nil {
		r := repo.New(c.store)
		a.setup = setup.New(r, r.TxSetup, c.settings.Auth.PasswordCost)
	} else {
		a.setup = setup.New(c.queries, func(ctx context.Context, fn func(setup.Store) error) error {
			return c.inTx(ctx, func(q db.Querier) error { return fn(q) })
		}, c.settings.Auth.PasswordCost)
	}
	a.logins = newLogins(c, login.LDAP{Dialer: ldapDialer(c.dialer)})
	if c.store != nil {
		a.apiKeys = apikeys.New(repo.NewAPIKeys(c.store))
	} else {
		a.apiKeys = apikeys.New(c.queries)
	}
	if c.store != nil {
		pr := repo.NewProviders(c.store)
		a.providers = providers.New(pr, pr.Tx)
	} else {
		a.providers = providers.New(c.queries, func(ctx context.Context, fn func(providers.TxStore) error) error {
			return c.inTx(ctx, func(q db.Querier) error { return fn(q) })
		})
	}
	var accountStore account.Store = c.queries
	if c.store != nil {
		accountStore = repo.NewUsers(c.store)
	}
	a.accounts = account.New(accountStore, a.sessions, account.Config{
		PasswordCost:      c.settings.Auth.PasswordCost,
		MinPasswordLength: minPasswordLength,
	})
	a.oidc = c.oidcLogin
	if a.oidc == nil {
		if c.store != nil {
			r := repo.New(c.store)
			a.oidc = oidclogin.New(r, r, c.keyring, oidclogin.DiscoverIssuer(oidcHTTPClient(c.dialer)), oidclogin.Config{
				PublicURL: c.settings.Mail.PublicURL,
				CacheTTL:  time.Hour,
				Logger:    c.logger,
			})
		} else {
			a.oidc = oidclogin.New(c.queries, c.queries, c.keyring, oidclogin.DiscoverIssuer(oidcHTTPClient(c.dialer)), oidclogin.Config{
				PublicURL: c.settings.Mail.PublicURL,
				CacheTTL:  time.Hour,
				Logger:    c.logger,
			})
		}
	}
	var userStore users.Store
	var userTx users.Tx
	if c.store != nil {
		ur := repo.NewUsers(c.store)
		userStore, userTx = ur, ur.Tx
	} else {
		userStore = c.queries
		userTx = func(ctx context.Context, fn func(users.TxStore) error) error {
			return c.inTx(ctx, func(q db.Querier) error { return fn(q) })
		}
	}
	a.users = users.New(userStore, userTx, groupMailer{a}, a.sessions, users.Config{
		PublicURL:     c.settings.Mail.PublicURL,
		DefaultLocale: c.settings.Mail.DefaultLocale,
		PasswordCost:  c.settings.Auth.PasswordCost,
		Logger:        c.logger,
	})
	if c.store != nil {
		a.resets = passwordreset.New(repo.NewUsers(c.store), groupMailer{a}, a.sessions, passwordreset.Config{
			PublicURL:     c.settings.Mail.PublicURL,
			DefaultLocale: c.settings.Mail.DefaultLocale,
			TokenTTL:      c.settings.Auth.ResetTTL,
			PasswordCost:  c.settings.Auth.PasswordCost,
			Logger:        c.logger,
		})
	} else {
		a.resets = passwordreset.New(c.queries, groupMailer{a}, a.sessions, passwordreset.Config{
			PublicURL:     c.settings.Mail.PublicURL,
			DefaultLocale: c.settings.Mail.DefaultLocale,
			TokenTTL:      c.settings.Auth.ResetTTL,
			PasswordCost:  c.settings.Auth.PasswordCost,
			Logger:        c.logger,
		})
	}
	if c.store != nil {
		c.serviceAccounts = repo.NewServiceAccounts(c.store)
	} else {
		c.serviceAccounts = c.queries
	}
	return a
}

// newSessions builds the session service over the core's database and settings.
func newSessions(c *core) *session.Service {
	if c.store != nil {
		return session.New(repo.NewSessions(c.store), repo.NewUsers(c.store), session.Config{
			JWTSecret:  c.settings.Auth.JWTSecret,
			AccessTTL:  c.settings.Auth.AccessTTL,
			RefreshTTL: c.settings.Auth.RefreshTTL,
			Logger:     c.logger,
		})
	}
	return session.New(c.queries, c.queries, session.Config{
		JWTSecret:  c.settings.Auth.JWTSecret,
		AccessTTL:  c.settings.Auth.AccessTTL,
		RefreshTTL: c.settings.Auth.RefreshTTL,
		Logger:     c.logger,
	})
}

// groupMailer sends through the group's mailer as it is when the mail goes
// out, so a mailer set after construction (tests) is the one used.
type groupMailer struct{ a *AuthHandlers }

func (m groupMailer) Send(ctx context.Context, to, locale string, template mail.Template, data map[string]any) error {
	return m.a.mailSender().Send(ctx, to, locale, template, data)
}

// oidcHTTPClient is the client identity providers are reached with: nil
// without a dialer, which makes a discovery fail instead of going out
// unchecked.
func oidcHTTPClient(d *connections.Dialer) *http.Client {
	if d == nil {
		return nil
	}
	return d.HTTPClient(idpClientTimeout)
}

// ldapDialer is the dialer directory servers are reached with: nil, which
// refuses every dial, without one. A nil *connections.Dialer must not become a
// non-nil interface.
func ldapDialer(d *connections.Dialer) identityldap.Dialer {
	if d == nil {
		return nil
	}
	return d
}

// newLogins builds the credential verifier over the core's database; tests
// pass a fake directory.
func newLogins(c *core, directory login.Directory) *login.Service {
	var store login.Store = c.queries
	if c.store != nil {
		store = repo.New(c.store)
	}
	return login.New(c.logger, store, directory, c.keyring, c.settings.Auth.PasswordCost)
}
