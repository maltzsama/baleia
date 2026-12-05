package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/assistant"
	"github.com/maltzsama/baleia/internal/store/repo"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// assistantFixture is the metadata fixture with the assistant service wired in.
func assistantFixture(t *testing.T) *metaFixture {
	t.Helper()
	f := newMetaFixture(t)
	f.h.assistant = assistant.New(repo.New(f.gdb), nil)
	return f
}

func previewContext(t *testing.T, f *metaFixture, user string, ws openapi_types.UUID, items ...AssistantContextRef) PreviewAssistantContextResponseObject {
	t.Helper()
	res, err := f.h.PreviewAssistantContext(f.as(user), PreviewAssistantContextRequestObject{
		Body: &PreviewAssistantContextRequest{WorkspaceId: ws, Items: items},
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// #1271: a shared item is read for the caller with the access checks of the
// page that shows it, and the preview is the text the model would receive.
func TestPreviewAssistantContext(t *testing.T) {
	t.Parallel()
	f := assistantFixture(t)
	ctx := f.as(f.owner)
	created, err := f.h.CreateSavedQuery(ctx, CreateSavedQueryRequestObject{
		Id: f.ws, Body: &CreateSavedQueryRequest{Name: "Revenue", Sql: "SELECT sum(x) FROM orders"},
	})
	if err != nil {
		t.Fatal(err)
	}
	query := created.(CreateSavedQuery201JSONResponse)

	t.Run("reads a granted table and a saved query for a member", func(t *testing.T) {
		t.Parallel()
		res := previewContext(t, f, f.owner, f.ws,
			AssistantContextRef{Kind: AssistantContextRefKindTable, Id: f.orders},
			AssistantContextRef{Kind: AssistantContextRefKindQuery, Id: query.Id})
		got, ok := res.(PreviewAssistantContext200JSONResponse)
		if !ok {
			t.Fatalf("response = %T", res)
		}
		if len(got.Items) != 2 {
			t.Fatalf("items = %+v", got.Items)
		}
		if got.Items[0].Kind != AssistantContextItemKindTable || !strings.Contains(got.Items[0].Text, "Columns:") {
			t.Errorf("table item = %+v", got.Items[0])
		}
		if got.Items[1].Label != "Revenue" || !strings.Contains(got.Items[1].Text, "SELECT sum(x) FROM orders") {
			t.Errorf("query item = %+v", got.Items[1])
		}
		if got.DataSharing == "" {
			t.Error("the preview does not say the data-sharing mode")
		}
	})

	t.Run("an object the caller cannot read is not found", func(t *testing.T) {
		t.Parallel()
		// A table of a catalog the workspace was not granted.
		if _, ok := previewContext(t, f, f.owner, f.ws,
			AssistantContextRef{Kind: AssistantContextRefKindTable, Id: f.otherTable}).(PreviewAssistantContext404JSONResponse); !ok {
			t.Error("a table of an ungranted catalog was read")
		}
		// The owner's query asked for by someone with no access to the workspace.
		if _, ok := previewContext(t, f, f.stranger, f.ws,
			AssistantContextRef{Kind: AssistantContextRefKindQuery, Id: query.Id}).(PreviewAssistantContext404JSONResponse); !ok {
			t.Error("a stranger read a query of a workspace they are not in")
		}
		// The same query under the stranger's own workspace: it is not in that one.
		if _, ok := previewContext(t, f, f.stranger, f.strangerWS,
			AssistantContextRef{Kind: AssistantContextRefKindQuery, Id: query.Id}).(PreviewAssistantContext404JSONResponse); !ok {
			t.Error("a query was read through another workspace")
		}
	})

	t.Run("limits the items and ignores a repeated one", func(t *testing.T) {
		t.Parallel()
		many := make([]AssistantContextRef, assistant.MaxContextItems+1)
		for i := range many {
			many[i] = AssistantContextRef{Kind: AssistantContextRefKindQuery, Id: query.Id}
		}
		if _, ok := previewContext(t, f, f.owner, f.ws, many...).(PreviewAssistantContext422JSONResponse); !ok {
			t.Error("too many items were accepted")
		}
		res := previewContext(t, f, f.owner, f.ws, many[:2]...)
		if got := res.(PreviewAssistantContext200JSONResponse); len(got.Items) != 1 {
			t.Errorf("a repeated item was shared %d times", len(got.Items))
		}
	})
}

func TestRenameAssistantConversation(t *testing.T) {
	t.Parallel()
	f := assistantFixture(t)
	svc := f.h.assistant
	owner := repo.PGUUID(f.owner)
	conv, err := svc.CreateConversation(context.Background(), owner, repo.PGUUID(f.ws.String()))
	if err != nil {
		t.Fatal(err)
	}
	id := openapi_types.UUID(conv.ID.Bytes)

	res, err := f.h.RenameAssistantConversation(f.as(f.owner), RenameAssistantConversationRequestObject{
		Id: id, Body: &RenameAssistantConversationRequest{Title: " Weekly revenue "},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := res.(RenameAssistantConversation200JSONResponse); !ok || got.Title != "Weekly revenue" {
		t.Fatalf("rename = %#v", res)
	}
	res, _ = f.h.RenameAssistantConversation(f.as(f.owner), RenameAssistantConversationRequestObject{
		Id: id, Body: &RenameAssistantConversationRequest{Title: "  "},
	})
	if _, ok := res.(RenameAssistantConversation422JSONResponse); !ok {
		t.Errorf("a blank title = %T", res)
	}
	res, _ = f.h.RenameAssistantConversation(f.as(f.stranger), RenameAssistantConversationRequestObject{
		Id: id, Body: &RenameAssistantConversationRequest{Title: "Mine"},
	})
	if _, ok := res.(RenameAssistantConversation404JSONResponse); !ok {
		t.Errorf("another user's conversation = %T", res)
	}
}

// brokenReaders fails every read, as a storage outage would.
type brokenReaders struct{ assistantContextReaders }

func (brokenReaders) GetSavedQuery(context.Context, GetSavedQueryRequestObject) (GetSavedQueryResponseObject, error) {
	return nil, errors.New("storage unavailable")
}

// A storage failure is a server error, not a validation answer or a missing item.
func TestResolveAssistantContextErrors(t *testing.T) {
	t.Parallel()
	h := &AgentHandlers{contexts: brokenReaders{}}
	ws := openapi_types.UUID{1}
	ref := AssistantContextRef{Kind: AssistantContextRefKindQuery, Id: openapi_types.UUID{2}}

	_, err := h.resolveContext(context.Background(), ws, []AssistantContextRef{ref})
	if err == nil || errors.Is(err, errContextNotFound) || errors.Is(err, errContextTooMany) {
		t.Errorf("a reader failure = %v, want the failure itself", err)
	}

	many := make([]AssistantContextRef, assistant.MaxContextItems+1)
	if _, err := h.resolveContext(context.Background(), ws, many); !errors.Is(err, errContextTooMany) {
		t.Errorf("too many items = %v, want errContextTooMany", err)
	}
}
