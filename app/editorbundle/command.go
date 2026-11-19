package editorbundle

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"

	"fullstack"

	"luna-dashboard/resources"
)

// Command is `editor:update [version]`: the editor bundle from npm's
// luna-studio (latest unless a version or tag is given) into
// resources/editor. Rebuild the binary afterwards: it embeds the folder.
func Command() fullstack.Command {
	return fullstack.Command{
		Name:        "editor:update",
		Usage:       "[version|tag] [--registry URL] [--dry-run]",
		Description: "Take the page editor's bundle from npm (luna-studio) into resources/editor",
		Run: func(ctx context.Context, app *fullstack.App, args []string) error {
			fs := flag.NewFlagSet("editor:update", flag.ContinueOnError)
			fs.SetOutput(app.Stderr)
			registry := fs.String("registry", envOr("NPM_REGISTRY", DefaultRegistry), "npm registry")
			dry := fs.Bool("dry-run", false, "show what would change, write nothing")
			// Flags may come after the version too.
			var pos []string
			for len(args) > 0 {
				if err := fs.Parse(args); err != nil {
					return err
				}
				args = fs.Args()
				if len(args) > 0 {
					pos, args = append(pos, args[0]), args[1:]
				}
			}
			if len(pos) > 1 {
				return fmt.Errorf("editor:update takes one version, got %v", pos)
			}
			version := "latest"
			if len(pos) == 1 {
				version = pos[0]
			}
			res, err := Update(ctx, Options{Version: version, Registry: *registry, Dir: resources.EditorDir(), DryRun: *dry})
			if err != nil {
				return err
			}
			Report(app.Stdout, res, *dry)
			return nil
		},
	}
}

// Report prints what an update did (or would do).
func Report(w io.Writer, r Result, dry bool) {
	from := r.From
	if from == "" {
		from = "?"
	}
	verb := "updated"
	if dry {
		verb = "would update"
	}
	if r.Unchanged() {
		fmt.Fprintf(w, "The editor bundle is luna-studio %s already: nothing changed.\n", r.To)
		return
	}
	fmt.Fprintf(w, "luna-studio %s → %s: %s resources/editor\n", from, r.To, verb)
	for _, l := range []struct {
		title string
		items []string
	}{{"changed", r.Changed}, {"added", r.Added}, {"removed", r.Removed}} {
		for _, it := range l.items {
			fmt.Fprintf(w, "  %-8s %s\n", l.title, it)
		}
	}
	if !dry {
		fmt.Fprintln(w, "Rebuild the binary (it embeds the bundle): go test ./tests -run Editor, then docker compose build luna-dashboard.")
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
