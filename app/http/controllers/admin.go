package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"fullstack"
	"fullstack/web"

	"luna-dashboard/app/admin"
	"luna-dashboard/app/authapi"
	"luna-dashboard/app/filesapi"
	"luna-dashboard/app/formsapi"
	"luna-dashboard/app/models"
	"luna-dashboard/app/pagesapi"
	"luna-dashboard/app/vaultapi"
)

// Admin signs Luna Admin (the administrators' desktop app) in and serves
// it /admin/v1: every developer account and project of the dashboard (see
// package admin). The API is JSON; errors are {"error": "…"}.
type Admin struct{ App *fullstack.App }

func (h Admin) svc() (*admin.Service, error) { return fullstack.Make[*admin.Service](h.App) }

func adminRequest(q url.Values) admin.Request {
	return admin.Request{
		ResponseType: q.Get("response_type"), ClientID: q.Get("client_id"), RedirectURI: q.Get("redirect_uri"),
		State: q.Get("state"), Challenge: q.Get("code_challenge"), Method: q.Get("code_challenge_method"), Name: q.Get("name"),
	}
}

// Authorize asks the signed-in administrator whether the app may manage
// the dashboard (GET), and answers it with a code or a refusal (POST, from
// the page's form). An account that is not an administrator sees a
// refusal here and the app gets nothing.
func (h Admin) Authorize(c *web.Ctx) error {
	if c.R.Method == http.MethodPost {
		if err := c.R.ParseForm(); err != nil {
			return web.Error(http.StatusBadRequest, "Bad form.")
		}
	}
	q := c.R.URL.Query()
	if c.R.Method == http.MethodPost {
		q = c.R.PostForm
	}
	req := adminRequest(q)
	client, err := req.Check()
	if err != nil {
		// A bad redirect never gets the browser: the error is shown here.
		return c.HTML(http.StatusBadRequest, "pages/admin/authorize", page(h.App, c, map[string]any{"Problem": err.Error()}))
	}
	svc, err := h.svc()
	if err != nil {
		return err
	}
	uid, err := userID(c)
	if err != nil {
		return err
	}
	if _, err := svc.Administrator(c.Context(), uid); errors.Is(err, admin.ErrNotAdmin) {
		return c.HTML(http.StatusForbidden, "pages/admin/authorize", page(h.App, c, map[string]any{"NotAdmin": true}))
	} else if err != nil {
		return err
	}
	if c.R.Method == http.MethodGet {
		return c.HTML(http.StatusOK, "pages/admin/authorize", page(h.App, c, map[string]any{
			"Req": req, "Client": client, "Name": req.DisplayName(),
		}))
	}
	params := url.Values{}
	if req.State != "" {
		params.Set("state", req.State)
	}
	if q.Get("decision") != "allow" {
		params.Set("error", "access_denied")
		params.Set("error_description", "The administrator did not allow the sign-in.")
		return toStudio(c, req.RedirectURI, params)
	}
	code, err := svc.Grant(c.Context(), uid, req)
	if err != nil {
		return err
	}
	params.Set("code", code)
	return toStudio(c, req.RedirectURI, params)
}

// Token exchanges a code (with its PKCE verifier) for a token. It takes
// JSON or a form, as OAuth clients send either.
func (h Admin) Token(c *web.Ctx) error {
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
	if id := in["client_id"]; id != "" && id != admin.ClientID {
		return oauthError(c, http.StatusUnauthorized, admin.ErrInvalidClient)
	}
	svc, err := h.svc()
	if err != nil {
		return err
	}
	plain, _, u, err := svc.Exchange(c.Context(), in["code"], in["code_verifier"], in["redirect_uri"])
	if errors.Is(err, admin.ErrInvalidGrant) {
		return oauthError(c, http.StatusBadRequest, err)
	}
	if err != nil {
		return err
	}
	c.W.Header().Set("Cache-Control", "no-store")
	return c.JSON(http.StatusOK, map[string]any{
		"access_token":  plain,
		"token_type":    "Bearer",
		"expires_in":    int(svc.TTL().Seconds()),
		"administrator": map[string]any{"id": u.ID, "name": u.Name, "email": u.Email},
	})
}

type adminKey struct{}

type adminCall struct {
	token *models.AdminToken
	actor admin.Actor
}

// Bearer lets through requests with an active admin token of an account
// that is still an administrator. Cookies are not looked at, so there is
// nothing for CSRF to protect. Answers are never cached.
func (h Admin) Bearer() web.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			deny := func(status int, msg string) {
				if status == http.StatusUnauthorized {
					w.Header().Set("WWW-Authenticate", `Bearer realm="luna-admin"`)
				}
				web.Fail(w, r, web.Error(status, msg))
			}
			plain, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				deny(http.StatusUnauthorized, "Sign in to the dashboard from Luna Admin.")
				return
			}
			svc, err := h.svc()
			if err != nil {
				web.Fail(w, r, err)
				return
			}
			t, u, err := svc.Verify(r.Context(), strings.TrimSpace(plain))
			switch {
			case errors.Is(err, admin.ErrNotFound):
				deny(http.StatusUnauthorized, "This sign-in has expired or was revoked. Sign in again.")
				return
			case errors.Is(err, admin.ErrNotAdmin):
				deny(http.StatusForbidden, "This account is not an administrator.")
				return
			case err != nil:
				web.Fail(w, r, err)
				return
			}
			call := &adminCall{token: t, actor: admin.Actor{User: u, IP: clientIP(r)}}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), adminKey{}, call)))
		})
	}
}

func (h Admin) call(c *web.Ctx) (*admin.Service, *adminCall, error) {
	call, _ := c.Context().Value(adminKey{}).(*adminCall)
	if call == nil {
		return nil, nil, web.Error(http.StatusUnauthorized, "No token.")
	}
	svc, err := h.svc()
	return svc, call, err
}

// adminError turns the service's and luna-auth's errors into answers.
func adminError(err error) error {
	var refused *admin.Refused
	var remote *authapi.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, admin.ErrNotFound), errors.Is(err, authapi.ErrNotFound):
		return web.ErrNotFound
	case errors.As(err, &refused):
		return web.Error(http.StatusConflict, refused.Reason)
	case errors.Is(err, authapi.ErrNotConfigured):
		return web.Error(http.StatusServiceUnavailable, "luna-auth is not connected to the dashboard.")
	case errors.As(err, &remote):
		return web.Error(http.StatusBadGateway, "luna-auth: "+remote.Message)
	}
	return err
}

func listQuery(c *web.Ctx) admin.ListQuery {
	page, _ := strconv.Atoi(c.Query("page"))
	per, _ := strconv.Atoi(c.Query("per_page"))
	owner, _ := strconv.ParseInt(c.Query("owner"), 10, 64)
	return admin.ListQuery{Q: c.Query("q"), Status: c.Query("status"), Owner: owner, Sort: c.Query("sort"),
		Desc: c.Query("dir") == "desc", Page: page, PerPage: per}
}

// Revoke signs the calling app out (its own token).
func (h Admin) Revoke(c *web.Ctx) error {
	svc, call, err := h.call(c)
	if err != nil {
		return err
	}
	if err := svc.RevokeToken(c.Context(), call.token); err != nil {
		return err
	}
	return c.NoContent()
}

// Me is the administrator the token belongs to, and what the dashboard is.
func (h Admin) Me(c *web.Ctx) error {
	_, call, err := h.call(c)
	if err != nil {
		return err
	}
	u := call.actor.User
	return c.JSON(http.StatusOK, map[string]any{
		"id": u.ID, "name": u.Name, "email": u.Email,
		"dashboard": map[string]any{"name": h.App.Config.Name, "services": h.services()},
	})
}

// services says which of Luna's services the dashboard is connected to.
func (h Admin) services() map[string]bool {
	out := map[string]bool{"auth": false, "pages": false, "files": false, "forms": false}
	if cl, err := fullstack.Make[*authapi.Client](h.App); err == nil {
		out["auth"] = cl.Configured()
	}
	if cl, err := fullstack.Make[*pagesapi.Client](h.App); err == nil {
		out["pages"] = cl.Configured()
	}
	if cl, err := fullstack.Make[*filesapi.Client](h.App); err == nil {
		out["files"] = cl.Configured()
	}
	if cl, err := fullstack.Make[*formsapi.Client](h.App); err == nil {
		out["forms"] = cl.Configured()
	}
	return out
}

// Overview is the numbers of the whole dashboard.
func (h Admin) Overview(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	o, err := svc.Overview(c.Context())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"overview": o, "services": h.services()})
}

// Developers lists the developer accounts (?q, status, sort, dir, page, per_page).
func (h Admin) Developers(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	list, err := svc.Developers(c.Context(), listQuery(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, list)
}

func developerID(c *web.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Param("developer"), 10, 64)
	if err != nil || id < 1 {
		return 0, web.ErrNotFound
	}
	return id, nil
}

// Developer is one account with its projects and how it is signed in.
func (h Admin) Developer(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	id, err := developerID(c)
	if err != nil {
		return err
	}
	d, err := svc.Developer(c.Context(), id)
	if err != nil {
		return adminError(err)
	}
	projects, err := svc.Projects(c.Context(), admin.ListQuery{Owner: id, PerPage: 100})
	if err != nil {
		return err
	}
	access, err := svc.AccessOf(c.Context(), id)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"developer": d, "projects": projects.Items, "access": access})
}

// act runs a change of a developer account and answers with the account
// as it is afterwards.
func (h Admin) act(c *web.Ctx, fn func(svc *admin.Service, by admin.Actor, id int64) error) error {
	svc, call, err := h.call(c)
	if err != nil {
		return err
	}
	id, err := developerID(c)
	if err != nil {
		return err
	}
	if err := fn(svc, call.actor, id); err != nil {
		return adminError(err)
	}
	d, err := svc.Developer(c.Context(), id)
	if err != nil {
		return adminError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"developer": d})
}

// body reads an optional JSON object.
func body(c *web.Ctx, v any) error {
	if c.R.ContentLength == 0 {
		return nil
	}
	return c.DecodeJSON(v)
}

// Block blocks an account ({"reason": "…"}).
func (h Admin) Block(c *web.Ctx) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := body(c, &in); err != nil {
		return err
	}
	return h.act(c, func(svc *admin.Service, by admin.Actor, id int64) error {
		return svc.Block(c.Context(), by, id, in.Reason)
	})
}

// Unblock lets a blocked account in again.
func (h Admin) Unblock(c *web.Ctx) error {
	return h.act(c, func(svc *admin.Service, by admin.Actor, id int64) error {
		return svc.Unblock(c.Context(), by, id)
	})
}

// SetAdmin gives or takes the administrator right ({"admin": true}).
func (h Admin) SetAdmin(c *web.Ctx) error {
	var in struct {
		Admin *bool `json:"admin"`
	}
	if err := body(c, &in); err != nil {
		return err
	}
	if in.Admin == nil {
		return web.Error(http.StatusUnprocessableEntity, `Send {"admin": true} or {"admin": false}.`)
	}
	return h.act(c, func(svc *admin.Service, by admin.Actor, id int64) error {
		return svc.SetAdmin(c.Context(), by, id, *in.Admin)
	})
}

// SignOut ends every login of an account.
func (h Admin) SignOut(c *web.Ctx) error {
	return h.act(c, func(svc *admin.Service, by admin.Actor, id int64) error {
		_, err := svc.SignOut(c.Context(), by, id)
		return err
	})
}

type confirmBody struct {
	Confirm string `json:"confirm"`
}

// DeleteDeveloper deletes an account with its projects ({"confirm": its email}).
func (h Admin) DeleteDeveloper(c *web.Ctx) error {
	svc, call, err := h.call(c)
	if err != nil {
		return err
	}
	id, err := developerID(c)
	if err != nil {
		return err
	}
	var in confirmBody
	if err := body(c, &in); err != nil {
		return err
	}
	// Their projects' vaults go with them, as when a developer deletes a project.
	projects, err := svc.Projects(c.Context(), admin.ListQuery{Owner: id, PerPage: 100})
	if err != nil {
		return err
	}
	if err := svc.DeleteDeveloper(c.Context(), call.actor, id, in.Confirm); err != nil {
		return adminError(err)
	}
	for _, p := range projects.Items {
		h.deleteVaults(c, call.actor, p.ID)
	}
	return c.NoContent()
}

// Projects lists the projects of every developer (?q, owner, sort, dir, page, per_page).
func (h Admin) Projects(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	list, err := svc.Projects(c.Context(), listQuery(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, list)
}

// Project is one project with its API keys (no secrets).
func (h Admin) Project(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	p, err := svc.Project(c.Context(), c.Param("app"))
	if err != nil {
		return adminError(err)
	}
	keys, err := svc.KeysOf(c.Context(), p)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"project": p, "keys": keys})
}

// usagePart is one service's numbers for a project, or why there are none.
type usagePart struct {
	Connected bool           `json:"connected"`
	Error     string         `json:"error,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

// Usage asks the services what a project holds: users, pages, files,
// forms. A service that is not connected or does not answer is reported
// in its part; the others still answer.
func (h Admin) Usage(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	p, err := svc.Project(c.Context(), c.Param("app"))
	if err != nil {
		return adminError(err)
	}
	ctx, cancel := context.WithTimeout(c.Context(), 8*time.Second)
	defer cancel()
	out := map[string]*usagePart{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	ask := func(name string, connected bool, fn func() (map[string]any, error)) {
		part := &usagePart{Connected: connected}
		mu.Lock()
		out[name] = part
		mu.Unlock()
		if !connected {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			data, err := fn()
			if err != nil {
				part.Error = "The service did not answer."
				h.App.Log.Warn("admin: usage", "service", name, "app", p.ID, "error", err)
				return
			}
			part.Data = data
		}()
	}
	if cl, err := fullstack.Make[*authapi.Client](h.App); err == nil {
		ask("auth", cl.Configured(), func() (map[string]any, error) {
			pg, err := cl.Users(ctx, p.ID, "", 1, 1)
			return map[string]any{"users": pg.Total}, err
		})
	}
	if cl, err := fullstack.Make[*pagesapi.Client](h.App); err == nil {
		ask("pages", cl.Configured(), func() (map[string]any, error) {
			pages, err := cl.Pages(ctx, p.ID)
			published := 0
			var updated *time.Time
			for i := range pages {
				if pages[i].PublishedAt != nil {
					published++
				}
				if updated == nil || pages[i].UpdatedAt.After(*updated) {
					updated = &pages[i].UpdatedAt
				}
			}
			return map[string]any{"pages": len(pages), "published": published, "updated_at": updated}, err
		})
	}
	if cl, err := fullstack.Make[*filesapi.Client](h.App); err == nil {
		ask("files", cl.Configured(), func() (map[string]any, error) {
			u, err := cl.Usage(ctx, p.ID)
			return map[string]any{"files": u.Files, "used": u.Used, "limit": u.Limit, "stored": u.Stored, "versions": u.Versions}, err
		})
	}
	if cl, err := fullstack.Make[*formsapi.Client](h.App); err == nil {
		ask("forms", cl.Configured(), func() (map[string]any, error) {
			forms, err := cl.Forms(ctx, p.ID)
			return map[string]any{"forms": len(forms)}, err
		})
	}
	wg.Wait()
	return c.JSON(http.StatusOK, map[string]any{"usage": out})
}

// DeleteProject deletes a project with its keys ({"confirm": its name}).
func (h Admin) DeleteProject(c *web.Ctx) error {
	svc, call, err := h.call(c)
	if err != nil {
		return err
	}
	var in confirmBody
	if err := body(c, &in); err != nil {
		return err
	}
	if err := svc.DeleteProject(c.Context(), call.actor, c.Param("app"), in.Confirm); err != nil {
		return adminError(err)
	}
	h.deleteVaults(c, call.actor, c.Param("app"))
	return c.NoContent()
}

// deleteVaults deletes a deleted project's vaults in luna-vault, in the
// administrator's name; errors are logged (as DeleteAppVaults does for a
// developer deleting their own project).
func (h Admin) deleteVaults(c *web.Ctx, by admin.Actor, appID string) {
	cl, err := fullstack.Make[*vaultapi.Client](h.App)
	if err != nil || !cl.Configured() {
		return
	}
	a := vaultapi.Actor{User: strconv.FormatInt(by.User.ID, 10), IP: by.IP}
	if err := cl.DeleteApp(c.Context(), a, appID); err != nil {
		h.App.Log.Error("admin: deleting the vaults of a deleted project", "app", appID, "error", err)
	}
}

// RevokeKey stops one of a project's API keys.
func (h Admin) RevokeKey(c *web.Ctx) error {
	svc, call, err := h.call(c)
	if err != nil {
		return err
	}
	if err := svc.RevokeKey(c.Context(), call.actor, c.Param("app"), c.Param("key")); err != nil {
		return adminError(err)
	}
	return c.NoContent()
}

// project loads the path's project and luna-auth's client: the project's
// end users live there.
func (h Admin) project(c *web.Ctx) (*admin.Service, *adminCall, admin.Project, *authapi.Client, error) {
	svc, call, err := h.call(c)
	if err != nil {
		return nil, nil, admin.Project{}, nil, err
	}
	p, err := svc.Project(c.Context(), c.Param("app"))
	if err != nil {
		return nil, nil, p, nil, adminError(err)
	}
	cl, err := fullstack.Make[*authapi.Client](h.App)
	return svc, call, p, cl, err
}

// Users lists a project's end users (?q, page, per_page), from luna-auth.
func (h Admin) Users(c *web.Ctx) error {
	_, _, p, cl, err := h.project(c)
	if err != nil {
		return err
	}
	q := listQuery(c)
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PerPage < 1 || q.PerPage > 100 {
		q.PerPage = 25
	}
	pg, err := cl.Users(c.Context(), p.ID, strings.TrimSpace(q.Q), q.Page, q.PerPage)
	if err != nil {
		return adminError(err)
	}
	if pg.Data == nil {
		pg.Data = []authapi.User{}
	}
	return c.JSON(http.StatusOK, map[string]any{"items": pg.Data, "total": pg.Total, "page": pg.Page, "per_page": pg.PerPage, "last_page": pg.LastPage})
}

// User is one end user with the project's data about them.
func (h Admin) User(c *web.Ctx) error {
	_, _, p, cl, err := h.project(c)
	if err != nil {
		return err
	}
	u, err := cl.User(c.Context(), p.ID, c.Param("user"))
	if err != nil {
		return adminError(err)
	}
	data, err := cl.Data(c.Context(), p.ID, u.ID)
	if err != nil {
		return adminError(err)
	}
	if data == nil {
		data = map[string]string{}
	}
	return c.JSON(http.StatusOK, map[string]any{"user": u, "data": data})
}

// DeleteUser deletes an end user of a project, their data and their
// logins ({"confirm": their email}).
func (h Admin) DeleteUser(c *web.Ctx) error {
	svc, call, p, cl, err := h.project(c)
	if err != nil {
		return err
	}
	var in confirmBody
	if err := body(c, &in); err != nil {
		return err
	}
	u, err := cl.User(c.Context(), p.ID, c.Param("user"))
	if err != nil {
		return adminError(err)
	}
	if !strings.EqualFold(strings.TrimSpace(in.Confirm), u.Email) {
		return web.Error(http.StatusConflict, "Type the user's email to confirm.")
	}
	if err := cl.DeleteUser(c.Context(), p.ID, u.ID); err != nil {
		return adminError(err)
	}
	if err := svc.LogUser(c.Context(), call.actor, "user.delete", p, u.ID, u.Email); err != nil {
		return err
	}
	return c.NoContent()
}

// Audit lists what administrators did (?q, page, per_page).
func (h Admin) Audit(c *web.Ctx) error {
	svc, _, err := h.call(c)
	if err != nil {
		return err
	}
	list, err := svc.Audit(c.Context(), listQuery(c))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, list)
}
