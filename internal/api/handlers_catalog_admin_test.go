package api

import (
	"testing"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/stretchr/testify/require"
)

func summary(id byte, name, origin string, provider *string) CatalogSummary {
	uid := openapi_types.UUID{15: id}
	return CatalogSummary{Id: &uid, Name: &name, Origin: origin, ProviderKind: provider}
}

func names(list []CatalogSummary) []string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = *c.Name
	}
	return out
}

func TestSortCatalogSummaries(t *testing.T) {
	t.Parallel()
	pg, trino := "postgresql", "trino"
	synced := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	older := synced.Add(-time.Hour)

	build := func() []CatalogSummary {
		b := summary(2, "bravo", "source", &trino)
		b.Connection = &EngineConnectionRef{Name: "Zeta"}
		b.MetadataSyncedAt = &synced
		a := summary(1, "Alpha", "native", nil)
		c := summary(3, "charlie", "source", &pg)
		c.Connection = &EngineConnectionRef{Name: "alpha"}
		c.MetadataSyncedAt = &older
		c.NeedsAttention = true
		return []CatalogSummary{b, a, c}
	}

	tests := []struct {
		name string
		key  ListAllCatalogsParamsSort
		desc bool
		want []string
	}{
		{"name ignores case", ListAllCatalogsParamsSortName, false, []string{"Alpha", "bravo", "charlie"}},
		{"name descending", ListAllCatalogsParamsSortName, true, []string{"charlie", "bravo", "Alpha"}},
		{"origin ties break by name", ListAllCatalogsParamsSortOrigin, false, []string{"Alpha", "bravo", "charlie"}},
		{"provider puts a missing one last", ListAllCatalogsParamsSortProvider, false, []string{"charlie", "bravo", "Alpha"}},
		{"provider descending still puts a missing one last", ListAllCatalogsParamsSortProvider, true, []string{"bravo", "charlie", "Alpha"}},
		{"connection puts a hidden one last", ListAllCatalogsParamsSortConnection, false, []string{"charlie", "bravo", "Alpha"}},
		{"sync time, oldest first, never last", ListAllCatalogsParamsSortMetadataSyncedAt, false, []string{"charlie", "bravo", "Alpha"}},
		{"sync time, newest first, never last", ListAllCatalogsParamsSortMetadataSyncedAt, true, []string{"bravo", "charlie", "Alpha"}},
		{"attention, needing it first when descending", ListAllCatalogsParamsSortAttention, true, []string{"charlie", "Alpha", "bravo"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			list := build()
			sortCatalogSummaries(list, tt.key, tt.desc)
			require.Equal(t, tt.want, names(list))
		})
	}

	t.Run("equal names break by id so a page never moves", func(t *testing.T) {
		t.Parallel()
		list := []CatalogSummary{summary(9, "same", "source", nil), summary(4, "same", "source", nil)}
		sortCatalogSummaries(list, ListAllCatalogsParamsSortName, false)
		require.Equal(t, byte(4), list[0].Id[15])
	})
}

func TestCatalogSortKey(t *testing.T) {
	t.Parallel()
	require.Equal(t, ListAllCatalogsParamsSortName, catalogSortKey(nil))
	key := ListAllCatalogsParamsSortOrigin
	require.Equal(t, ListAllCatalogsParamsSortOrigin, catalogSortKey(&key))
}

func TestSortCatalogSummaries_fractionalSeconds(t *testing.T) {
	t.Parallel()
	whole := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	half := whole.Add(500 * time.Millisecond)
	a := summary(1, "whole", "native", nil)
	a.MetadataSyncedAt = &whole
	b := summary(2, "half", "native", nil)
	b.MetadataSyncedAt = &half

	// The text form of "…:00Z" sorts after "…:00.5Z"; the instants do not.
	list := []CatalogSummary{b, a}
	sortCatalogSummaries(list, ListAllCatalogsParamsSortMetadataSyncedAt, false)
	require.Equal(t, []string{"whole", "half"}, names(list))
	sortCatalogSummaries(list, ListAllCatalogsParamsSortMetadataSyncedAt, true)
	require.Equal(t, []string{"half", "whole"}, names(list))
}

func TestInvalidCatalogSort(t *testing.T) {
	t.Parallel()
	require.Empty(t, invalidCatalogSort(nil, nil))
	ok, order := ListAllCatalogsParamsSortProvider, Desc
	require.Empty(t, invalidCatalogSort(&ok, &order))

	bad, badOrder := ListAllCatalogsParamsSort("unknown"), ListAllCatalogsParamsOrder("descending")
	require.Equal(t,
		[]FieldError{{Field: "sort", Code: FieldCodeNotAllowed}, {Field: "order", Code: FieldCodeNotAllowed}},
		invalidCatalogSort(&bad, &badOrder))
}
