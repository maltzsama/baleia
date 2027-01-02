package datapolicy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The data bundle is a public, versioned contract (ADR 0028): operators may
// bring their own Rego that reads it. Changing its shape is a FormatVersion
// bump, released with the Rego that reads it.
const (
	// FormatVersion is the bundle data contract the release Rego reads.
	FormatVersion = 1
	// FormatVersionRego is the bundle contract for a revision that carries a
	// catalog's hosted Rego (ADR 0034): format_version 2 adds the Rego files
	// and the tags the Rego reads. An engine with an older plugin release
	// denies a bundle it does not know instead of ignoring the Rego.
	FormatVersionRego = 2
	// DataRoot is the bundle's data root. The policy bundle claims baleia/core
	// and baleia/trino, so a data bundle can never replace the policy code.
	DataRoot = "baleia/bundle"
	// RegoRoot is the bundle root of the catalogs' hosted Rego files (ADR 0034).
	RegoRoot = "catalogs"
	// TagsRoot is the bundle root of data.tags (ADR 0033).
	TagsRoot = "tags"
	// SigningKeyID is the key id OPA's bundle verification config names.
	SigningKeyID = "baleia"
)

// SubjectEntry is one Trino identity in the bundle's subject map.
type SubjectEntry struct {
	User           string   `json:"user,omitempty"`
	ServiceAccount string   `json:"service_account,omitempty"`
	Teams          []string `json:"teams"`
	Groups         []string `json:"groups"`
}

// TablePolicies are one table's row policies and column masks in the bundle.
type TablePolicies struct {
	RowPolicies []RowPolicy             `json:"row_policies,omitempty"`
	ColumnMasks map[string][]ColumnMask `json:"column_masks,omitempty"`
}

// RowPolicy is a row filter in the bundle.
type RowPolicy struct {
	Name  string    `json:"name"`
	Mode  Mode      `json:"mode"`
	To    []Subject `json:"to"`
	Using string    `json:"using"`
}

// ColumnMask is a column mask in the bundle.
type ColumnMask struct {
	Name       string    `json:"name"`
	Priority   int32     `json:"priority"`
	To         []Subject `json:"to"`
	Expression string    `json:"expression"`
}

// CatalogContent is the published policies of one Baleia catalog: the names
// it has on the engines that enforce data policies, its tables by schema and
// name (the form), or its hosted Rego (ADR 0034; a catalog uses one, never
// both), and its column tags (ADR 0033, data.tags for Rego).
type CatalogContent struct {
	Names  []string                             `json:"names"`
	Tables map[string]map[string]*TablePolicies `json:"tables,omitempty"`
	Rego   *CatalogRego                         `json:"rego,omitempty"`
	// RegoAllow reports whether the hosted Rego defines an allow rule; when it
	// does, an answer other than true denies (ADR 0034).
	RegoAllow bool `json:"rego_allow,omitempty"`
	// TagMasks are the catalog's published masks by tag (ADR 0033). They are
	// expanded into Tables when a revision is built (and again when the
	// metadata sync changes the columns or their tags); the bundle carries
	// only the expanded column masks.
	TagMasks []TagMask `json:"tag_masks,omitempty"`
}

// HasPolicies reports whether the catalog carries policies: form tables, masks
// by tag or a hosted Rego (ADR 0034). A Rego catalog has no Tables and is
// still policied; so is a catalog whose masks by tag match no column yet.
func (c CatalogContent) HasPolicies() bool {
	return len(c.Tables) > 0 || len(c.TagMasks) > 0 || c.Rego != nil
}

// Content is what a revision publishes: every catalog's policies, keyed by
// the catalog's id, the subject map and the column tags. A revision stores it
// as JSON; the bundle is derived from it.
type Content struct {
	Catalogs map[string]CatalogContent `json:"catalogs"`
	Subjects map[string]SubjectEntry   `json:"subjects"`
	// Tags is data.tags: catalog → schema → table → column → tags (ADR 0033).
	Tags map[string]map[string]map[string]map[string][]string `json:"tags,omitempty"`
}

// regoEntry is one hosted Rego catalog in the bundle's data.
type regoEntry struct {
	Suffix string `json:"suffix"`
	Allow  bool   `json:"allow,omitempty"`
}

// bundleData is the bundle's data.json: format_version 1, or 2 when the
// revision carries hosted Rego (ADR 0034).
type bundleData struct {
	FormatVersion int                                             `json:"format_version"`
	Revision      string                                          `json:"revision"`
	NotAfter      string                                          `json:"not_after"`
	Subjects      map[string]SubjectEntry                         `json:"subjects"`
	Tables        map[string]map[string]map[string]*TablePolicies `json:"tables"`
	// Rego maps each engine catalog name that a catalog's hosted Rego answers
	// for to its package suffix (catalogs.<suffix>) and whether it defines an
	// allow rule (an undefined allow then denies). Omitted in version 1.
	Rego map[string]regoEntry `json:"rego,omitempty"`
}

// CatalogContentOf turns a catalog's enabled, valid policies into its
// published content under names. Disabled policies are left out; the caller
// refuses to publish invalid ones first (PublishProblems). Masks by tag are
// kept in TagMasks and expanded into Tables for columns (ADR 0033); a column
// that already has an explicit mask keeps it.
func CatalogContentOf(names []string, policies []Policy, columns CatalogColumns) CatalogContent {
	out := CatalogContent{Names: slices.Sorted(slices.Values(names)), Tables: map[string]map[string]*TablePolicies{}}
	for _, p := range policies {
		if p.State != StateEnabled || p.Validation != ValidationValid {
			continue
		}
		if p.Kind == KindTagMask {
			continue
		}
		if out.Tables[p.Target.Schema] == nil {
			out.Tables[p.Target.Schema] = map[string]*TablePolicies{}
		}
		t := out.Tables[p.Target.Schema][p.Target.Table]
		if t == nil {
			t = &TablePolicies{}
			out.Tables[p.Target.Schema][p.Target.Table] = t
		}
		switch p.Kind {
		case KindRowFilter:
			t.RowPolicies = append(t.RowPolicies, RowPolicy{Name: p.Name, Mode: p.Mode, To: p.Subjects, Using: p.Compiled})
		case KindColumnMask:
			if t.ColumnMasks == nil {
				t.ColumnMasks = map[string][]ColumnMask{}
			}
			t.ColumnMasks[p.Target.Column] = append(t.ColumnMasks[p.Target.Column],
				ColumnMask{Name: p.Name, Priority: p.Priority, To: p.Subjects, Expression: p.Compiled})
		}
	}
	out.TagMasks = catalogTagMasks(policies)
	addTagMasks(out.Tables, out.TagMasks, columns)
	for _, tables := range out.Tables {
		for _, t := range tables {
			slices.SortFunc(t.RowPolicies, func(a, b RowPolicy) int { return strings.Compare(a.Name, b.Name) })
			for column := range t.ColumnMasks {
				slices.SortFunc(t.ColumnMasks[column], func(a, b ColumnMask) int { return strings.Compare(a.Name, b.Name) })
			}
		}
	}
	return out
}

// NameConflicts lists the engine catalog names that two published catalogs
// share. The bundle keys tables by that name for every engine, so a shared
// name would apply one catalog's policies to the other's tables.
func (c Content) NameConflicts() []string {
	owner := map[string]string{}
	var conflicts []string
	for _, id := range slices.Sorted(maps.Keys(c.Catalogs)) {
		for _, name := range c.Catalogs[id].Names {
			if other, taken := owner[name]; taken && other != id {
				conflicts = append(conflicts, name)
				continue
			}
			owner[name] = id
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(conflicts)))
}

// Bundle builds a revision's signed data bundle: a gzipped tarball with the
// manifest (revision and root), data.json and .signatures.json, the way
// `opa build --signing-key` lays it out. The tarball is deterministic for the
// same revision, content and key.
func Bundle(rev Revision, content Content, key *rsa.PrivateKey) ([]byte, error) {
	if key == nil {
		return nil, fmt.Errorf("datapolicy bundle: no signing key")
	}
	if conflicts := content.NameConflicts(); len(conflicts) > 0 {
		return nil, fmt.Errorf("datapolicy bundle: catalog names shared by two catalogs: %s", strings.Join(conflicts, ", "))
	}
	formatVersion := FormatVersion
	regoFiles := map[string][]byte{}
	regoNames := map[string]regoEntry{}
	for _, catalog := range content.Catalogs {
		if catalog.Rego == nil {
			continue
		}
		formatVersion = FormatVersionRego
		suffix := RegoPackageSuffix(catalog.Rego.Package)
		if suffix == "" || strings.ContainsAny(suffix, "/\x00") {
			return nil, fmt.Errorf("datapolicy bundle: invalid Rego package %q", catalog.Rego.Package)
		}
		file := RegoRoot + "/" + suffix + ".rego"
		if _, dup := regoFiles[file]; dup {
			return nil, fmt.Errorf("datapolicy bundle: two catalogs share the Rego package %s", catalog.Rego.Package)
		}
		regoFiles[file] = []byte(catalog.Rego.Policy)
		for _, name := range catalog.Names {
			regoNames[name] = regoEntry{Suffix: suffix, Allow: catalog.Rego.Allow}
		}
	}
	data := bundleData{
		FormatVersion: formatVersion,
		Revision:      rev.ID.String(),
		NotAfter:      rev.NotAfter.UTC().Format(time.RFC3339),
		Subjects:      content.Subjects,
		Tables:        map[string]map[string]map[string]*TablePolicies{},
	}
	if data.Subjects == nil {
		data.Subjects = map[string]SubjectEntry{}
	}
	if len(regoNames) > 0 {
		data.Rego = regoNames
	}
	for _, catalog := range content.Catalogs {
		if catalog.Rego != nil {
			continue
		}
		for _, name := range catalog.Names {
			data.Tables[name] = catalog.Tables
		}
	}
	dataJSON, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("datapolicy bundle: encode data: %w", err)
	}
	roots := []string{DataRoot}
	if len(regoFiles) > 0 {
		roots = append(roots, RegoRoot, TagsRoot)
	}
	manifest, err := json.Marshal(map[string]any{"revision": rev.ID.String(), "roots": roots})
	if err != nil {
		return nil, fmt.Errorf("datapolicy bundle: encode manifest: %w", err)
	}
	files := map[string][]byte{".manifest": manifest, DataRoot + "/data.json": dataJSON}
	maps.Copy(files, regoFiles)
	if len(regoFiles) > 0 {
		tags := content.Tags
		if tags == nil {
			tags = map[string]map[string]map[string]map[string][]string{}
		}
		tagsJSON, err := json.Marshal(tags)
		if err != nil {
			return nil, fmt.Errorf("datapolicy bundle: encode tags: %w", err)
		}
		files[TagsRoot+"/data.json"] = tagsJSON
	}
	signatures, err := signBundle(files, key)
	if err != nil {
		return nil, err
	}
	files[".signatures.json"] = signatures
	return writeTarball(files)
}

func writeTarball(files map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		hdr := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(files[name])), ModTime: time.Unix(0, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(files[name]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// signBundle produces .signatures.json the way `opa build --signing-key`
// does: one RS256 JWT listing every file with the SHA-256 of its canonical
// content (JSON files are hashed over their parsed form, keys sorted).
func signBundle(files map[string][]byte, key *rsa.PrivateKey) ([]byte, error) {
	type fileInfo struct {
		Name      string `json:"name"`
		Hash      string `json:"hash"`
		Algorithm string `json:"algorithm"`
	}
	infos := make([]fileInfo, 0, len(files))
	for _, name := range slices.Sorted(maps.Keys(files)) {
		sum, err := opaFileHash(name, files[name])
		if err != nil {
			return nil, err
		}
		infos = append(infos, fileInfo{Name: name, Hash: sum, Algorithm: "SHA-256"})
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"files": infos})
	token.Header["kid"] = SigningKeyID
	signed, err := token.SignedString(key)
	if err != nil {
		return nil, fmt.Errorf("datapolicy bundle: sign: %w", err)
	}
	return json.Marshal(map[string]any{"signatures": []string{signed}})
}

// opaFileHash mirrors OPA's bundle hashing (v1/bundle/hash.go): structured
// files are parsed with numbers kept literal, then walked with object keys
// sorted; primitives are JSON-encoded without HTML escaping.
func opaFileHash(name string, content []byte) (string, error) {
	h := sha256.New()
	if !strings.HasSuffix(name, ".json") && name != ".manifest" {
		h.Write(content)
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", fmt.Errorf("datapolicy bundle: parse %s: %w", name, err)
	}
	if err := hashWalk(h, value); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashWalk(h hash.Hash, v any) error {
	switch x := v.(type) {
	case map[string]any:
		h.Write([]byte("{"))
		for i, key := range slices.Sorted(maps.Keys(x)) {
			if i > 0 {
				h.Write([]byte(","))
			}
			if err := hashPrimitive(h, key); err != nil {
				return err
			}
			h.Write([]byte(":"))
			if err := hashWalk(h, x[key]); err != nil {
				return err
			}
		}
		h.Write([]byte("}"))
	case []any:
		h.Write([]byte("["))
		for i, e := range x {
			if i > 0 {
				h.Write([]byte(","))
			}
			if err := hashWalk(h, e); err != nil {
				return err
			}
		}
		h.Write([]byte("]"))
	default:
		return hashPrimitive(h, x)
	}
	return nil
}

func hashPrimitive(h hash.Hash, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	h.Write(bytes.TrimRight(buf.Bytes(), "\n"))
	return nil
}

// ParseSigningKey reads the PEM RSA private key that signs the bundles,
// PKCS #1 or PKCS #8.
func ParseSigningKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, fmt.Errorf("datapolicy signing key: no PEM block")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("datapolicy signing key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("datapolicy signing key: not an RSA key")
	}
	return key, nil
}
