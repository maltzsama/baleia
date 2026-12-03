package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/auth"
	identityldap "github.com/maltzsama/baleia/internal/identity/ldap"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

func fakeIDPProbe(_ context.Context, _ providerConfig, _ string) IdentityProviderTestResult {
	return idpTestResult(idpCheck{name: "fake", status: idpCheckOK})
}

// addDirectoryUser links a directory user to the provider through the store.
func addDirectoryUser(t *testing.T, h *API, apID openapi_types.UUID) {
	t.Helper()
	providerID := model.UUID(apID.String())
	externalID := model.Text("ext-1")
	if err := h.store.Create(&model.User{
		ID: model.UUID(repo.NewUUID()), Name: "dir user", Email: "dir@example.test",
		AuthProvider: "oidc", AuthProviderID: &providerID, ExternalID: &externalID,
	}).Error; err != nil {
		t.Fatal(err)
	}
}

func createOIDCProvider(t *testing.T, h *API) IdentityProviderDetail {
	t.Helper()
	resp, err := h.CreateIdentityProvider(idpAdminCtx(), CreateIdentityProviderRequestObject{Body: &CreateIdentityProviderRequest{
		Name: "okta", Type: IdentityProviderTypeOidc, Oidc: validOIDCConfig(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	created, ok := resp.(CreateIdentityProvider201JSONResponse)
	if !ok {
		t.Fatalf("create = %T", resp)
	}
	return IdentityProviderDetail(created)
}

// TestIdP_PatchKeepsSecret: a PATCH that omits client_secret keeps the stored
// value and only changes the fields that were sent.
func TestIdP_PatchKeepsSecret(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	detail := createOIDCProvider(t, h)

	issuer := "https://other.example.test"
	name := "renamed"
	got, err := h.UpdateIdentityProvider(idpAdminCtx(), UpdateIdentityProviderRequestObject{
		Id: detail.Id,
		Body: &UpdateIdentityProviderRequest{
			Name: &name,
			Oidc: &UpdateOIDCConfig{IssuerUrl: &issuer},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	updated, ok := got.(UpdateIdentityProvider200JSONResponse)
	if !ok {
		t.Fatalf("patch = %T", got)
	}
	if updated.Name != "renamed" || updated.Oidc == nil || updated.Oidc.IssuerUrl == nil || *updated.Oidc.IssuerUrl != issuer {
		t.Fatalf("updated = %+v", updated)
	}
	if !updated.HasClientSecret {
		t.Error("has_client_secret = false after a patch that omitted the secret")
	}

	ap, err := h.queries.GetAuthProviderByID(context.Background(), mustUUID(t, detail.Id.String()))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := auth.OpenOIDCConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClientSecret != "oidc-client-secret" {
		t.Errorf("stored secret = %q, want the original", cfg.ClientSecret)
	}
}

// TestIdP_LDAPCAPem: the CA bundle of a directory with a private certificate
// is stored on create, shown back, kept by an update that omits it and
// cleared by an empty one.
func TestIdP_LDAPCAPem(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	ca := ldapTestCAPEM(t)
	cfg := validLDAPConfig()
	cfg.CaPem = &ca
	resp, err := h.CreateIdentityProvider(idpAdminCtx(), CreateIdentityProviderRequestObject{Body: &CreateIdentityProviderRequest{
		Name: "corp-ldap", Type: IdentityProviderTypeLdap, Ldap: cfg,
	}})
	if err != nil {
		t.Fatal(err)
	}
	created, ok := resp.(CreateIdentityProvider201JSONResponse)
	if !ok {
		t.Fatalf("create = %T", resp)
	}
	if created.Ldap == nil || created.Ldap.CaPem == nil || *created.Ldap.CaPem != ca {
		t.Fatalf("created ldap = %+v, want the CA bundle back", created.Ldap)
	}
	stored := func() string {
		t.Helper()
		ap, err := h.queries.GetAuthProviderByID(context.Background(), mustUUID(t, created.Id.String()))
		if err != nil {
			t.Fatal(err)
		}
		c, err := identityldap.OpenConfig(h.keyring, idString(ap.ID), ap.ConfigEnc)
		if err != nil {
			t.Fatal(err)
		}
		return c.CAPem
	}
	if got := stored(); got != ca {
		t.Fatalf("stored ca_pem = %q, want the bundle", got)
	}

	update := func(ldap UpdateLDAPConfig) {
		t.Helper()
		got, err := h.UpdateIdentityProvider(idpAdminCtx(), UpdateIdentityProviderRequestObject{
			Id: created.Id, Body: &UpdateIdentityProviderRequest{Ldap: &ldap},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.(UpdateIdentityProvider200JSONResponse); !ok {
			t.Fatalf("update = %T", got)
		}
	}
	filter := "(mail={{username}})"
	update(UpdateLDAPConfig{UserFilter: &filter})
	if got := stored(); got != ca {
		t.Errorf("an update without ca_pem changed it to %q", got)
	}
	empty := ""
	update(UpdateLDAPConfig{CaPem: &empty})
	if got := stored(); got != "" {
		t.Errorf("an empty ca_pem left %q", got)
	}
}

// ldapTestCAPEM returns a throwaway self-signed CA in PEM form.
func ldapTestCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "baleia-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// TestIdP_DeleteWithUsers409: a provider with linked users cannot be deleted
// without the explicit suspension flag.
func TestIdP_DeleteWithUsers409(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	detail := createOIDCProvider(t, h)
	addDirectoryUser(t, h, detail.Id)

	// The admin list/detail reports how many users are linked (#265).
	gotDetail, err := h.GetIdentityProvider(idpAdminCtx(), GetIdentityProviderRequestObject{Id: detail.Id})
	if err != nil {
		t.Fatal(err)
	}
	if d, ok := gotDetail.(GetIdentityProvider200JSONResponse); !ok || d.LinkedUsers != 1 {
		t.Fatalf("detail = %#v, want linked_users=1", gotDetail)
	}

	got, err := h.DeleteIdentityProvider(idpAdminCtx(), DeleteIdentityProviderRequestObject{Id: detail.Id})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(DeleteIdentityProvider409JSONResponse); !ok {
		t.Fatalf("delete = %T, want 409", got)
	}
}

// TestIdP_DeleteSuspends: with suspend_users=true the linked users are
// suspended and detached before the provider row is removed.
func TestIdP_DeleteSuspends(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	detail := createOIDCProvider(t, h)
	addDirectoryUser(t, h, detail.Id)

	suspend := true
	got, err := h.DeleteIdentityProvider(idpAdminCtx(), DeleteIdentityProviderRequestObject{
		Id: detail.Id, Params: DeleteIdentityProviderParams{SuspendUsers: &suspend},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.(DeleteIdentityProvider204Response); !ok {
		t.Fatalf("delete = %T, want 204", got)
	}

	gdb := h.store
	var user model.User
	if err := gdb.Where("email = ?", "dir@example.test").First(&user).Error; err != nil {
		t.Fatal(err)
	}
	if string(user.Status) != auth.StatusSuspended || string(user.AuthProvider) != "local" {
		t.Errorf("user = %s/%s, want suspended/local", user.Status, user.AuthProvider)
	}

	var n int64
	if err := gdb.Model(&model.AuthProvider{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("auth_providers rows = %d, want 0", n)
	}
}

// TestIdP_TransientTestPersistsNothing: an unsaved configuration is probed and
// discarded.
func TestIdP_TransientTestPersistsNothing(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	h.prober = proberFunc(fakeIDPProbe)

	got, err := h.TestIdentityProviderTransient(idpAdminCtx(), TestIdentityProviderTransientRequestObject{
		Body: &TestIdentityProviderRequest{Type: IdentityProviderTypeOidc, Oidc: validOIDCConfig()},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := got.(TestIdentityProviderTransient200JSONResponse)
	if !ok {
		t.Fatalf("transient test = %T", got)
	}
	if !result.Ok || len(result.Checks) == 0 {
		t.Fatalf("result = %+v", result)
	}

	var n int64
	if err := h.store.Model(&model.AuthProvider{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("auth_providers rows = %d, want 0", n)
	}
}

// TestIdP_TestStoredProvider: the stored probe loads the sealed config and
// returns a check list without writing.
func TestIdP_TestStoredProvider(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	h.prober = proberFunc(fakeIDPProbe)
	detail := createOIDCProvider(t, h)

	got, err := h.TestIdentityProvider(idpAdminCtx(), TestIdentityProviderRequestObject{Id: detail.Id})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := got.(TestIdentityProvider200JSONResponse)
	if !ok {
		t.Fatalf("stored test = %T", got)
	}
	if !result.Ok {
		t.Fatalf("result = %+v", result)
	}
}

// TestIdP_MutationsNonAdmin403: the new admin operations refuse a member.
func TestIdP_MutationsNonAdmin403(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	ctx := idpMemberCtx()
	id := openapi_types.UUID(uuid.New())

	if got, _ := h.UpdateIdentityProvider(ctx, UpdateIdentityProviderRequestObject{Id: id, Body: &UpdateIdentityProviderRequest{}}); !isUpdate403(got) {
		t.Errorf("patch = %T, want 403", got)
	}
	if got, _ := h.DeleteIdentityProvider(ctx, DeleteIdentityProviderRequestObject{Id: id}); !isDelete403(got) {
		t.Errorf("delete = %T, want 403", got)
	}
	if got, _ := h.TestIdentityProvider(ctx, TestIdentityProviderRequestObject{Id: id}); !isTest403(got) {
		t.Errorf("test = %T, want 403", got)
	}
	if got, _ := h.TestIdentityProviderTransient(ctx, TestIdentityProviderTransientRequestObject{Body: &TestIdentityProviderRequest{Type: IdentityProviderTypeOidc, Oidc: validOIDCConfig()}}); !isTransient403(got) {
		t.Errorf("transient = %T, want 403", got)
	}
}

func isUpdate403(v UpdateIdentityProviderResponseObject) bool {
	_, ok := v.(UpdateIdentityProvider403JSONResponse)
	return ok
}

func isDelete403(v DeleteIdentityProviderResponseObject) bool {
	_, ok := v.(DeleteIdentityProvider403JSONResponse)
	return ok
}

func isTest403(v TestIdentityProviderResponseObject) bool {
	_, ok := v.(TestIdentityProvider403JSONResponse)
	return ok
}

func isTransient403(v TestIdentityProviderTransientResponseObject) bool {
	_, ok := v.(TestIdentityProviderTransient403JSONResponse)
	return ok
}

// TestIdP_TransientTestOfAStoredProvider: a draft of a stored provider is
// probed with the stored secret when it leaves the secret empty, never sends
// that secret to a destination the draft moved to, and writes nothing (#1261).
func TestIdP_TransientTestOfAStoredProvider(t *testing.T) {
	t.Parallel()
	h := idpTestHandlers(t)
	var probed []providerConfig
	h.prober = proberFunc(func(_ context.Context, cfg providerConfig, _ string) IdentityProviderTestResult {
		probed = append(probed, cfg)
		return idpTestResult(idpCheck{name: "fake", status: idpCheckOK})
	})
	oidcStored := createOIDCProvider(t, h)
	ldapResp, err := h.CreateIdentityProvider(idpAdminCtx(), CreateIdentityProviderRequestObject{Body: &CreateIdentityProviderRequest{
		Name: "corp", Type: IdentityProviderTypeLdap, Ldap: validLDAPConfig(),
	}})
	if err != nil {
		t.Fatal(err)
	}
	ldapStored, ok := ldapResp.(CreateIdentityProvider201JSONResponse)
	if !ok {
		t.Fatalf("create ldap = %T", ldapResp)
	}

	run := func(body TestIdentityProviderRequest) TestIdentityProviderTransientResponseObject {
		t.Helper()
		got, err := h.TestIdentityProviderTransient(idpAdminCtx(), TestIdentityProviderTransientRequestObject{Body: &body})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	oidcDraft := func(issuer, secret string) *OIDCConfig {
		return &OIDCConfig{IssuerUrl: issuer, ClientId: "baleia", ClientSecret: secret}
	}
	ldapDraft := func(mutate func(*LDAPConfig)) *LDAPConfig {
		c := validLDAPConfig()
		c.BindPassword = ""
		mutate(c)
		return c
	}
	id := oidcStored.Id
	requiredField := func(got TestIdentityProviderTransientResponseObject, field string) {
		t.Helper()
		r, ok := got.(TestIdentityProviderTransient422JSONResponse)
		if !ok || r.Fields == nil || len(*r.Fields) != 1 || (*r.Fields)[0].Field != field || (*r.Fields)[0].Code != FieldCodeRequired {
			t.Fatalf("got %T %+v, want a required error on %s", got, got, field)
		}
	}

	// OIDC, same issuer, no secret: the stored one is used.
	if _, ok := run(TestIdentityProviderRequest{Type: IdentityProviderTypeOidc, ProviderId: &id, Oidc: oidcDraft("https://idp.example.test/", "")}).(TestIdentityProviderTransient200JSONResponse); !ok {
		t.Fatal("a draft on the same issuer was refused")
	}
	if len(probed) != 1 || probed[0].oidc.ClientSecret != "oidc-client-secret" {
		t.Fatalf("probed = %+v, want the stored secret", probed)
	}

	// OIDC, new issuer, no secret: refused, nothing probed.
	requiredField(run(TestIdentityProviderRequest{Type: IdentityProviderTypeOidc, ProviderId: &id, Oidc: oidcDraft("https://elsewhere.example.test", "")}), "client_secret")
	if len(probed) != 1 {
		t.Fatalf("a moved issuer was probed with the stored secret: %d probes", len(probed))
	}

	// OIDC, new issuer, secret entered again: probed with that one only.
	run(TestIdentityProviderRequest{Type: IdentityProviderTypeOidc, ProviderId: &id, Oidc: oidcDraft("https://elsewhere.example.test", "typed-again")})
	if len(probed) != 2 || probed[1].oidc.ClientSecret != "typed-again" {
		t.Fatalf("probed = %+v, want the typed secret", probed)
	}

	// A provider that does not exist, and a type that does not match.
	missing := openapi_types.UUID(uuid.New())
	if _, ok := run(TestIdentityProviderRequest{Type: IdentityProviderTypeOidc, ProviderId: &missing, Oidc: oidcDraft("https://idp.example.test", "")}).(TestIdentityProviderTransient404JSONResponse); !ok {
		t.Fatal("an unknown provider was not a 404")
	}
	if _, ok := run(TestIdentityProviderRequest{Type: IdentityProviderTypeLdap, ProviderId: &id, Ldap: ldapDraft(func(*LDAPConfig) {})}).(TestIdentityProviderTransient422JSONResponse); !ok {
		t.Fatal("a draft of another type was not refused")
	}

	// LDAP: the same directory keeps the stored password; a moved URL, a new
	// CA or a downgraded transport asks for it again.
	lid := ldapStored.Id
	ldapRun := func(mutate func(*LDAPConfig)) TestIdentityProviderTransientResponseObject {
		return run(TestIdentityProviderRequest{Type: IdentityProviderTypeLdap, ProviderId: &lid, Ldap: ldapDraft(mutate)})
	}
	before := len(probed)
	if _, ok := ldapRun(func(c *LDAPConfig) { c.BaseDn = "dc=other,dc=test" }).(TestIdentityProviderTransient200JSONResponse); !ok {
		t.Fatal("an LDAP draft on the same directory was refused")
	}
	if len(probed) != before+1 || probed[before].ldap.BindPassword != "ldap-bind-secret" {
		t.Fatalf("probed = %+v, want the stored bind password", probed)
	}
	for name, mutate := range map[string]func(*LDAPConfig){
		"url":       func(c *LDAPConfig) { c.Url = "ldaps://other.example.test" },
		"ca":        func(c *LDAPConfig) { pem := "-----BEGIN CERTIFICATE-----"; c.CaPem = &pem },
		"start_tls": func(c *LDAPConfig) { on := true; c.StartTls = &on },
	} {
		requiredField(ldapRun(mutate), "bind_password")
		if len(probed) != before+1 {
			t.Fatalf("%s: a moved directory was probed with the stored password", name)
		}
	}

	var n int64
	if err := h.store.Model(&model.AuthProvider{}).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("auth_providers rows = %d, want the 2 that were created", n)
	}
}
