// Package seeders fills the database (go run . db:seed).
package seeders

import (
	"context"
	"errors"

	"fullstack"

	"luna-dashboard/app/users"
)

// Users creates the demo account demo@example.com / password, only with
// APP_ENV=local or testing: a known password has no place in production.
func Users(ctx context.Context, app *fullstack.App) error {
	if !app.IsLocal() && !app.IsTesting() {
		return nil
	}
	svc, err := fullstack.Make[*users.Service](app)
	if err != nil {
		return err
	}
	_, err = svc.Register(ctx, "Demo", "demo@example.com", "password")
	if errors.Is(err, users.ErrEmailTaken) {
		return nil // seeded before
	}
	return err
}
