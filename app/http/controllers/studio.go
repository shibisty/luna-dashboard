package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"fullstack"
	database "fullstack-orm"
	"fullstack/web"
	"passport/httpauth"

	"luna-dashboard/app/apps"
	"luna-dashboard/app/models"
	"luna-dashboard/app/studio"
	"luna-dashboard/app/users"
)

// Studio signs luna-studio in (see package studio) and serves it the
// developer's applications: the site editor's API and the files API, the
// same handlers the dashboard's own editor uses, with the developer taken
// from the token instead of the session.
type Studio struct{ App *fullstack.App }

func (h Studio) svc() (*studio.Service, error) { return fullstack.Make[*studio.Service](h.App) }

func authRequest(q url.Values) studio.Request {
	return studio.Request{
		ResponseType: q.Get("response_type"), ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		State: q.Get("state"), Challenge: q.Get("code_challenge"), Method: q.Get("code_challenge_method"), Name: q.Get("name"),
	}
}

// toStudio sends the browser to the studio's callback with the parameters.
func toStudio(c *web.Ctx, redirect string, params url.Values) error {
	sep := "?"
	if strings.Contains(redirect, "?") {
		sep = "&"
	}
	return c.Redirect(http.StatusSeeOther, redirect+sep+params.Encode())
}

// Authorize asks the signed-in developer whether the studio may edit their
// applications' sites (GET), and answers it with a code or a refusal (POST,
// from the page's form).
func (h Studio) Authorize(c *web.Ctx) error {
	if c.R.Method == http.MethodPost {
		if err := c.R.ParseForm(); err != nil {
			return web.Error(http.StatusBadRequest, "Bad form.")
		}
	}
	q := c.R.URL.Query()
	if c.R.Method == http.MethodPost {
		q = c.R.PostForm
	}
	req := authRequest(q)
	client, err := req.Check()
	if err != nil {
		// A bad redirect never gets the browser: the error is shown here.
		return c.HTML(http.StatusBadRequest, "pages/studio/authorize", page(h.App, c, map[string]any{"Problem": err.Error()}))
	}
	if c.R.Method == http.MethodGet {
		return c.HTML(http.StatusOK, "pages/studio/authorize", page(h.App, c, map[string]any{
			"Req": req, "Client": client, "Name": req.DisplayName(),
		}))
	}
	params := url.Values{}
	if req.State != "" {
		params.Set("state", req.State)
	}
	if q.Get("decision") != "allow" {
		params.Set("error", "access_denied")
		params.Set("error_description", "The developer did not allow the sign-in.")
		return toStudio(c, req.RedirectURI, params)
	}
	uid, err := userID(c)
	if err != nil {
		return err
	}
	svc, err := h.svc()
	if err != nil {
		return err
	}
	code, err := svc.Grant(uid, req)
	if err != nil {
		return err
	}
	params.Set("code", code)
	return toStudio(c, req.RedirectURI, params)
}

// oauthError is the token endpoint's error body (RFC 6749 §5.2).
func oauthError(c *web.Ctx, status int, err error) error {
	code, desc, _ := strings.Cut(err.Error(), ": ")
	switch code {
	case studio.ErrInvalidGrant.Error(), studio.ErrInvalidClient.Error(), studio.ErrInvalidRequest.Error(), "unsupported_grant_type":
	default:
		code, desc = "invalid_request", err.Error()
	}
	c.W.Header().Set("Cache-Control", "no-store")
	return c.JSON(status, map[string]string{"error": code, "error_description": desc})
}

// Token exchanges a code (with its PKCE verifier) for a token. It takes
// JSON or a form, as OAuth clients send either.
func (h Studio) Token(c *web.Ctx) error {
	in := map[string]string{}
	ct, _, _ := mime.ParseMediaType(c.R.Header.Get("Content-Type"))
	if ct == "application/json" {
		body, err := io.ReadAll(io.LimitReader(c.R.Body, 16<<10))
		if err != nil || json.Unmarshal(body, &in) != nil {
			return oauthError(c, http.StatusBadRequest, errors.New("invalid_request: the body is not a JSON object of strings"))
		}
	} else {
		c.R.Body = http.MaxBytesReader(c.W, c.R.Body, 16<<10)
		if err := c.R.ParseForm(); err != nil {
			return oauthError(c, http.StatusBadRequest, errors.New("invalid_request: bad form"))
		}
		for k := range c.R.PostForm {
			in[k] = c.R.PostForm.Get(k)
		}
	}
	if in["grant_type"] != "authorization_code" {
		return oauthError(c, http.StatusBadRequest, errors.New("unsupported_grant_type: only authorization_code"))
	}
	if id := in["client_id"]; id != "" && id != studio.ClientID {
		return oauthError(c, http.StatusUnauthorized, studio.ErrInvalidClient)
	}
	svc, err := h.svc()
	if err != nil {
		return err
	}
	plain, t, err := svc.Exchange(c.Context(), in["code"], in["code_verifier"], in["redirect_uri"])
	if errors.Is(err, studio.ErrInvalidGrant) {
		return oauthError(c, http.StatusBadRequest, err)
	}
	if err != nil {
		return err
	}
	u, err := h.user(c, t.UserID)
	if err != nil {
		return err
	}
	c.W.Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, map[string]any{
		"access_token": plain,
		"token_type":   "Bearer",
		"expires_in":   int(svc.TTL().Seconds()),
		"developer":    map[string]string{"name": u.Name, "email": u.Email},
	})
}

func (h Studio) user(c *web.Ctx, id int64) (*models.User, error) {
	repo, err := database.Repo[models.User](h.App)
	if err != nil {
		return nil, err
	}
	return repo.Find(c.Context(), id)
}

type tokenKey struct{}

// Bearer lets through requests with an active studio token, as the
// token's developer: the dashboard's handlers then see them as signed in.
// Cookies are not looked at, so there is nothing for CSRF to protect.
func (h Studio) Bearer() web.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			deny := func(msg string) {
				w.Header().Set("WWW-Authenticate", `Bearer realm="luna-studio"`)
				web.Fail(w, r, web.Error(http.StatusUnauthorized, msg))
			}
			plain, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				deny("Sign in to the dashboard from the studio.")
				return
			}
			svc, err := h.svc()
			if err != nil {
				web.Fail(w, r, err)
				return
			}
			t, err := svc.Verify(r.Context(), strings.TrimSpace(plain))
			if errors.Is(err, studio.ErrNotFound) {
				deny("This sign-in has expired or was revoked. Sign in again.")
				return
			}
			if err != nil {
				web.Fail(w, r, err)
				return
			}
			repo, err := database.Repo[models.User](h.App)
			if err != nil {
				web.Fail(w, r, err)
				return
			}
			u, err := repo.Find(r.Context(), t.UserID)
			if err != nil {
				deny("The account is gone.")
				return
			}
			if u.Blocked() {
				deny("This account is blocked.")
				return
			}
			ctx := httpauth.WithIdentity(r.Context(), users.Identity(u))
			ctx = context.WithValue(ctx, tokenKey{}, t)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Revoke signs the calling studio out (its own token).
func (h Studio) Revoke(c *web.Ctx) error {
	t, _ := c.Context().Value(tokenKey{}).(*models.StudioToken)
	if t == nil {
		return web.Error(http.StatusUnauthorized, "No token.")
	}
	svc, err := h.svc()
	if err != nil {
		return err
	}
	if err := svc.RevokeToken(c.Context(), t); err != nil {
		return err
	}
	c.W.WriteHeader(http.StatusNoContent)
	return nil
}

// Me is the developer the token belongs to.
func (h Studio) Me(c *web.Ctx) error {
	u, err := h.me(c)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"name": u.Name, "email": u.Email})
}

func (h Studio) me(c *web.Ctx) (*models.User, error) {
	uid, err := userID(c)
	if err != nil {
		return nil, err
	}
	return h.user(c, uid)
}

// Apps lists the developer's applications.
func (h Studio) Apps(c *web.Ctx) error {
	svc, err := fullstack.Make[*apps.Service](h.App)
	if err != nil {
		return err
	}
	uid, err := userID(c)
	if err != nil {
		return err
	}
	list, err := svc.AppsOf(c.Context(), uid)
	if err != nil {
		return err
	}
	items := make([]map[string]any, len(list))
	for i, a := range list {
		items[i] = map[string]any{"id": a.PublicID, "name": a.Name}
	}
	c.W.Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, map[string]any{"items": items})
}

// Tokens lists the developer's signed-in studios (a page of the dashboard).
func (h Studio) Tokens(c *web.Ctx) error {
	svc, err := h.svc()
	if err != nil {
		return err
	}
	uid, err := userID(c)
	if err != nil {
		return err
	}
	list, err := svc.TokensOf(c.Context(), uid)
	if err != nil {
		return err
	}
	return c.HTML(http.StatusOK, "pages/studio/tokens", page(h.App, c, map[string]any{"Tokens": list, "Revoked": c.Query("revoked") != ""}))
}

// RevokeToken signs one of the developer's studios out (from that page).
func (h Studio) RevokeToken(c *web.Ctx) error {
	svc, err := h.svc()
	if err != nil {
		return err
	}
	uid, err := userID(c)
	if err != nil {
		return err
	}
	if err := svc.Revoke(c.Context(), uid, c.Param("token")); errors.Is(err, studio.ErrNotFound) {
		return web.ErrNotFound
	} else if err != nil {
		return err
	}
	return c.Redirect(http.StatusSeeOther, "/studio/tokens?revoked=1")
}
