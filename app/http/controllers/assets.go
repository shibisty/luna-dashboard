package controllers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"

	"fullstack/web"

	"luna-dashboard/resources"
)

// EditorFile is one file of the page editor's bundle (resources/editor).
type EditorFile struct {
	File    string `json:"file"`
	Package string `json:"package"`
	Version string `json:"version"`
	Source  string `json:"source"`
	SHA256  string `json:"sha256"`
	data    []byte
}

// URL is where the dashboard serves the file; the hash in the query makes
// a new version a new URL, so the browser may keep the old one forever.
func (f EditorFile) URL() string { return "/assets/editor/" + f.File + "?v=" + f.SHA256[:12] }

var bundle struct {
	once   sync.Once
	files  map[string]*EditorFile
	load   EditorLoad
	studio string // the luna-studio release the bundle came from
	err    error
}

// EditorLoad is the bundle's load order. luna-studio writes it into
// manifest.json (`load`, from its src/editor/load.json), so a plugin it adds
// needs no change here; luna-editor.js (the setup) goes after the scripts.
type EditorLoad struct {
	Scripts    []string `json:"scripts"`
	Styles     []string `json:"styles"`
	TUIScripts []string `json:"tuiScripts"`
	TUIStyles  []string `json:"tuiStyles"`
}

// defaultLoad is the order for a bundle whose manifest has none (luna-studio
// before 0.1.1); scripts it does not have are skipped.
var defaultLoad = EditorLoad{
	Scripts: []string{
		"grapes.min.js", "grapesjs-locale-ru.js", "grapesjs-preset-webpage.js", "grapesjs-blocks-basic.js",
		"grapesjs-plugin-forms.js", "grapesjs-navbar.js", "grapesjs-tabs.js", "grapesjs-component-countdown.js",
		"grapesjs-custom-code.js", "grapesjs-tooltip.js", "grapesjs-typed.js", "grapesjs-parser-postcss.js",
		"grapesjs-style-gradient.js", "grapesjs-style-bg.js", "grapesjs-style-filter.js", "grapesjs-plugin-export.js",
		"grapesjs-tui-image-editor.js", "grapesjs-cloud-assets.js", "grapesjs-sidebar-tools.js", "grapesjs-ruler.js",
		"grapesjs-context-menu.js", "grapesjs-fonts.js", "grapesjs-scripts.js", "grapesjs-pages.js", "grapesjs-storage.js",
	},
	Styles:     []string{"grapes.min.css", "grapick.min.css", "luna-theme.css"},
	TUIScripts: []string{"tui-code-snippet.min.js", "tui-color-picker.min.js", "tui-image-editor.min.js"},
	TUIStyles:  []string{"tui-color-picker.min.css", "tui-image-editor.min.css"},
}

// EditorLoadOrder is the bundle's load order, luna-editor.js last.
func EditorLoadOrder() (EditorLoad, error) {
	if _, err := EditorBundle(); err != nil {
		return EditorLoad{}, err
	}
	return bundle.load, nil
}

// EditorStudio is the luna-studio release the bundle came from ("" for a
// bundle whose manifest does not say).
func EditorStudio() string {
	if _, err := EditorBundle(); err != nil {
		return ""
	}
	return bundle.studio
}

// EditorBundle reads the bundle and checks every file against
// manifest.json: a file without its entry, or with another hash, is an
// error (the test suite and the editor page both report it).
func EditorBundle() (map[string]*EditorFile, error) {
	bundle.once.Do(func() { bundle.files, bundle.load, bundle.studio, bundle.err = loadBundle(resources.Editor) })
	return bundle.files, bundle.err
}

func loadBundle(fsys fs.FS) (map[string]*EditorFile, EditorLoad, string, error) {
	files, m, err := readBundle(fsys)
	if err != nil {
		return nil, EditorLoad{}, "", err
	}
	load := defaultLoad
	explicit := m.Load != nil
	if explicit {
		load = *m.Load
	}
	pick := func(list []string) ([]string, error) {
		out := make([]string, 0, len(list))
		for _, f := range list {
			if _, ok := files[f]; ok {
				out = append(out, f)
			} else if explicit {
				return nil, fmt.Errorf("editor bundle: manifest.json loads %s, which is not in the bundle", f)
			}
		}
		return out, nil
	}
	var res EditorLoad
	for _, p := range []struct {
		dst *[]string
		src []string
	}{{&res.Scripts, load.Scripts}, {&res.Styles, load.Styles}, {&res.TUIScripts, load.TUIScripts}, {&res.TUIStyles, load.TUIStyles}} {
		if *p.dst, err = pick(p.src); err != nil {
			return nil, EditorLoad{}, "", err
		}
	}
	if _, ok := files["luna-editor.js"]; !ok {
		return nil, EditorLoad{}, "", fmt.Errorf("editor bundle: no luna-editor.js (go run . editor:update)")
	}
	res.Scripts = append(res.Scripts, "luna-editor.js")
	return files, res, m.Studio, nil
}

type bundleManifest struct {
	Studio string        `json:"studio"`
	Load   *EditorLoad   `json:"load"`
	Files  []*EditorFile `json:"files"`
}

func readBundle(fsys fs.FS) (map[string]*EditorFile, *bundleManifest, error) {
	raw, err := fs.ReadFile(fsys, "manifest.json")
	if err != nil {
		return nil, nil, err
	}
	var m bundleManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("editor manifest: %w", err)
	}
	out := map[string]*EditorFile{}
	for _, f := range m.Files {
		data, err := fs.ReadFile(fsys, f.File)
		if err != nil {
			return nil, nil, fmt.Errorf("editor bundle: %w", err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != f.SHA256 {
			return nil, nil, fmt.Errorf("editor bundle: %s has sha256 %s, manifest.json says %s", f.File, got, f.SHA256)
		}
		f.data = data
		out[f.File] = f
	}
	names, _ := fs.Glob(fsys, "*.*")
	var extra []string
	for _, n := range names {
		if _, ok := out[n]; !ok && n != "manifest.json" && n != "README.md" {
			extra = append(extra, n)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return nil, nil, fmt.Errorf("editor bundle: not in manifest.json: %s", strings.Join(extra, ", "))
	}
	return out, &m, nil
}

// EditorAsset serves a file of the editor's bundle: immutable for a year
// when asked for by its hash (?v=), five minutes otherwise.
func EditorAsset(c *web.Ctx) error {
	files, err := EditorBundle()
	if err != nil {
		return err
	}
	f, ok := files[c.Param("file")]
	if !ok {
		return web.ErrNotFound
	}
	h := c.W.Header()
	tag := `"` + f.SHA256[:32] + `"`
	h.Set("ETag", tag)
	if c.Query("v") == f.SHA256[:12] {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "public, max-age=300")
	}
	switch path.Ext(f.File) {
	case ".js":
		h.Set("Content-Type", "text/javascript; charset=utf-8")
	case ".css":
		h.Set("Content-Type", "text/css; charset=utf-8")
	case ".html": // grapesjs-cloud-assets' sign-in callbacks
		h.Set("Content-Type", "text/html; charset=utf-8")
	case ".woff2":
		h.Set("Content-Type", "font/woff2")
	case ".woff":
		h.Set("Content-Type", "font/woff")
	}
	if c.R.Header.Get("If-None-Match") == tag {
		c.W.WriteHeader(http.StatusNotModified)
		return nil
	}
	c.W.WriteHeader(http.StatusOK)
	if c.R.Method != http.MethodHead {
		_, err = c.W.Write(f.data)
	}
	return err
}
