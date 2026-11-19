package editorbundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sum(b string) string { s := sha256.Sum256([]byte(b)); return hex.EncodeToString(s[:]) }

// pkg is a luna-studio tarball with the given bundle files (name → contents).
func pkg(t *testing.T, version string, files map[string]string, extra map[string]string) []byte {
	t.Helper()
	m := Manifest{Studio: version, Load: &Load{Scripts: []string{"grapes.min.js"}, Styles: []string{"luna-theme.css"}}}
	for n, c := range files {
		m.Files = append(m.Files, File{File: n, Package: "x", Version: version, SHA256: sum(c)})
	}
	mj, _ := json.Marshal(m)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	add := func(name, body string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	add("package/package.json", `{"name":"luna-studio"}`)
	add("package/dist/app/editor/manifest.json", string(mj))
	add("package/dist/app/editor/README.md", "# bundle "+version)
	for n, c := range files {
		add("package/dist/app/editor/"+n, c)
	}
	add("package/dist/editor/luna-editor.js", "/* setup "+version+" */")
	add("package/dist/server/cli.js", "ignored")
	for n, c := range extra {
		add(n, c)
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

type registry struct {
	*httptest.Server
	tarballs map[string][]byte
	latest   string
	badSum   bool
}

func newRegistry(t *testing.T) *registry {
	r := &registry{tarballs: map[string][]byte{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if strings.HasPrefix(p, "/tarballs/") {
			b, ok := r.tarballs[strings.TrimPrefix(p, "/tarballs/")]
			if !ok {
				http.NotFound(w, req)
				return
			}
			_, _ = w.Write(b)
			return
		}
		v, ok := strings.CutPrefix(p, "/luna-studio/")
		if v == "latest" {
			v = r.latest
		}
		b, have := r.tarballs[v]
		if !ok || !have {
			http.NotFound(w, req)
			return
		}
		s := sha512.Sum512(b)
		integrity := "sha512-" + base64.StdEncoding.EncodeToString(s[:])
		if r.badSum {
			integrity = "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "luna-studio", "version": v,
			"dist": map[string]string{"tarball": r.URL + "/tarballs/" + v, "integrity": integrity},
		})
	}))
	t.Cleanup(r.Close)
	return r
}

func TestUpdate(t *testing.T) {
	reg := newRegistry(t)
	reg.tarballs["0.1.1"] = pkg(t, "0.1.1", map[string]string{"grapes.min.js": "g1", "luna-theme.css": "t1", "old-plugin.js": "o"}, nil)
	reg.tarballs["0.1.2"] = pkg(t, "0.1.2", map[string]string{"grapes.min.js": "g2", "luna-theme.css": "t1", "grapesjs-ruler.js": "r"}, nil)
	reg.latest = "0.1.2"
	dir := t.TempDir()
	// Something that is not part of the bundle in the folder: a dot file stays.
	_ = os.WriteFile(filepath.Join(dir, ".keep"), nil, 0o644)
	ctx := context.Background()

	res, err := Update(ctx, Options{Version: "0.1.1", Registry: reg.URL, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.To != "0.1.1" || len(res.Added) != 4 { // three files + luna-editor.js
		t.Fatalf("first update: %+v", res)
	}
	m, err := readManifest(dir)
	if err != nil || m.Studio != "0.1.1" || m.Load == nil || m.Load.Scripts[0] != "grapes.min.js" {
		t.Fatalf("manifest: %+v %v", m, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "luna-editor.js")); string(b) != "/* setup 0.1.1 */" {
		t.Fatalf("luna-editor.js: %q", b)
	}

	// Dry run: says what changes, writes nothing.
	res, err = Update(ctx, Options{Registry: reg.URL, Dir: dir, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.From != "0.1.1" || res.To != "0.1.2" || len(res.Changed) != 2 || len(res.Added) != 1 || len(res.Removed) != 1 {
		t.Fatalf("dry run: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "old-plugin.js")); err != nil {
		t.Fatal("the dry run removed a file")
	}

	// latest: the files that are gone are removed, the dot file stays.
	if _, err := Update(ctx, Options{Registry: reg.URL, Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old-plugin.js")); !os.IsNotExist(err) {
		t.Fatal("old-plugin.js is still there")
	}
	if _, err := os.Stat(filepath.Join(dir, ".keep")); err != nil {
		t.Fatal(".keep was removed")
	}
	for _, f := range []string{"grapesjs-ruler.js", "README.md", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	res, err = Update(ctx, Options{Version: "0.1.2", Registry: reg.URL, Dir: dir})
	if err != nil || !res.Unchanged() {
		t.Fatalf("again: %+v %v", res, err)
	}
}

func TestUpdateRefuses(t *testing.T) {
	ctx := context.Background()
	reg := newRegistry(t)
	dir := t.TempDir()
	try := func(name string, tgz []byte, want string) {
		t.Helper()
		reg.tarballs["9.9.9"] = tgz
		_, err := Update(ctx, Options{Version: "9.9.9", Registry: reg.URL, Dir: dir})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v, want %q", name, err, want)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 0 {
			t.Fatalf("%s: wrote %d files", name, len(entries))
		}
	}

	if _, err := Update(ctx, Options{Version: "1.0.0", Registry: reg.URL, Dir: dir}); err == nil || !strings.Contains(err.Error(), "no version") {
		t.Fatalf("unknown version: %v", err)
	}
	if _, err := Update(ctx, Options{Version: "../x", Registry: reg.URL, Dir: dir}); err == nil {
		t.Fatal("a path as a version")
	}

	good := map[string]string{"grapes.min.js": "g", "luna-theme.css": "t"}
	reg.badSum = true
	try("integrity", pkg(t, "9.9.9", good, nil), "integrity")
	reg.badSum = false

	// A file whose bytes are not the manifest's.
	bad := pkg(t, "9.9.9", good, map[string]string{"package/dist/app/editor/grapes.min.js": "tampered"})
	try("hash", bad, "sha256")
	// A file the manifest does not list.
	try("unlisted", pkg(t, "9.9.9", good, map[string]string{"package/dist/app/editor/extra.js": "x"}), "not in manifest.json")
	// The load order names a file the bundle lacks.
	try("load", pkg(t, "9.9.9", map[string]string{"grapes.min.js": "g"}, nil), "luna-theme.css")
	// Paths that try to leave the folder are not taken.
	tgz := pkg(t, "9.9.9", good, map[string]string{"package/dist/app/editor/../../../evil.js": "x"})
	reg.tarballs["9.9.9"] = tgz
	if _, err := Update(ctx, Options{Version: "9.9.9", Registry: reg.URL, Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil.js")); !os.IsNotExist(err) {
		t.Fatal("wrote outside the folder")
	}
}
