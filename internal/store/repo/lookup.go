package repo

import (
	"context"
	"fmt"
	"strings"

	"github.com/maltzsama/baleia/internal/lookup"
	"github.com/maltzsama/baleia/internal/store/model"
)

// lookupSource says where a kind lives: its table, the column that tells similar
// names apart (empty for none) and the columns the text is searched in.
type lookupSource struct {
	table  string
	detail string
	search []string
}

var lookupSources = map[lookup.Kind]lookupSource{
	lookup.KindWorkspace:  {table: "workspaces", detail: "type", search: []string{"name"}},
	lookup.KindTeam:       {table: "teams", search: []string{"name"}},
	lookup.KindUser:       {table: "users", detail: "email", search: []string{"name", "email"}},
	lookup.KindAgent:      {table: "agents", detail: "kind", search: []string{"name"}},
	lookup.KindEngine:     {table: "engines", detail: "kind", search: []string{"name"}},
	lookup.KindSavedQuery: {table: "saved_queries", search: []string{"name", "slug"}},
}

// likeEscaper makes the text of a search literal in a LIKE: "!" is the escape
// character because it means nothing special to a string literal on Postgres,
// MySQL and MariaDB alike, which "\" does not.
var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

type lookupRow struct {
	ID     model.UUID `gorm:"column:id"`
	Name   string     `gorm:"column:name"`
	Detail string     `gorm:"column:detail"`
}

// LookupRows returns the rows of one kind: a page after a name and id, or
// exactly the ids asked for. A saved query's detail is the name of its workspace.
func (r *Repo) LookupRows(ctx context.Context, q lookup.Query) ([]lookup.Row, error) {
	src, ok := lookupSources[q.Kind]
	if !ok {
		return nil, lookup.ErrUnsupported
	}
	columns := []string{"id", "name"}
	if src.detail != "" {
		columns = append(columns, src.detail+" AS detail")
	}
	tx := r.Users.db.WithContext(ctx).Table(src.table).Select(columns)
	if len(q.IDs) > 0 {
		tx = tx.Where("id IN ?", q.IDs)
	}
	if q.Text != "" {
		pattern := "%" + likeEscaper.Replace(strings.ToLower(q.Text)) + "%"
		conds := make([]string, len(src.search))
		args := make([]any, len(src.search))
		for i, column := range src.search {
			conds[i] = "LOWER(" + column + ") LIKE ? ESCAPE '!'"
			args[i] = pattern
		}
		tx = tx.Where(strings.Join(conds, " OR "), args...)
	}
	if q.HasAfter {
		tx = tx.Where("name > ? OR (name = ? AND id > ?)", q.AfterName, q.AfterName, q.AfterID)
	}
	var rows []lookupRow
	if err := tx.Order("name").Order("id").Limit(q.Limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("lookup %s: %w", q.Kind, err)
	}
	out := make([]lookup.Row, len(rows))
	for i, row := range rows {
		out[i] = lookup.Row{ID: string(row.ID), Name: row.Name, Detail: row.Detail}
	}
	if q.Kind == lookup.KindSavedQuery {
		if err := r.namesOfSavedQueryWorkspaces(ctx, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// namesOfSavedQueryWorkspaces sets the detail of saved queries to the name of
// their workspace, read in one query of its own: no join is needed.
func (r *Repo) namesOfSavedQueryWorkspaces(ctx context.Context, rows []lookup.Row) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	var queries []struct {
		ID          model.UUID `gorm:"column:id"`
		WorkspaceID model.UUID `gorm:"column:workspace_id"`
	}
	if err := r.Users.db.WithContext(ctx).Table("saved_queries").Select("id", "workspace_id").Where("id IN ?", ids).Find(&queries).Error; err != nil {
		return fmt.Errorf("lookup saved query workspaces: %w", err)
	}
	workspaceOf := make(map[string]string, len(queries))
	workspaceIDs := make([]string, 0, len(queries))
	for _, query := range queries {
		workspaceOf[string(query.ID)] = string(query.WorkspaceID)
		workspaceIDs = append(workspaceIDs, string(query.WorkspaceID))
	}
	var workspaces []lookupRow
	if err := r.Users.db.WithContext(ctx).Table("workspaces").Select("id", "name").Where("id IN ?", workspaceIDs).Find(&workspaces).Error; err != nil {
		return fmt.Errorf("lookup workspace names: %w", err)
	}
	names := make(map[string]string, len(workspaces))
	for _, workspace := range workspaces {
		names[string(workspace.ID)] = workspace.Name
	}
	for i := range rows {
		rows[i].Detail = names[workspaceOf[rows[i].ID]]
	}
	return nil
}
