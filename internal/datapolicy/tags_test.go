package datapolicy

import (
	"slices"
	"testing"
)

func TestParseTags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{name: "empty", raw: "", want: nil},
		{name: "one", raw: "pii", want: []string{"pii"}},
		{name: "two", raw: "pii,contact", want: []string{"contact", "pii"}},
		{name: "spaces trimmed", raw: " pii , contact ", want: []string{"contact", "pii"}},
		{name: "deduped", raw: "pii,pii", want: []string{"pii"}},
		{name: "underscore and dash", raw: "pii_col,dash-tag", want: []string{"dash-tag", "pii_col"}},
		{name: "uppercase refused", raw: "PII", wantErr: true},
		{name: "empty item refused", raw: "pii,,contact", wantErr: true},
		{name: "leading digit refused", raw: "1pii", wantErr: true},
		{name: "space inside refused", raw: "pii tag", wantErr: true},
		{name: "too long refused", raw: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseTags(c.raw)
			if c.wantErr {
				if err == nil {
					t.Fatalf("ParseTags(%q) = %v, want an error", c.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTags(%q): %v", c.raw, err)
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("ParseTags(%q) = %v, want %v", c.raw, got, c.want)
			}
		})
	}
}

func TestColumnTags(t *testing.T) {
	t.Parallel()
	props := map[string]string{
		ColumnTagProperty(1): "pii,contact",
		ColumnTagProperty(2): "bogus UPPER",
	}
	tags, err := ColumnTags(props, 1)
	if err != nil || !slices.Equal(tags, []string{"contact", "pii"}) {
		t.Fatalf("ColumnTags(col 1) = %v, %v", tags, err)
	}
	if tags, err := ColumnTags(props, 3); err != nil || len(tags) != 0 {
		t.Fatalf("ColumnTags(col 3, absent) = %v, %v", tags, err)
	}
	if _, err := ColumnTags(props, 2); err == nil {
		t.Fatalf("ColumnTags(col 2, unreadable) = %v, want an error", err)
	}
}

func TestFormatTags(t *testing.T) {
	t.Parallel()
	if got := FormatTags([]string{"contact", "pii"}); got != "contact,pii" {
		t.Fatalf("FormatTags = %q", got)
	}
}
