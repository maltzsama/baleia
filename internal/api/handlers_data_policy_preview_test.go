package api

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/audit"
	"github.com/maltzsama/baleia/internal/db"
	"github.com/maltzsama/baleia/internal/queryengine"
	"github.com/maltzsama/baleia/internal/store/model"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// noEngines fails the test when the preview reaches for an engine: it must
// never run anything, as the subject or as anyone.
type noEngines struct{ t *testing.T }

func (n noEngines) Get(context.Context, db.UUID) (queryengine.Engine, error) {
	n.t.Error("the preview asked for an engine")
	return nil, errors.New("no engines in a preview")
}

func (n noEngines) DefaultTrino(context.Context) (queryengine.Engine, error) {
	n.t.Error("the preview asked for the default engine")
	return nil, errors.New("no engines in a preview")
}

func (f *dataPolicyFixture) preview(t *testing.T, ctx context.Context, body *DataPolicyPreviewRequest) PreviewCatalogDataPoliciesResponseObject { //nolint:revive // thelper wants t first
	t.Helper()
	// Authoring type-checks on an engine; the preview itself must not.
	engines := f.h.engines
	f.h.engines = noEngines{t}
	defer func() { f.h.engines = engines }()
	resp, err := f.h.PreviewCatalogDataPolicies(ctx, PreviewCatalogDataPoliciesRequestObject{Id: f.catalog, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func previewFor(subject DataPolicySubject, groups ...string) *DataPolicyPreviewRequest {
	req := &DataPolicyPreviewRequest{Subject: subject}
	if len(groups) > 0 {
		req.AssumedGroups = &groups
	}
	return req
}

func TestDataPolicies_PreviewDraftAndPublished(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	ctx := f.admin
	team := uuid.New()
	asTeam := DataPolicySubject{Team: ptr(openapi_types.UUID(team))}

	body := rowFilterBody("eu", "region = 'EU'")
	body.Subjects = []DataPolicySubject{asTeam}
	if code, msg, _ := f.create(t, ctx, body); code != 201 {
		t.Fatalf("create = %d %s", code, msg)
	}
	analysts := "analysts"
	mask := CreateDataPolicyRequest{
		Name: "hide-email", Kind: DataPolicyKindColumnMask, Schema: ptr("Sales"), Table: ptr("Orders"), Column: ptr("Email"),
		Priority: ptr(int32(1)), Subjects: []DataPolicySubject{{Group: &analysts}}, Expression: ptr("'***'"),
		Template: ptr(DataPolicyTemplateConstant),
	}
	if code, msg, _ := f.create(t, ctx, mask); code != 201 {
		t.Fatalf("create mask = %d %s", code, msg)
	}

	// Nothing is published yet: the draft shows the filter, published is null.
	got, ok := f.preview(t, ctx, previewFor(asTeam)).(PreviewCatalogDataPolicies200JSONResponse)
	if !ok {
		t.Fatalf("preview = %T", got)
	}
	if got.Published != nil || got.PublishedRevisionId != nil {
		t.Fatalf("published = %+v", got.Published)
	}
	if len(got.Draft.Tables) != 1 || got.Draft.Tables[0].Rows != DataPolicyPreviewRowsFiltered ||
		got.Draft.Tables[0].Filter == nil || *got.Draft.Tables[0].Filter != "((region = 'EU'))" ||
		len(got.Draft.Tables[0].Masks) != 0 {
		t.Fatalf("draft = %+v", got.Draft)
	}
	// The groups are not read: the response says so and offers what the policies name.
	if !slices.Equal(got.Identity.Missing, []DataPolicyPreviewMissing{DataPolicyPreviewMissingGroups}) ||
		!slices.Equal(got.ReferencedGroups, []string{"analysts"}) || len(got.Identity.Teams) != 1 {
		t.Fatalf("identity = %+v, groups %v", got.Identity, got.ReferencedGroups)
	}

	// Assuming the group brings the mask in.
	assumed, _ := f.preview(t, ctx, previewFor(asTeam, "analysts")).(PreviewCatalogDataPolicies200JSONResponse)
	if len(assumed.Draft.Tables) != 1 || len(assumed.Draft.Tables[0].Masks) != 1 ||
		assumed.Draft.Tables[0].Masks[0].Expression != "'***'" || !slices.Equal(assumed.Identity.AssumedGroups, []string{"analysts"}) {
		t.Fatalf("assumed = %+v", assumed.Draft)
	}

	// After a publish, a later draft edit shows apart from what is in force.
	if resp, err := f.h.PublishCatalogDataPolicies(ctx, PublishCatalogDataPoliciesRequestObject{Id: f.catalog}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(PublishCatalogDataPolicies201JSONResponse); !ok {
		t.Fatalf("publish = %+v", resp)
	}
	list, _ := f.h.ListCatalogDataPolicies(ctx, ListCatalogDataPoliciesRequestObject{Id: f.catalog})
	var eu DataPolicy
	for _, p := range list.(ListCatalogDataPolicies200JSONResponse).Policies {
		if p.Name == "eu" {
			eu = p
		}
	}
	edit := UpdateDataPolicyRequest{
		Name: eu.Name, Kind: eu.Kind, Schema: ptr(eu.Schema), Table: ptr(eu.Table), Mode: eu.Mode, Subjects: eu.Subjects,
		Expression: ptr("region = 'US'"), Version: eu.Version,
	}
	if resp, err := f.h.UpdateDataPolicy(ctx, UpdateDataPolicyRequestObject{Id: eu.Id, Body: &edit}); err != nil {
		t.Fatal(err)
	} else if _, ok := resp.(UpdateDataPolicy200JSONResponse); !ok {
		t.Fatalf("update = %+v", resp)
	}
	both, _ := f.preview(t, ctx, previewFor(asTeam)).(PreviewCatalogDataPolicies200JSONResponse)
	if both.Published == nil || both.PublishedRevisionId == nil || len(both.Published.Tables) != 1 ||
		*both.Published.Tables[0].Filter != "((region = 'EU'))" || *both.Draft.Tables[0].Filter != "((region = 'US'))" {
		t.Fatalf("draft %+v, published %+v", both.Draft, both.Published)
	}
}

func TestDataPolicies_PreviewResolvesTheTeamsOfAUser(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	var target model.User
	if err := f.gdb.Where("email = ?", "member@policies.test").First(&target).Error; err != nil {
		t.Fatal(err)
	}
	teamID := model.UUID(repo.NewUUID())
	if err := f.gdb.Create(&model.Team{ID: teamID, Name: "br", CreatedBy: target.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Create(&model.TeamMember{ID: model.UUID(repo.NewUUID()), TeamID: teamID, UserID: target.ID, Role: "member"}).Error; err != nil {
		t.Fatal(err)
	}
	body := rowFilterBody("br", "region = 'BR'")
	body.Subjects = []DataPolicySubject{{Team: ptr(openapi_types.UUID(uuid.MustParse(string(teamID))))}}
	if code, msg, _ := f.create(t, f.admin, body); code != 201 {
		t.Fatalf("create = %d %s", code, msg)
	}
	user := openapi_types.UUID(uuid.MustParse(string(target.ID)))
	got, _ := f.preview(t, f.admin, previewFor(DataPolicySubject{User: &user})).(PreviewCatalogDataPolicies200JSONResponse)
	if len(got.Draft.Tables) != 1 || got.Draft.Tables[0].Rows != DataPolicyPreviewRowsFiltered || len(got.Identity.Teams) != 1 {
		t.Fatalf("user in the team = %+v", got)
	}
	// Someone in no team is default-denied on the filtered table.
	stranger := openapi_types.UUID(uuid.New())
	none, _ := f.preview(t, f.admin, previewFor(DataPolicySubject{User: &stranger})).(PreviewCatalogDataPolicies200JSONResponse)
	if len(none.Draft.Tables) != 1 || none.Draft.Tables[0].Rows != DataPolicyPreviewRowsNone ||
		*none.Draft.Tables[0].Filter != "false" {
		t.Fatalf("user in no team = %+v", none.Draft)
	}
}

// A person who manages the policies but cannot read the data still previews,
// and still reads no data: the preview never reaches an engine.
func TestDataPolicies_PreviewIsForManagersAndReadsNoData(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	asEveryone := DataPolicySubject{Everyone: ptr(true)}

	// A member who owns nothing is refused, and the refusal is recorded.
	if resp := f.preview(t, f.member, previewFor(asEveryone)); resp == nil {
		t.Fatal("no response")
	} else if _, forbidden := resp.(PreviewCatalogDataPolicies403JSONResponse); !forbidden {
		if _, hidden := resp.(PreviewCatalogDataPolicies404JSONResponse); !hidden {
			t.Fatalf("member preview = %T", resp)
		}
	}

	// The owner of the connection is a plain member with no grant on the data.
	var owner model.User
	if err := f.gdb.Where("email = ?", "member@policies.test").First(&owner).Error; err != nil {
		t.Fatal(err)
	}
	var catalog model.Catalog
	if err := f.gdb.Where("id = ?", f.catalog.String()).First(&catalog).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Model(&model.CatalogConnection{}).Where("id = ?", catalog.ConnectionID).Update("created_by", owner.ID).Error; err != nil {
		t.Fatal(err)
	}
	// A policy whose expression reaches for a table nobody granted is refused by
	// the expression language; the preview leaves it out, says so, and runs
	// nothing (noEngines fails the test otherwise).
	reach := rowFilterBody("reach", "region IN (SELECT region FROM secrets.vault)")
	reach.Subjects = []DataPolicySubject{asEveryone}
	if code, msg, _ := f.create(t, f.admin, reach); code != 201 {
		t.Fatalf("create = %d %s", code, msg)
	}
	got, ok := f.preview(t, f.member, previewFor(asEveryone)).(PreviewCatalogDataPolicies200JSONResponse)
	if !ok {
		t.Fatal("the owner could not preview")
	}
	if len(got.Draft.Tables) != 0 || !slices.Equal(got.Draft.Excluded, []string{"reach"}) {
		t.Fatalf("draft = %+v", got.Draft)
	}

	var outcomes []audit.Outcome
	for _, e := range f.audit.events {
		if e.Action == audit.DataPolicyPreview {
			outcomes = append(outcomes, e.Outcome)
		}
	}
	if !slices.Equal(outcomes, []audit.Outcome{audit.Denied, audit.Allowed}) {
		t.Fatalf("preview audit outcomes = %v", outcomes)
	}
	last := f.audit.events[len(f.audit.events)-1]
	if last.ResourceType != "catalog" || last.Changes["subject"].To != "everyone" {
		t.Fatalf("audit event = %+v", last)
	}
}

// Enforcement gives a service account the teams of any account, and the preview
// shows only the teams the caller may read, saying so when it left some out.
func TestDataPolicies_PreviewTeamsOfAServiceAccountAndWhatTheCallerMayRead(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	var admin, member model.User
	if err := f.gdb.Where("email = ?", "admin@policies.test").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Where("email = ?", "member@policies.test").First(&member).Error; err != nil {
		t.Fatal(err)
	}
	password := "x"
	account := model.User{ID: model.UUID(repo.NewUUID()), Name: "etl", Email: "etl@policies.test", Role: "member", Kind: "service_account", PasswordHash: &password}
	if err := f.gdb.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	teamID := model.UUID(repo.NewUUID())
	if err := f.gdb.Create(&model.Team{ID: teamID, Name: "etl-team", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := f.gdb.Create(&model.TeamMember{ID: model.UUID(repo.NewUUID()), TeamID: teamID, UserID: account.ID, Role: "member"}).Error; err != nil {
		t.Fatal(err)
	}
	body := rowFilterBody("etl", "true")
	body.Subjects = []DataPolicySubject{{Team: ptr(openapi_types.UUID(uuid.MustParse(string(teamID))))}}
	if code, msg, _ := f.create(t, f.admin, body); code != 201 {
		t.Fatalf("create = %d %s", code, msg)
	}
	sa := openapi_types.UUID(uuid.MustParse(string(account.ID)))

	got, _ := f.preview(t, f.admin, previewFor(DataPolicySubject{ServiceAccount: &sa})).(PreviewCatalogDataPolicies200JSONResponse)
	if len(got.Draft.Tables) != 1 || got.Draft.Tables[0].Rows != DataPolicyPreviewRowsFiltered || len(got.Identity.Teams) != 1 ||
		slices.Contains(got.Identity.Missing, DataPolicyPreviewMissingTeams) {
		t.Fatalf("an admin sees the service account's team: %+v", got)
	}

	// The owner of the catalog's connection is no member of that team: they do not
	// learn it, and the preview says teams are missing instead of guessing.
	if err := f.gdb.Model(&model.CatalogConnection{}).Where("id = ?", func() string {
		var c model.Catalog
		f.gdb.Where("id = ?", f.catalog.String()).First(&c)
		return string(c.ConnectionID)
	}()).Update("created_by", member.ID).Error; err != nil {
		t.Fatal(err)
	}
	hidden, ok := f.preview(t, f.member, previewFor(DataPolicySubject{ServiceAccount: &sa})).(PreviewCatalogDataPolicies200JSONResponse)
	if !ok {
		t.Fatal("the owner could not preview")
	}
	if len(hidden.Identity.Teams) != 0 || !slices.Contains(hidden.Identity.Missing, DataPolicyPreviewMissingTeams) ||
		len(hidden.Draft.Tables) != 1 || hidden.Draft.Tables[0].Rows != DataPolicyPreviewRowsNone {
		t.Fatalf("a team the caller cannot read was used: %+v", hidden)
	}
}

func TestDataPolicies_PreviewRefusals(t *testing.T) {
	t.Parallel()
	f := newDataPolicyFixture(t)
	id := openapi_types.UUID(uuid.New())
	g := "g"
	for name, body := range map[string]*DataPolicyPreviewRequest{
		"no body":             nil,
		"nothing named":       previewFor(DataPolicySubject{}),
		"two things":          previewFor(DataPolicySubject{User: &id, Group: &g}),
		"everyone with an id": previewFor(DataPolicySubject{Everyone: ptr(true), User: &id}),
		"an exception":        previewFor(DataPolicySubject{Everyone: ptr(true), Except: &[]DataPolicySubject{{Group: &g}}}),
		"an empty group":      previewFor(DataPolicySubject{Everyone: ptr(true)}, ""),
	} {
		if _, ok := f.preview(t, f.admin, body).(PreviewCatalogDataPolicies422JSONResponse); !ok {
			t.Errorf("%s was not refused", name)
		}
	}
	tooMany := make([]string, maxAssumedGroups+1)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	if _, ok := f.preview(t, f.admin, previewFor(DataPolicySubject{Everyone: ptr(true)}, tooMany...)).(PreviewCatalogDataPolicies422JSONResponse); !ok {
		t.Error("too many assumed groups were accepted")
	}
	if _, ok := f.preview(t, context.Background(), previewFor(DataPolicySubject{Everyone: ptr(true)})).(PreviewCatalogDataPolicies401JSONResponse); !ok {
		t.Error("an anonymous caller was not refused")
	}
}
