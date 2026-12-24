package admin

import (
	"context"
	"errors"
	"fmt"

	"fullstack"
)

// Commands are `admin:grant <email>`, `admin:revoke <email>` and
// `admin:list`: who may sign Luna Admin in. The first administrator is
// made with admin:grant (or is the Platform seeder's owner); later ones
// can be made in the app.
func Commands() []fullstack.Command {
	set := func(name string, on bool, done string) fullstack.Command {
		return fullstack.Command{
			Name:        name,
			Usage:       "<email>",
			Description: done,
			Run: func(ctx context.Context, app *fullstack.App, args []string) error {
				if len(args) != 1 {
					return fmt.Errorf("%s takes one email", name)
				}
				svc, err := fullstack.Make[*Service](app)
				if err != nil {
					return err
				}
				u, err := svc.SetAdminByEmail(ctx, args[0], on)
				if errors.Is(err, ErrNotFound) {
					return fmt.Errorf("no account with the email %s", args[0])
				}
				if err != nil {
					return err
				}
				if on {
					fmt.Fprintf(app.Stdout, "%s is an administrator\n", u.Email)
				} else {
					fmt.Fprintf(app.Stdout, "%s is not an administrator any more\n", u.Email)
				}
				return nil
			},
		}
	}
	return []fullstack.Command{
		set("admin:grant", true, "Make an account an administrator (it may sign Luna Admin in)"),
		set("admin:revoke", false, "Take the administrator right from an account"),
		{
			Name:        "admin:list",
			Description: "List the administrators",
			Run: func(ctx context.Context, app *fullstack.App, _ []string) error {
				svc, err := fullstack.Make[*Service](app)
				if err != nil {
					return err
				}
				list, err := svc.Developers(ctx, ListQuery{Status: "admins", PerPage: 100, Sort: "email"})
				if err != nil {
					return err
				}
				if len(list.Items) == 0 {
					fmt.Fprintln(app.Stdout, "no administrators; make one with admin:grant <email>")
				}
				for _, d := range list.Items {
					fmt.Fprintf(app.Stdout, "%s\t%s\n", d.Email, d.Name)
				}
				return nil
			},
		},
	}
}
