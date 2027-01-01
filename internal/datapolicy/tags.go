package datapolicy

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/maltzsama/baleia/internal/db"
)

// ColumnTagProperty is the table property that holds a column's tags, keyed by
// column id (ADR 0033): tag.column.<column id> = "pii,contact".
func ColumnTagProperty(columnID int64) string {
	return db.TablePropTagColumnPrefix + strconv.FormatInt(columnID, 10)
}

// maxTagLen bounds a tag's length (ADR 0033: a tag is a short lowercase name).
const maxTagLen = 32

// ParseTags splits a tag value into its canonical tags: sorted, deduplicated
// lowercase names. An empty value means no tags. A value with anything else
// returns an error naming the item.
func ParseTags(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	return NormalizeTags(strings.Split(raw, ","))
}

// NormalizeTags validates tags and returns them sorted and deduplicated. A tag
// is a short lowercase name: it starts with a lowercase letter and holds only
// lowercase letters, digits, "_" and "-".
func NormalizeTags(tags []string) ([]string, error) {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		tag := strings.TrimSpace(t)
		if !validTag(tag) {
			return nil, fmt.Errorf("tag %q is not a short lowercase name", tag)
		}
		if !seen[tag] {
			seen[tag] = true
			out = append(out, tag)
		}
	}
	slices.Sort(out)
	return out, nil
}

// FormatTags renders canonical tags as a tag property value: "pii,contact".
func FormatTags(tags []string) string {
	return strings.Join(tags, ",")
}

// ColumnTags returns the canonical tags of one column from the table's
// properties, keyed by column id; nil when the column has no tags. An
// unreadable value is an error, so the caller surfaces it instead of guessing.
func ColumnTags(properties map[string]string, columnID int64) ([]string, error) {
	raw, ok := properties[ColumnTagProperty(columnID)]
	if !ok || raw == "" {
		return nil, nil
	}
	return ParseTags(raw)
}

func validTag(tag string) bool {
	if tag == "" || len(tag) > maxTagLen {
		return false
	}
	for i, r := range tag {
		switch {
		case r >= 'a' && r <= 'z':
		case i > 0 && r >= '0' && r <= '9':
		case i > 0 && (r == '_' || r == '-'):
		default:
			return false
		}
	}
	return true
}
