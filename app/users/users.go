// Package users registers and authenticates users.
package users

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"fullstack"
	database "fullstack-orm"
	"orm"
	"passport"
	"passport-local"
	"passport/passwordhash"

	"luna-dashboard/app/models"
)

// ErrEmailTaken is returned by Register for an email that is already used.
var ErrEmailTaken = errors.New("the email has already been taken")

// Service registers users and looks them up.
type Service struct {
	app *fullstack.App
}

// Provider registers *users.Service in the container.
type Provider struct{}

// Register implements fullstack.Provider.
func (Provider) Register(app *fullstack.App) error {
	fullstack.Provide(app, func(app *fullstack.App) (*Service, error) { return &Service{app: app}, nil })
	return nil
}

func (s *Service) repo() (*orm.Repository[models.User], error) {
	return database.Repo[models.User](s.app)
}

// Register creates a user with a hashed password.
func (s *Service) Register(ctx context.Context, name, email, password string) (*models.User, error) {
	repo, err := s.repo()
	if err != nil {
		return nil, err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if taken, err := repo.Where("email", "=", email).Exists(ctx); err != nil {
		return nil, err
	} else if taken {
		return nil, ErrEmailTaken
	}
	hash, err := passwordhash.Hash(password)
	if err != nil {
		return nil, err
	}
	u := &models.User{Name: strings.TrimSpace(name), Email: email, Password: hash}
	if err := repo.Create(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

// ByID returns the user, or orm.ErrNotFound.
func (s *Service) ByID(ctx context.Context, id int64) (*models.User, error) {
	repo, err := s.repo()
	if err != nil {
		return nil, err
	}
	return repo.Find(ctx, id)
}

// ByEmail returns the user with the email, or orm.ErrNotFound.
func (s *Service) ByEmail(ctx context.Context, email string) (*models.User, error) {
	repo, err := s.repo()
	if err != nil {
		return nil, err
	}
	return repo.Where("email", "=", strings.ToLower(strings.TrimSpace(email))).First(ctx)
}

// ErrBlocked is returned by SignedIn for an account an administrator blocked.
var ErrBlocked = errors.New("the account is blocked")

// SignedIn is called when the account's password was just accepted: a
// blocked account is refused (ErrBlocked), otherwise the time is kept as
// the account's last login.
func (s *Service) SignedIn(ctx context.Context, id int64) error {
	repo, err := s.repo()
	if err != nil {
		return err
	}
	u, err := repo.Find(ctx, id)
	if err != nil {
		return err
	}
	if u.Blocked() {
		return ErrBlocked
	}
	_, err = repo.Where("id", "=", id).Update(ctx, map[string]any{"last_login_at": time.Now().UTC()})
	return err
}

// ErrWrongPassword is returned by UpdateProfile for a wrong current password.
var ErrWrongPassword = errors.New("the current password is wrong")

// Profile is a change of a developer's profile: a new password only when
// Password is set, and only with the right Current one.
type Profile struct {
	Name, Email       string
	Current, Password string
}

// UpdateProfile changes the name, the email and, with the current
// password, the password.
func (s *Service) UpdateProfile(ctx context.Context, id int64, p Profile) (*models.User, error) {
	repo, err := s.repo()
	if err != nil {
		return nil, err
	}
	u, err := repo.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	email := strings.ToLower(strings.TrimSpace(p.Email))
	if email != u.Email {
		if taken, err := repo.Where("email", "=", email).Exists(ctx); err != nil {
			return nil, err
		} else if taken {
			return nil, ErrEmailTaken
		}
	}
	if p.Password != "" {
		if ok, err := passwordhash.Verify(p.Current, u.Password); err != nil || !ok {
			return nil, ErrWrongPassword
		}
		hash, err := passwordhash.Hash(p.Password)
		if err != nil {
			return nil, err
		}
		u.Password = hash
	}
	u.Name = strings.TrimSpace(p.Name)
	u.Email = email
	if err := repo.Update(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

// Identity is the passport identity of a user.
func Identity(u *models.User) *passport.Identity {
	return &passport.Identity{Provider: "local", ProviderUserID: strconv.FormatInt(u.ID, 10), Email: u.Email, Name: u.Name}
}

// Verify is the local strategy's check: the email and password of a user
// in the database, or passport.ErrInvalidCredentials.
func Verify(app *fullstack.App) local.VerifyFunc {
	return func(ctx context.Context, email, password string) (*passport.Identity, error) {
		repo, err := database.Repo[models.User](app)
		if err != nil {
			return nil, err
		}
		u, err := repo.Where("email", "=", strings.ToLower(strings.TrimSpace(email))).First(ctx)
		if errors.Is(err, orm.ErrNotFound) {
			// Hash anyway, so that unknown emails take as long as wrong passwords.
			passwordhash.Verify(password, dummyHash)
			return nil, local.ErrInvalidCredentials
		}
		if err != nil {
			return nil, err
		}
		if ok, err := passwordhash.Verify(password, u.Password); err != nil || !ok {
			return nil, local.ErrInvalidCredentials
		}
		return Identity(u), nil
	}
}

var dummyHash, _ = passwordhash.Hash("not a real password")

// SameAsPassword reports whether pass is the developer's login password
// (the vault refuses a passphrase equal to it). providerUserID is the
// passport identity's id.
func SameAsPassword(ctx context.Context, app *fullstack.App, providerUserID, pass string) (bool, error) {
	id, err := strconv.ParseInt(providerUserID, 10, 64)
	if err != nil {
		return false, err
	}
	repo, err := database.Repo[models.User](app)
	if err != nil {
		return false, err
	}
	u, err := repo.Find(ctx, id)
	if err != nil {
		return false, err
	}
	ok, err := passwordhash.Verify(pass, u.Password)
	return ok && err == nil, nil
}
