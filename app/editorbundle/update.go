// Package editorbundle takes the page editor's bundle from npm: the
// luna-studio package carries GrapesJS, its plugins and Luna's setup of them
// (dist/app/editor, dist/editor/luna-editor.js), with a manifest of every
// file's package, version and SHA-256 and the load order. `go run .
// editor:update [version]` puts a release of it into resources/editor, which
// the binary embeds; the dashboard needs no Node and no CDN at run time.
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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Package is the npm package the bundle comes from.
const Package = "luna-studio"

// DefaultRegistry is npm's.
const DefaultRegistry = "https://registry.npmjs.org"

// Limits of what is downloaded and unpacked.
const (
	maxTarball = 64 << 20
	maxFile    = 16 << 20
)

// The places of the bundle inside the package.
const (
	bundleDir  = "package/dist/app/editor/"
	editorFile = "package/dist/editor/luna-editor.js"
	// EditorScript is luna-studio's setup of the plugins, loaded after them.
	EditorScript = "luna-editor.js"
)

// File is an entry of manifest.json.
type File struct {
	File    string `json:"file"`
	Package string `json:"package"`
	Version string `json:"version"`
	Source  string `json:"source,omitempty"`
	SHA256  string `json:"sha256"`
}

// Load is the bundle's load order (luna-studio's src/editor/load.json).
type Load struct {
	Scripts    []string `json:"scripts"`
	Styles     []string `json:"styles"`
	TUIScripts []string `json:"tuiScripts"`
	TUIStyles  []string `json:"tuiStyles"`
}

// Manifest is resources/editor/manifest.json.
type Manifest struct {
	Studio string `json:"studio,omitempty"` // the luna-studio version it came from
	Load   *Load  `json:"load,omitempty"`
	Files  []File `json:"files"`
}

// Options of Update.
type Options struct {
	// Version: an exact version ("0.1.1") or a dist-tag ("latest", the default).
	Version string
	// Registry: npm's unless set (NPM_REGISTRY).
	Registry string
	// Dir: where the bundle goes (resources/editor).
	Dir string
	// HTTP client; http.DefaultClient with a timeout unless set.
	HTTP *http.Client
	// Check only: say what would change, write nothing.
	DryRun bool
}

// Result tells what an update did.
type Result struct {
	From, To string   // luna-studio versions (From is empty for a bundle that did not say)
	Changed  []string // "grapesjs-pages.js grapesjs-site-pages 2.5.0 → 2.5.1"
	Added    []string
	Removed  []string
}

// Unchanged reports whether the files are the same as before.
func (r Result) Unchanged() bool { return len(r.Changed)+len(r.Added)+len(r.Removed) == 0 }

var versionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)

// versionDoc is what the registry says about one version.
type versionDoc struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dist    struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

// Update downloads luna-studio from the registry, checks it (the
// registry's sha512 integrity of the tarball, then every file against the
// package's manifest) and replaces the bundle in opts.Dir with it.
func Update(ctx context.Context, opts Options) (Result, error) {
	var res Result
	if opts.Version == "" {
		opts.Version = "latest"
	}
	if !versionRe.MatchString(opts.Version) {
		return res, fmt.Errorf("not a version or a tag: %q", opts.Version)
	}
	if opts.Registry == "" {
		opts.Registry = DefaultRegistry
	}
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{Timeout: 2 * time.Minute}
	}
	if opts.Dir == "" {
		return res, errors.New("no directory for the bundle")
	}
	if old, err := readManifest(opts.Dir); err == nil {
		res.From = old.Studio
	}

	doc, err := fetchDoc(ctx, opts)
	if err != nil {
		return res, err
	}
	res.To = doc.Version
	tgz, err := download(ctx, opts.HTTP, doc.Dist.Tarball)
	if err != nil {
		return res, err
	}
	if err := checkIntegrity(tgz, doc.Dist.Integrity); err != nil {
		return res, err
	}
	files, err := unpack(tgz)
	if err != nil {
		return res, err
	}
	man, err := verify(files, doc.Version)
	if err != nil {
		return res, err
	}
	res.Changed, res.Added, res.Removed = diff(opts.Dir, man)
	if opts.DryRun {
		return res, nil
	}
	return res, write(opts.Dir, files, man)
}

func fetchDoc(ctx context.Context, opts Options) (*versionDoc, error) {
	u := strings.TrimRight(opts.Registry, "/") + "/" + Package + "/" + url.PathEscape(opts.Version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := opts.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("registry: %s has no version or tag %q", Package, opts.Version)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry: %s answered %s", u, resp.Status)
	}
	var doc versionDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}
	if doc.Name != Package || doc.Version == "" || doc.Dist.Tarball == "" {
		return nil, fmt.Errorf("registry: not a version of %s", Package)
	}
	if t, err := url.Parse(doc.Dist.Tarball); err != nil || (t.Scheme != "https" && t.Scheme != "http") {
		return nil, fmt.Errorf("registry: bad tarball address %q", doc.Dist.Tarball)
	}
	return &doc, nil
}

func download(ctx context.Context, c *http.Client, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: %s answered %s", u, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxTarball+1))
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if len(b) > maxTarball {
		return nil, fmt.Errorf("download: the package is over %d MiB", maxTarball>>20)
	}
	return b, nil
}

// checkIntegrity compares the tarball with the registry's Subresource
// Integrity string (sha512-<base64>).
func checkIntegrity(b []byte, integrity string) error {
	for _, part := range strings.Fields(integrity) {
		if want, ok := strings.CutPrefix(part, "sha512-"); ok {
			sum := sha512.Sum512(b)
			if base64.StdEncoding.EncodeToString(sum[:]) != want {
				return errors.New("the tarball does not match the registry's sha512 integrity")
			}
			return nil
		}
	}
	return fmt.Errorf("the registry gives no sha512 integrity for the tarball (%q)", integrity)
}

// unpack returns the bundle's files by name: dist/app/editor/* and luna-editor.js.
func unpack(tgz []byte) (map[string][]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(tgz))
	if err != nil {
		return nil, fmt.Errorf("package: %w", err)
	}
	tr := tar.NewReader(zr)
	out := map[string][]byte{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("package: %w", err)
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			continue
		}
		var name string
		switch {
		case h.Name == editorFile:
			name = EditorScript
		case strings.HasPrefix(h.Name, bundleDir):
			name = strings.TrimPrefix(h.Name, bundleDir)
		default:
			continue
		}
		// Flat names only: nothing can be written outside the folder.
		if name == "" || strings.ContainsAny(name, `/\`) || name != path.Base(name) || strings.HasPrefix(name, ".") {
			continue
		}
		if h.Size > maxFile {
			return nil, fmt.Errorf("package: %s is over %d MiB", name, maxFile>>20)
		}
		b, err := io.ReadAll(io.LimitReader(tr, maxFile+1))
		if err != nil {
			return nil, fmt.Errorf("package: %w", err)
		}
		out[name] = b
	}
	if _, ok := out["manifest.json"]; !ok {
		return nil, errors.New("package: no dist/app/editor/manifest.json (not a luna-studio with the editor bundle)")
	}
	if _, ok := out[EditorScript]; !ok {
		return nil, errors.New("package: no dist/editor/luna-editor.js")
	}
	return out, nil
}

// verify checks every file against the package's manifest, adds
// luna-editor.js to it and returns the manifest to write.
func verify(files map[string][]byte, version string) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	listed := map[string]bool{}
	for _, f := range m.Files {
		b, ok := files[f.File]
		if !ok {
			return nil, fmt.Errorf("manifest.json lists %s, the package does not have it", f.File)
		}
		if hexSum(b) != f.SHA256 {
			return nil, fmt.Errorf("%s: sha256 differs from manifest.json", f.File)
		}
		listed[f.File] = true
	}
	for n := range files {
		if !listed[n] && n != "manifest.json" && n != "README.md" && n != EditorScript {
			return nil, fmt.Errorf("%s is in the package but not in manifest.json", n)
		}
	}
	if m.Load != nil {
		for _, f := range concat(m.Load.Scripts, m.Load.Styles, m.Load.TUIScripts, m.Load.TUIStyles) {
			if !listed[f] {
				return nil, fmt.Errorf("manifest.json loads %s, which is not in the bundle", f)
			}
		}
	}
	m.Studio = version
	m.Files = append(m.Files, File{
		File: EditorScript, Package: Package, Version: version,
		Source: "npm " + Package + " dist/editor/luna-editor.js: Luna's setup of the plugins", SHA256: hexSum(files[EditorScript]),
	})
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].File < m.Files[j].File })
	return &m, nil
}

func concat(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func readManifest(dir string) (*Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var m Manifest
	return &m, json.Unmarshal(b, &m)
}

func diff(dir string, next *Manifest) (changed, added, removed []string) {
	old := map[string]File{}
	if m, err := readManifest(dir); err == nil {
		for _, f := range m.Files {
			old[f.File] = f
		}
	}
	seen := map[string]bool{}
	for _, f := range next.Files {
		seen[f.File] = true
		o, ok := old[f.File]
		switch {
		case !ok:
			added = append(added, fmt.Sprintf("%s  %s %s", f.File, f.Package, f.Version))
		case o.SHA256 != f.SHA256:
			v := f.Version
			if o.Version != f.Version {
				v = o.Version + " → " + f.Version
			}
			changed = append(changed, fmt.Sprintf("%s  %s %s", f.File, f.Package, v))
		}
	}
	for n, f := range old {
		if !seen[n] {
			removed = append(removed, fmt.Sprintf("%s  %s %s", n, f.Package, f.Version))
		}
	}
	sort.Strings(removed)
	return changed, added, removed
}

// write replaces the folder's bundle: the new files, the manifest, the
// README; files of the old bundle that are gone are removed.
func write(dir string, files map[string][]byte, m *Manifest) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	keep := map[string]bool{"manifest.json": true, "README.md": true}
	for _, f := range m.Files {
		keep[f.File] = true
		if err := os.WriteFile(filepath.Join(dir, f.File), files[f.File], 0o644); err != nil {
			return err
		}
	}
	if b, ok := files["README.md"]; ok {
		if err := os.WriteFile(filepath.Join(dir, "README.md"), b, 0o644); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() && !keep[e.Name()] && !strings.HasPrefix(e.Name(), ".") {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(b, '\n'), 0o644)
}
