// Command luna-dashboard is the application: with no arguments it serves HTTP,
// otherwise it runs a console command (go run . list); `healthcheck` probes
// the running server's /healthz (for Docker and Kubernetes).
package main

import (
	"context"
	_ "embed"
	"log"
	"os"

	"luna-dashboard/app/version"
	"luna-dashboard/bootstrap"
)

// manifest is gtr.json: the dashboard's version comes from it.
//
//go:embed gtr.json
var manifest []byte

func main() {
	version.FromManifest(manifest)
	if len(os.Args) == 2 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	app, err := bootstrap.NewApp()
	if err != nil {
		log.Fatal(err)
	}
	if code, ok := app.Console(os.Args[1:]); ok {
		os.Exit(code)
	}
	if err := app.Run(context.Background()); err != nil {
		app.Log.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
