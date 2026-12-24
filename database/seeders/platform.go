package seeders

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"fullstack"
	"luna-keys"
	"orm"

	"luna-dashboard/app/admin"
	"luna-dashboard/app/apps"
	"luna-dashboard/app/models"
	"luna-dashboard/app/users"
)

// The platform seed: the developer account Luna's own projects belong to,
// and an application with a server key for each of those projects, so
// that a fresh installation (a new cluster, a recreated database) needs no
// clicking in the dashboard. Add a project to Projects and run
// `go run . db:seed --only Platform` again: what exists is kept.

// Owner is the developer account of Luna's own projects. Its password is
// LUNA_OWNER_PASSWORD when the account is created (later runs never change
// it); without the variable a random one is generated and printed once.
var Owner = OwnerSeed{Name: "Alexander", Email: "shibisty.a.wezom@gmail.com", PasswordEnv: "LUNA_OWNER_PASSWORD"}

// Projects are the owner's applications. An application is found by its
// name: renaming it in the dashboard makes the next seed create another.
var Projects = []AppSeed{
	{
		Name: "GTR Registry",
		Keys: []KeySeed{{
			// The gtr registry backend: its users are luna-auth users of
			// this application (their API tokens are kept in user data),
			// package archives are luna-files files.
			Name: "Registry backend",
			Env:  "LUNA_SEED_GTR_REGISTRY_KEY",
			// The packages are entries of a luna-pages template.
			Scopes: []keys.Scope{
				keys.AuthLogin, keys.AuthUsersRead, keys.AuthDataRead, keys.AuthDataWrite,
				keys.FilesRead, keys.FilesWrite, keys.PagesRead, keys.PagesWrite,
			},
		}},
	},
}

// OwnerSeed is a developer account.
type OwnerSeed struct {
	Name, Email string
	PasswordEnv string // the variable with the password for a new account
}

// AppSeed is an application and its keys.
type AppSeed struct {
	Name             string
	PasswordResetURL string
	Keys             []KeySeed
}

// KeySeed is a server key of an application. When the variable Env holds
// a key (a secret the service already has, sk_live_…), that
// key is stored and older keys of the same name are revoked. Otherwise an
// active key of that name is kept, or a new one is made and printed once:
// only its hash is stored.
type KeySeed struct {
	Name   string
	Env    string
	Scopes []keys.Scope
	IPs    []string // allowed client networks; empty: any
}

// Platform returns the seeder of Owner and Projects; it reports to out.
func Platform(out io.Writer) func(ctx context.Context, app *fullstack.App) error {
	return func(ctx context.Context, app *fullstack.App) error {
		return SeedPlatform(ctx, app, out, Owner, Projects, os.Getenv)
	}
}

// SeedPlatform creates what is missing of owner and projects. getenv reads
// the passwords and keys (os.Getenv; tests pass their own).
func SeedPlatform(ctx context.Context, app *fullstack.App, out io.Writer, owner OwnerSeed, projects []AppSeed, getenv func(string) string) error {
	us, err := fullstack.Make[*users.Service](app)
	if err != nil {
		return err
	}
	as, err := fullstack.Make[*apps.Service](app)
	if err != nil {
		return err
	}

	u, err := us.ByEmail(ctx, owner.Email)
	switch {
	case errors.Is(err, orm.ErrNotFound):
		password, generated := getenv(owner.PasswordEnv), false
		if password == "" {
			if password, err = randomPassword(); err != nil {
				return err
			}
			generated = true
		}
		if u, err = us.Register(ctx, owner.Name, owner.Email, password); err != nil {
			return err
		}
		if generated {
			fmt.Fprintf(out, "  owner %s created; password (shown once, keep it): %s\n", u.Email, password)
		} else {
			fmt.Fprintf(out, "  owner %s created with the password from %s\n", u.Email, owner.PasswordEnv)
		}
	case err != nil:
		return err
	default:
		fmt.Fprintf(out, "  owner %s exists\n", u.Email)
	}

	// The owner administers the platform (Luna Admin).
	if ad, err := fullstack.Make[*admin.Service](app); err != nil {
		return err
	} else if !u.IsAdmin {
		if u, err = ad.SetAdminByEmail(ctx, u.Email, true); err != nil {
			return err
		}
		fmt.Fprintf(out, "  owner %s is an administrator\n", u.Email)
	}

	mine, err := as.AppsOf(ctx, u.ID)
	if err != nil {
		return err
	}
	for _, p := range projects {
		a := findApp(mine, p.Name)
		if a == nil {
			if a, err = as.CreateApp(ctx, u.ID, apps.AppInput{Name: p.Name, PasswordResetURL: p.PasswordResetURL}); err != nil {
				return fmt.Errorf("%s: %w", p.Name, err)
			}
			fmt.Fprintf(out, "  application %q created: app_id %s\n", a.Name, a.PublicID)
		} else {
			fmt.Fprintf(out, "  application %q exists: app_id %s\n", a.Name, a.PublicID)
		}
		for _, k := range p.Keys {
			if err := seedKey(ctx, as, a, k, getenv, out); err != nil {
				return fmt.Errorf("%s, key %q: %w", p.Name, k.Name, err)
			}
		}
	}
	return nil
}

func seedKey(ctx context.Context, as *apps.Service, a *models.Application, k KeySeed, getenv func(string) string, out io.Writer) error {
	in := apps.KeyInput{Name: k.Name, Kind: keys.Server, IPs: strings.Join(k.IPs, "\n")}
	for _, s := range k.Scopes {
		in.Scopes = append(in.Scopes, string(s))
	}
	existing, err := as.KeysOf(ctx, a)
	if err != nil {
		return err
	}
	var active []models.APIKey
	for _, x := range existing {
		if x.Name == k.Name && x.Active() {
			active = append(active, x)
		}
	}

	if plain := strings.TrimSpace(getenv(k.Env)); k.Env != "" && plain != "" {
		hash := keys.Hash(plain)
		have, err := as.KeyByHash(ctx, a, hash)
		switch {
		case err == nil && have.Active():
			fmt.Fprintf(out, "    key %q from %s is in place (%s)\n", k.Name, k.Env, have.Hint)
			return syncScopes(ctx, as, have, k.Scopes, out)
		case err == nil:
			return fmt.Errorf("the key in %s was revoked; put a new one there", k.Env)
		case !errors.Is(err, apps.ErrNotFound):
			return err
		}
		stored, err := as.ImportKey(ctx, a, in, plain)
		if err != nil {
			return err
		}
		for i := range active {
			if err := as.Revoke(ctx, &active[i]); err != nil {
				return err
			}
		}
		fmt.Fprintf(out, "    key %q stored from %s (%s)", k.Name, k.Env, stored.Hint)
		if len(active) > 0 {
			fmt.Fprintf(out, "; %d older key(s) of that name revoked", len(active))
		}
		fmt.Fprintln(out)
		return nil
	}

	if len(active) > 0 {
		fmt.Fprintf(out, "    key %q exists (%s); set %s to replace it\n", k.Name, active[0].Hint, k.Env)
		return syncScopes(ctx, as, &active[0], k.Scopes, out)
	}
	_, plain, err := as.CreateKey(ctx, a, in)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "    key %q created (shown once, put it in the service's %s): %s\n", k.Name, orDefault(k.Env, "configuration"), plain)
	return nil
}

// syncScopes gives a kept key the scopes of its seed.
func syncScopes(ctx context.Context, as *apps.Service, k *models.APIKey, want []keys.Scope, out io.Writer) error {
	have := strings.Join(k.Scopes, " ")
	var w []string
	for _, s := range want {
		w = append(w, string(s))
	}
	if have == strings.Join(w, " ") {
		return nil
	}
	if err := as.SetScopes(ctx, k, want); err != nil {
		return err
	}
	fmt.Fprintf(out, "    key %q: scopes now %s\n", k.Name, strings.Join(w, ", "))
	return nil
}

func findApp(list []models.Application, name string) *models.Application {
	for i := range list {
		if strings.EqualFold(strings.TrimSpace(list[i].Name), strings.TrimSpace(name)) {
			return &list[i]
		}
	}
	return nil
}

func randomPassword() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
