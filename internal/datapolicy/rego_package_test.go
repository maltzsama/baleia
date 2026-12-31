package datapolicy

import "testing"

func TestRegoPackageRoundTrip(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"lake", "my-lake", `lake\test`, `a"b`, "lake with space"} {
		pkg := RegoPackage(name)
		if got := RegoPackageSuffix(pkg); got != name {
			t.Errorf("RegoPackageSuffix(RegoPackage(%q)) = %q, want %q", name, got, name)
		}
	}
	if got := RegoPackage("my-lake"); got != `catalogs["my-lake"]` {
		t.Errorf("RegoPackage(my-lake) = %q, want catalogs[\"my-lake\"]", got)
	}
	if got := RegoPackage("lake"); got != "catalogs.lake" {
		t.Errorf("RegoPackage(lake) = %q, want catalogs.lake", got)
	}
}
