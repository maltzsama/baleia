package providers

import (
	"strings"
	"testing"

	"github.com/maltzsama/baleia/internal/connections"
)

// topicCatalogs gives a provider a catalog schema, the way Kafka's topic set
// will (#1064).
type topicCatalogs struct{ connections.Provider }

func (topicCatalogs) CatalogSchema() []connections.Field {
	return []connections.Field{{Key: "topics", Label: "Topics", Type: connections.FieldText, Required: true}}
}

func (t topicCatalogs) ValidateCatalog(values map[string]string) (map[string]string, error) {
	return connections.ValidateCatalogSchema(t.CatalogSchema(), values)
}

func TestWriteCatalogFields(t *testing.T) {
	t.Parallel()
	reg := registry(t, connections.DialerOptions{})
	pg, err := reg.Get(connections.KindPostgreSQL)
	if err != nil {
		t.Fatal(err)
	}

	var plain strings.Builder
	writeCatalogFields(&plain, pg, "###")
	if plain.Len() != 0 {
		t.Errorf("a type without a catalog schema wrote %q", plain.String())
	}

	var withTopics strings.Builder
	writeCatalogFields(&withTopics, topicCatalogs{pg}, "###")
	if got := withTopics.String(); !strings.Contains(got, "### Catalog fields") || !strings.Contains(got, "`topics`") {
		t.Errorf("catalog fields section = %q", got)
	}
}

func TestDocsPath(t *testing.T) {
	t.Parallel()
	reg := registry(t, connections.DialerOptions{})
	for _, p := range reg.All() {
		path := DocsPath(p)
		if _, documented := Pages(reg)[p.Kind()]; documented {
			if path != "connections/"+string(p.Kind()) {
				t.Errorf("%s: DocsPath = %q, want its page", p.Kind(), path)
			}
			continue
		}
		if path != "" {
			t.Errorf("%s has no page but DocsPath = %q", p.Kind(), path)
		}
	}
	if DocsPath(mustGet(t, reg, connections.KindPostgreSQL)) == "" {
		t.Error("a supported provider must have a docs path")
	}
}

func mustGet(t *testing.T, reg *connections.Registry, kind connections.Kind) connections.Provider {
	t.Helper()
	p, err := reg.Get(kind)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
