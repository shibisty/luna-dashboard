// Package bootstrap builds the application: its configuration and providers.
package bootstrap

import (
	"os"

	"fullstack"
	database "fullstack-orm"
	auth "fullstack-passport"
	"orm"
	postgres "orm-postgres"
	"passport"
	"passport-local"

	"luna-dashboard/app/admin"
	"luna-dashboard/app/apps"
	"luna-dashboard/app/authapi"
	"luna-dashboard/app/editorbundle"
	"luna-dashboard/app/filesapi"
	"luna-dashboard/app/formsapi"
	"luna-dashboard/app/pagesapi"
	"luna-dashboard/app/providers"
	"luna-dashboard/app/sessions"
	"luna-dashboard/app/studio"
	"luna-dashboard/app/users"
	"luna-dashboard/app/vaultapi"
	"luna-dashboard/database/migrations"
	"luna-dashboard/database/seeders"
)

// NewApp creates the application with every provider registered. Tests pass
// Options to choose the .env files and the log output.
func NewApp(opts ...fullstack.Options) (*fullstack.App, error) {
	app, err := fullstack.New(opts...)
	if err != nil {
		return nil, err
	}
	err = app.Register(
		&database.Provider{
			Drivers:    map[string]func(string) orm.Driver{"postgres": postgres.Driver},
			Migrations: migrations.All,
			Seeders: []database.Seeder{
				{Name: "Platform", Run: seeders.Platform(os.Stdout)}, // the owner and Luna's own projects
				{Name: "Users", Run: seeders.Users},                  // the demo account (local, testing)
			},
		},
		&users.Provider{},
		&apps.Provider{},
		&authapi.Provider{},
		&pagesapi.Provider{},
		&filesapi.Provider{},
		&formsapi.Provider{},
		&vaultapi.Provider{},
		&studio.Provider{},
		&admin.Provider{},
		&auth.Provider{
			// The local strategy checks emails and passwords against the users table.
			Strategies: []passport.Strategy{local.New(users.Verify(app))},
			// Sessions live in the database (passport_sessions), not in memory.
			Sessions: sessions.Store{App: app},
		},
		&providers.RouteProvider{},
	)
	// go run . editor:update [version]: the page editor's bundle from npm (luna-studio).
	app.AddCommand(editorbundle.Command())
	// go run . admin:grant|admin:revoke <email>, admin:list: who may use Luna Admin.
	app.AddCommand(admin.Commands()...)
	return app, err
}
