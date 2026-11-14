package tests

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"fullstack"
	"luna-keys"

	"luna-dashboard/app/apps"
	"luna-dashboard/app/models"
	"luna-dashboard/app/users"
	"luna-dashboard/database/seeders"
)

func TestPlatformSeed(t *testing.T) {
	app := newApp(t)
	ctx := context.Background()
	as := fullstack.MustMake[*apps.Service](app)
	owner := seeders.OwnerSeed{Name: "Owner", Email: "Owner@Example.com", PasswordEnv: "OWNER_PASSWORD"}
	projects := []seeders.AppSeed{{Name: "Registry", Keys: []seeders.KeySeed{{
		Name: "Backend", Env: "REGISTRY_KEY", Scopes: []keys.Scope{keys.AuthLogin, keys.FilesWrite},
	}}}}
	env := map[string]string{}
	seed := func() string {
		t.Helper()
		var out bytes.Buffer
		if err := seeders.SeedPlatform(ctx, app, &out, owner, projects, func(k string) string { return env[k] }); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}

	// First run: the account with a generated password, the application, a new key.
	out := seed()
	pw := regexp.MustCompile(`password \(shown once[^:]*\): (\S+)`).FindStringSubmatch(out)
	key := regexp.MustCompile(`created \(shown once[^:]*\): (sk_live_\S+)`).FindStringSubmatch(out)
	if pw == nil || key == nil || !strings.Contains(out, `application "Registry" created`) {
		t.Fatal(out)
	}
	if _, err := users.Verify(app)(ctx, "owner@example.com", pw[1]); err != nil {
		t.Fatal("the generated password does not sign in:", err)
	}
	k, err := as.Lookup(ctx, keys.Hash(key[1]))
	if err != nil || k.Kind != keys.Server || strings.Join(scopes(k), ",") != "auth:login,files:write" || k.AppName != "Registry" {
		t.Fatalf("%+v %v", k, err)
	}
	appID := k.AppID

	// Again: nothing new, nothing printed in clear.
	out = seed()
	if !strings.Contains(out, "owner owner@example.com exists") || !strings.Contains(out, `application "Registry" exists: app_id `+appID) ||
		!strings.Contains(out, `key "Backend" exists`) || strings.Contains(out, key[1]) {
		t.Fatal(out)
	}

	// A key from the environment replaces the generated one.
	given, _, err := keys.Generate(keys.Server)
	if err != nil {
		t.Fatal(err)
	}
	env["REGISTRY_KEY"] = given
	if out = seed(); !strings.Contains(out, "stored from REGISTRY_KEY") || !strings.Contains(out, "1 older key(s) of that name revoked") {
		t.Fatal(out)
	}
	if k, err := as.Lookup(ctx, keys.Hash(given)); err != nil || k.AppID != appID {
		t.Fatalf("%+v %v", k, err)
	}
	if _, err := as.Lookup(ctx, keys.Hash(key[1])); err == nil {
		t.Fatal("the replaced key still works")
	}
	if out = seed(); !strings.Contains(out, "from REGISTRY_KEY is in place") {
		t.Fatal(out)
	}
	// New scopes in the seed reach the kept key.
	projects[0].Keys[0].Scopes = append(projects[0].Keys[0].Scopes, keys.PagesWrite)
	if out = seed(); !strings.Contains(out, "scopes now auth:login, files:write, pages:write") {
		t.Fatal(out)
	}
	if k, _ := as.Lookup(ctx, keys.Hash(given)); !k.Has(keys.PagesWrite) {
		t.Fatal(k.Scopes)
	}

	// A revoked key in the environment is an error, not a silent re-import.
	stored, err := as.KeyByHash(ctx, mustApp(t, app, "owner@example.com", appID), keys.Hash(given))
	if err != nil {
		t.Fatal(err)
	}
	as.Revoke(ctx, stored)
	if err := seeders.SeedPlatform(ctx, app, &bytes.Buffer{}, owner, projects, func(k string) string { return env[k] }); err == nil ||
		!strings.Contains(err.Error(), "revoked") {
		t.Fatal(err)
	}
	// A browser key or garbage in the environment is refused.
	browser, _, _ := keys.Generate(keys.Browser)
	for _, bad := range []string{browser, "not-a-key"} {
		env["REGISTRY_KEY"] = bad
		if err := seeders.SeedPlatform(ctx, app, &bytes.Buffer{}, owner, projects, func(k string) string { return env[k] }); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestPlatformSeedPassword(t *testing.T) {
	app := newApp(t)
	var out bytes.Buffer
	owner := seeders.OwnerSeed{Name: "Owner", Email: "boss@example.com", PasswordEnv: "OWNER_PASSWORD"}
	err := seeders.SeedPlatform(context.Background(), app, &out, owner, nil, func(k string) string {
		return map[string]string{"OWNER_PASSWORD": "a long passphrase"}[k]
	})
	if err != nil || !strings.Contains(out.String(), "created with the password from OWNER_PASSWORD") || strings.Contains(out.String(), "a long passphrase") {
		t.Fatal(out.String(), err)
	}
	if _, err := users.Verify(app)(context.Background(), "boss@example.com", "a long passphrase"); err != nil {
		t.Fatal(err)
	}
}

// The real seed list: the owner and the GTR Registry application.
func TestPlatformProjects(t *testing.T) {
	if seeders.Owner.Email != "shibisty.a.wezom@gmail.com" {
		t.Fatal(seeders.Owner)
	}
	names := map[string]bool{}
	for _, p := range seeders.Projects {
		if names[p.Name] {
			t.Fatalf("project %q twice", p.Name)
		}
		names[p.Name] = true
		for _, k := range p.Keys {
			if err := keys.CheckScopes(keys.Server, k.Scopes); err != nil || k.Env == "" {
				t.Fatalf("%s/%s: %v (env %q)", p.Name, k.Name, err, k.Env)
			}
		}
	}
	if !names["GTR Registry"] {
		t.Fatal(names)
	}
}

func scopes(k *keys.Key) []string {
	var out []string
	for _, s := range k.Scopes {
		out = append(out, string(s))
	}
	return out
}

func mustApp(t *testing.T, app *fullstack.App, email, publicID string) *models.Application {
	t.Helper()
	u, err := fullstack.MustMake[*users.Service](app).ByEmail(context.Background(), email)
	if err != nil {
		t.Fatal(err)
	}
	a, err := fullstack.MustMake[*apps.Service](app).AppOf(context.Background(), u.ID, publicID)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
