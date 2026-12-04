package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/maltzsama/baleia/internal/assistant"
	"github.com/maltzsama/baleia/internal/authz"
	"github.com/maltzsama/baleia/internal/db"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

// The context a person shares with the assistant (#1271). Each item is read
// through the same handler a page would call, so it carries that handler's own
// access checks, and only what the person can already read reaches the model.
// What is rendered is metadata and code: a table's columns, a query's or an
// execution's SQL, a model's definition. Row values are not part of any item in
// either data-sharing mode.

// assistantContextReaders are the reads a context item needs.
type assistantContextReaders interface {
	GetMetadataTable(ctx context.Context, request GetMetadataTableRequestObject) (GetMetadataTableResponseObject, error)
	GetSavedQuery(ctx context.Context, request GetSavedQueryRequestObject) (GetSavedQueryResponseObject, error)
	GetSemanticModel(ctx context.Context, request GetSemanticModelRequestObject) (GetSemanticModelResponseObject, error)
	GetExecution(ctx context.Context, request GetExecutionRequestObject) (GetExecutionResponseObject, error)
}

// contextReaderSet gathers the groups that own those reads.
type contextReaderSet struct {
	*CatalogHandlers
	*QueryHandlers
	*SemanticHandlers
}

var (
	errContextNotFound = errors.New("assistant context: item not found")
	errContextTooMany  = errors.New("assistant context: too many items")
)

// resolveContext reads each chosen item for the caller. An item the caller
// cannot read, or that is not in the workspace, is the same not-found answer.
func (h *AgentHandlers) resolveContext(ctx context.Context, workspaceID openapi_types.UUID, refs []AssistantContextRef) ([]assistant.ContextBlock, error) {
	if len(refs) > assistant.MaxContextItems {
		return nil, errContextTooMany
	}
	if len(refs) > 0 && h.contexts == nil {
		return nil, errContextNotFound
	}
	blocks := make([]assistant.ContextBlock, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		key := string(ref.Kind) + ":" + ref.Id.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		block, err := h.readContext(ctx, workspaceID, ref)
		if err != nil {
			return nil, err
		}
		blocks = append(blocks, assistant.BoundContext(block))
	}
	return blocks, nil
}

func (h *AgentHandlers) readContext(ctx context.Context, ws openapi_types.UUID, ref AssistantContextRef) (assistant.ContextBlock, error) {
	block := assistant.ContextBlock{Kind: string(ref.Kind), ID: ref.Id.String()}
	switch ref.Kind {
	case AssistantContextRefKindTable:
		res, err := h.contexts.GetMetadataTable(ctx, GetMetadataTableRequestObject{Id: ws, TableId: ref.Id})
		if err != nil {
			return block, err
		}
		table, ok := res.(GetMetadataTable200JSONResponse)
		if !ok {
			return block, errContextNotFound
		}
		block.Label = tableLabel(MetadataTableDetail(table))
		block.Text = tableText(MetadataTableDetail(table), block.Label)
	case AssistantContextRefKindQuery:
		res, err := h.contexts.GetSavedQuery(ctx, GetSavedQueryRequestObject{Id: ws, QueryId: ref.Id})
		if err != nil {
			return block, err
		}
		query, ok := res.(GetSavedQuery200JSONResponse)
		if !ok {
			return block, errContextNotFound
		}
		block.Label = query.Name
		block.Text = fmt.Sprintf("Saved query %q\nSQL:\n%s", query.Name, query.Sql)
	case AssistantContextRefKindModel:
		res, err := h.contexts.GetSemanticModel(ctx, GetSemanticModelRequestObject{Id: ws, ModelId: ref.Id})
		if err != nil {
			return block, err
		}
		model, ok := res.(GetSemanticModel200JSONResponse)
		if !ok {
			return block, errContextNotFound
		}
		definition, err := json.MarshalIndent(model.Definition, "", "  ")
		if err != nil {
			return block, err
		}
		block.Label = model.Label
		block.Text = fmt.Sprintf("Semantic model %q (%s)\nDefinition:\n%s", model.Label, model.Slug, definition)
	case AssistantContextRefKindExecution:
		res, err := h.contexts.GetExecution(ctx, GetExecutionRequestObject{Id: ws, ExecutionId: ref.Id})
		if err != nil {
			return block, err
		}
		execution, ok := res.(GetExecution200JSONResponse)
		if !ok {
			return block, errContextNotFound
		}
		block.Label = "Execution " + string(execution.Status)
		code := ""
		if execution.ErrorCode != nil {
			code = *execution.ErrorCode
		}
		block.Text = fmt.Sprintf("Execution of status %s", execution.Status)
		if code != "" {
			block.Text += ", error code " + code
		}
		block.Text += "\nSQL:\n" + execution.Sql
	default:
		return block, errContextNotFound
	}
	return block, nil
}

func tableLabel(t MetadataTableDetail) string {
	if t.QualifiedName != nil && *t.QualifiedName != "" {
		return *t.QualifiedName
	}
	return strings.Join(append(append([]string{}, t.Namespace...), t.Name), ".")
}

func tableText(t MetadataTableDetail, label string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Table %s (%s)\n", label, t.Kind)
	if t.Comment != nil && *t.Comment != "" {
		fmt.Fprintf(&b, "Comment: %s\n", *t.Comment)
	}
	b.WriteString("Columns:\n")
	for _, c := range t.Columns {
		fmt.Fprintf(&b, "- %s %s", c.Name, c.NativeType)
		if c.Comment != nil && *c.Comment != "" {
			fmt.Fprintf(&b, " -- %s", *c.Comment)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// PreviewAssistantContext — POST /assistant/context/preview.
func (h *AgentHandlers) PreviewAssistantContext(ctx context.Context, request PreviewAssistantContextRequestObject) (PreviewAssistantContextResponseObject, error) {
	if _, err := authz.PrincipalFromContext(ctx); err != nil {
		return PreviewAssistantContext401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	if request.Body == nil {
		return PreviewAssistantContext422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	if len(request.Body.Items) > assistant.MaxContextItems {
		return PreviewAssistantContext422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "too many context items")}, nil
	}
	if err := requireWorkspaceAccess(ctx, h.access, request.Body.WorkspaceId); err != nil {
		if errors.Is(err, ErrWorkspaceNotFound) {
			return PreviewAssistantContext404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "workspace not found"}}, nil
		}
		return nil, err
	}
	svc, err := h.assistantService()
	if err != nil {
		return nil, err
	}
	settings, err := svc.Settings(ctx)
	if err != nil {
		return nil, err
	}
	blocks, err := h.resolveContext(ctx, request.Body.WorkspaceId, request.Body.Items)
	if errors.Is(err, errContextNotFound) {
		return PreviewAssistantContext404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "context item not found"}}, nil
	}
	if err != nil {
		return nil, err
	}
	items := make([]AssistantContextItem, 0, len(blocks))
	for _, b := range blocks {
		id, _ := uuid.Parse(b.ID)
		items = append(items, AssistantContextItem{
			Kind: AssistantContextItemKind(b.Kind), Id: id, Label: b.Label, Text: b.Text, Truncated: b.Truncated,
		})
	}
	return PreviewAssistantContext200JSONResponse(AssistantContextPreview{
		DataSharing: AssistantContextPreviewDataSharing(settings.DataSharing),
		Items:       items,
	}), nil
}

// RenameAssistantConversation — PATCH /assistant/conversations/{id}.
func (h *AgentHandlers) RenameAssistantConversation(ctx context.Context, request RenameAssistantConversationRequestObject) (RenameAssistantConversationResponseObject, error) {
	p, err := authz.PrincipalFromContext(ctx)
	if err != nil {
		return RenameAssistantConversation401JSONResponse{UnauthorizedJSONResponse: UnauthorizedJSONResponse{Code: ErrorCodeUnauthorized, Message: "invalid user"}}, nil
	}
	if request.Body == nil {
		return RenameAssistantConversation422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "missing body")}, nil
	}
	svc, err := h.assistantService()
	if err != nil {
		return nil, err
	}
	id := db.UUID{Bytes: [16]byte(request.Id), Valid: true}
	row, err := svc.RenameConversation(ctx, p.UserID, id, request.Body.Title)
	switch {
	case errors.Is(err, assistant.ErrNotFound):
		return RenameAssistantConversation404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "conversation not found"}}, nil
	case errors.Is(err, assistant.ErrTitleInvalid):
		return RenameAssistantConversation422JSONResponse{UnprocessableEntityJSONResponse: unprocessable(ErrorCodeValidationError, "the title must be 1 to 120 characters")}, nil
	case err != nil:
		return nil, err
	}
	return RenameAssistantConversation200JSONResponse(assistantConversationToPublic(row)), nil
}
