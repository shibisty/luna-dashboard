package version

import "testing"

func TestFromManifest(t *testing.T) {
	defer func(v string) { Version = v }(Version)
	Version = "dev"
	FromManifest([]byte(`{"name":"luna-dashboard","version":"1.2.3"}`))
	if Version != "1.2.3" {
		t.Fatalf("Version = %q, want 1.2.3", Version)
	}
	FromManifest([]byte(`{"name":"x"}`))
	FromManifest([]byte(`not json`))
	if Version != "1.2.3" {
		t.Fatalf("Version = %q after manifests without one, want 1.2.3", Version)
	}
}
