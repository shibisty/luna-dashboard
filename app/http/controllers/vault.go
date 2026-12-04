package controllers

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"fullstack"
	auth "fullstack-passport"
	"fullstack-validation"
	"fullstack/web"

	"luna-dashboard/app/apps"
	"luna-dashboard/app/models"
	"luna-dashboard/app/users"
	"luna-dashboard/app/vaultapi"
)

// Vault is the Vault section: the developer's vault passphrase (setup,
// unlock, lock, change, recovery), the vaults of their projects and their
// secrets (kept and encrypted by luna-vault), and the logs. Secret values
// only reach the browser through Reveal, one request per click.
type Vault struct{ App *fullstack.App }

// VaultUnlockCookie holds the unlock token luna-vault gave for the
// passphrase: HttpOnly, SameSite=Strict, as long as the unlock lasts.
const VaultUnlockCookie = "luna_vault_unlock"

func (h Vault) client() (*vaultapi.Client, error) { return fullstack.Make[*vaultapi.Client](h.App) }

// vaultActor is the signed-in developer as luna-vault knows them.
func vaultActor(c *web.Ctx) (vaultapi.Actor, error) {
	uid, err := userID(c)
	if err != nil {
		return vaultapi.Actor{}, err
	}
	a := vaultapi.Actor{User: strconv.FormatInt(uid, 10), IP: clientIP(c.R)}
	if ck, err := c.R.Cookie(VaultUnlockCookie); err == nil && len(ck.Value) <= 128 {
		a.Unlock = ck.Value
	}
	return a, nil
}

// clientIP is the developer's address: nginx's X-Real-IP, else the peer.
func clientIP(r *http.Request) string {
	if ip := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(ip) != nil {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return host
}

func setUnlockCookie(c *web.Ctx, token string, until time.Time) {
	age := int(time.Until(until).Seconds())
	if age < 1 {
		age = 1
	}
	http.SetCookie(c.W, &http.Cookie{Name: VaultUnlockCookie, Value: token, Path: "/", MaxAge: age, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

func clearUnlockCookie(c *web.Ctx) {
	http.SetCookie(c.W, &http.Cookie{Name: VaultUnlockCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode})
}

// LockVault ends the developer's unlock (on logout); errors are logged.
func LockVault(app *fullstack.App, c *web.Ctx) {
	ck, err := c.R.Cookie(VaultUnlockCookie)
	if err != nil || ck.Value == "" {
		return
	}
	clearUnlockCookie(c)
	cl, err := fullstack.Make[*vaultapi.Client](app)
	if err != nil || !cl.Configured() {
		return
	}
	a, err := vaultActor(c)
	if err != nil {
		return
	}
	if err := cl.Lock(c.Context(), a); err != nil {
		app.Log.Warn("vault: lock on logout", "error", err)
	}
}

// DeleteAppVaults deletes a deleted application's vaults; errors are logged.
func DeleteAppVaults(app *fullstack.App, c *web.Ctx, appID string) {
	cl, err := fullstack.Make[*vaultapi.Client](app)
	if err != nil || !cl.Configured() {
		return
	}
	a, err := vaultActor(c)
	if err != nil {
		return
	}
	if err := cl.DeleteApp(c.Context(), a, appID); err != nil {
		app.Log.Error("vault: deleting the vaults of a deleted application", "app", appID, "error", err)
	}
}

func vaultHome(a *models.Application, id string) string {
	return "/apps/" + a.PublicID + "/vault/" + url.PathEscape(id)
}

func secretHome(a *models.Application, vault, id string) string {
	return vaultHome(a, vault) + "/secrets/" + url.PathEscape(id)
}

func unlockURL(back string) string { return "/vault/unlock?" + url.Values{"back": {back}}.Encode() }

// fail turns luna-vault's answers into pages: the unlock form, the setup,
// 404, or the unavailable page.
func (h Vault) fail(c *web.Ctx, err error, back string) error {
	switch {
	case errors.Is(err, vaultapi.ErrUnlockRequired):
		clearUnlockCookie(c)
		if c.R.Method != http.MethodGet {
			back += "?done=relock"
		}
		return c.Redirect(http.StatusSeeOther, unlockURL(back))
	case errors.Is(err, vaultapi.ErrNotSetUp):
		return c.Redirect(http.StatusSeeOther, "/vault/setup")
	case errors.Is(err, vaultapi.ErrNotFound):
		return web.ErrNotFound
	case errors.Is(err, vaultapi.ErrForbidden):
		return web.Error(http.StatusForbidden, "Only the vault's owner may do that.")
	}
	var ve *vaultapi.Error
	if errors.As(err, &ve) && ve.Status < 500 && ve.Status != http.StatusUnauthorized {
		return web.Error(ve.Status, ve.Message)
	}
	msg := "luna-vault cannot be reached right now. Try again in a moment."
	if errors.Is(err, vaultapi.ErrNotConfigured) {
		msg = "luna-vault is not connected to this dashboard (LUNA_VAULT_URL and LUNA_VAULT_TOKEN)."
	}
	h.App.Log.Error("vault: luna-vault", "error", err)
	return c.HTML(http.StatusBadGateway, "pages/vault/unavailable", page(h.App, c, map[string]any{"Message": msg}))
}

// formErrors are luna-vault's validation errors, or a message for the
// errors a form shows.
func formErrors(err error, field string) (validation.Errors, bool) {
	var ve *vaultapi.Error
	if !errors.As(err, &ve) {
		return nil, false
	}
	switch {
	case len(ve.Fields) > 0:
		return validation.Errors(ve.Fields), true
	case ve.Code == "wrong_passphrase":
		return validation.Errors{field: {"Wrong passphrase."}}, true
	case ve.Code == "locked":
		return validation.Errors{field: {"Too many wrong passphrases. Try again later."}}, true
	case ve.Code == "already_set_up":
		return validation.Errors{field: {"A vault passphrase is already set."}}, true
	case ve.Code == "too_many":
		return validation.Errors{"name": {"The limit is reached."}}, true
	case ve.Code == "conflict":
		return validation.Errors{"name": {"Someone changed this secret meanwhile. Open it again and repeat your change."}}, true
	}
	return nil, false
}

// noStore keeps pages with secrets out of caches and the back button's
// memory where browsers allow.
func noStore(c *web.Ctx) { c.W.Header().Set("Cache-Control", "no-store") }

/* ---------------- the section: vaults of every project ---------------- */

// VaultRow is a vault in the section's table.
type VaultRow struct {
	vaultapi.Vault
	Project models.Application
}

// Index is /vault: the passphrase's state and the vaults of the project
// the sidebar picked (or of every project).
func (h Vault) Index(c *web.Ctx) error {
	return h.index(c, http.StatusOK, nil, map[string]string{"kind": "sealed"})
}

func (h Vault) index(c *web.Ctx, status int, errs validation.Errors, form map[string]string) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	st, err := cl.Status(ctx, a)
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	if st.UnlockedUntil == nil && a.Unlock != "" {
		clearUnlockCookie(c) // expired or ended elsewhere
	}
	svc, err := fullstack.Make[*apps.Service](h.App)
	if err != nil {
		return err
	}
	uid, _ := userID(c)
	projects, err := svc.AppsOf(ctx, uid)
	if err != nil {
		return err
	}
	scope := projects
	if p := currentProject(c.R, projects); p != nil {
		scope = []models.Application{*p}
	}
	q := strings.ToLower(strings.TrimSpace(c.Query("q")))
	var rows []VaultRow
	if st.SetUp {
		for _, p := range scope {
			list, err := cl.Vaults(ctx, a, p.PublicID)
			if err != nil {
				return h.fail(c, err, "/vault")
			}
			for _, v := range list {
				if q == "" || strings.Contains(strings.ToLower(v.Name), q) || strings.Contains(strings.ToLower(p.Name), q) {
					rows = append(rows, VaultRow{v, p})
				}
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Project.Name != rows[j].Project.Name {
			return strings.ToLower(rows[i].Project.Name) < strings.ToLower(rows[j].Project.Name)
		}
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})
	noStore(c)
	return c.HTML(status, "pages/vault/index", page(h.App, c, map[string]any{
		"Status": st, "Rows": rows, "Scope": scope, "Query": c.Query("q"), "Errors": errs, "Form": form,
		"Done": vaultNotice(c.Query("done")), "OpenNew": errs != nil,
	}))
}

// CreateVault makes a vault in the project of the form (the developer's).
func (h Vault) CreateVault(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	act, err := vaultActor(c)
	if err != nil {
		return err
	}
	form := map[string]string{"project": c.R.PostFormValue("project"), "name": c.R.PostFormValue("name"), "kind": c.R.PostFormValue("kind")}
	svc, err := fullstack.Make[*apps.Service](h.App)
	if err != nil {
		return err
	}
	uid, _ := userID(c)
	a, err := svc.AppOf(c.Context(), uid, form["project"])
	if errors.Is(err, apps.ErrNotFound) {
		return h.index(c, http.StatusUnprocessableEntity, validation.Errors{"project": {"Choose a project."}}, form)
	}
	if err != nil {
		return err
	}
	v, err := cl.CreateVault(c.Context(), act, a.PublicID, form["name"], form["kind"])
	if errs, ok := formErrors(err, "name"); ok {
		return h.index(c, http.StatusUnprocessableEntity, errs, form)
	}
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	return c.Redirect(http.StatusSeeOther, vaultHome(a, v.ID)+"?done=created")
}

var vaultNotices = map[string]string{
	"created":   "The vault is ready. Add its first secret.",
	"renamed":   "Renamed.",
	"deleted":   "Deleted.",
	"saved":     "Saved.",
	"restored":  "The version is restored as the newest one.",
	"locked":    "The vault is locked.",
	"unlocked":  "Unlocked.",
	"changed":   "The passphrase is changed.",
	"relock":    "Your unlock had ended, so nothing was saved. Repeat the change.",
	"recovered": "The new passphrase is set.",
}

func vaultNotice(key string) string { return vaultNotices[key] }

/* ---------------- the passphrase ---------------- */

// passphraseRules checks a new passphrase in the dashboard: the same rule
// as luna-vault (12 characters), confirmed, and not the login password.
func (h Vault) passphraseRules(c *web.Ctx, field, pass, confirm string) validation.Errors {
	switch {
	case utf8.RuneCountInString(pass) < 12:
		return validation.Errors{field: {"The passphrase must be at least 12 characters."}}
	case pass != confirm:
		return validation.Errors{field + "_confirmation": {"The passphrases do not match."}}
	}
	if u, ok := auth.User(c); ok {
		if same, _ := users.SameAsPassword(c.Context(), h.App, u.ProviderUserID, pass); same {
			return validation.Errors{field: {"Use a passphrase other than your login password."}}
		}
	}
	return nil
}

// Setup is the form that sets the vault passphrase.
func (h Vault) Setup(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	st, err := cl.Status(c.Context(), a)
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	if st.SetUp {
		return c.Redirect(http.StatusSeeOther, "/vault")
	}
	return c.HTML(http.StatusOK, "pages/vault/setup", page(h.App, c, nil))
}

// DoSetup sets the passphrase, unlocks, and shows the recovery code once.
func (h Vault) DoSetup(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	pass := c.R.PostFormValue("passphrase")
	if errs := h.passphraseRules(c, "passphrase", pass, c.R.PostFormValue("passphrase_confirmation")); errs != nil {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/setup", page(h.App, c, map[string]any{"Errors": errs}))
	}
	code, err := cl.Setup(c.Context(), a, pass)
	if errs, ok := formErrors(err, "passphrase"); ok {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/setup", page(h.App, c, map[string]any{"Errors": errs}))
	}
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	if token, until, err := cl.Unlock(c.Context(), a, pass); err == nil {
		setUnlockCookie(c, token, until)
	}
	noStore(c)
	return c.HTML(http.StatusOK, "pages/vault/recovery", page(h.App, c, map[string]any{"Code": code, "First": true}))
}

// ShowUnlock is the passphrase form; ?back= is where to go after.
func (h Vault) ShowUnlock(c *web.Ctx) error {
	return h.unlockPage(c, http.StatusOK, nil)
}

func safeBack(back string) string {
	if !localPath(back) || strings.HasPrefix(back, "/vault/unlock") {
		return "/vault"
	}
	return back
}

func (h Vault) unlockPage(c *web.Ctx, status int, errs validation.Errors) error {
	back := safeBack(c.Query("back"))
	if c.R.Method == http.MethodPost {
		back = safeBack(c.R.PostFormValue("back"))
	}
	return c.HTML(status, "pages/vault/unlock", page(h.App, c, map[string]any{"BackTo": back, "Errors": errs, "Relock": strings.HasSuffix(back, "done=relock")}))
}

// Unlock checks the passphrase and keeps the unlock token in the cookie.
func (h Vault) Unlock(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	token, until, err := cl.Unlock(c.Context(), a, c.R.PostFormValue("passphrase"))
	if errs, ok := formErrors(err, "passphrase"); ok {
		return h.unlockPage(c, http.StatusUnprocessableEntity, errs)
	}
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	setUnlockCookie(c, token, until)
	return c.Redirect(http.StatusSeeOther, safeBack(c.R.PostFormValue("back")))
}

// Lock ends the unlock.
func (h Vault) Lock(c *web.Ctx) error {
	LockVault(h.App, c)
	return c.Redirect(http.StatusSeeOther, "/vault?done=locked")
}

// ShowPassphrase is the form that changes the passphrase.
func (h Vault) ShowPassphrase(c *web.Ctx) error {
	return c.HTML(http.StatusOK, "pages/vault/passphrase", page(h.App, c, nil))
}

// ChangePassphrase changes the passphrase.
func (h Vault) ChangePassphrase(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	next := c.R.PostFormValue("new_passphrase")
	if errs := h.passphraseRules(c, "new_passphrase", next, c.R.PostFormValue("new_passphrase_confirmation")); errs != nil {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/passphrase", page(h.App, c, map[string]any{"Errors": errs}))
	}
	err = cl.ChangePassphrase(c.Context(), a, c.R.PostFormValue("passphrase"), next)
	if errs, ok := formErrors(err, "passphrase"); ok {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/passphrase", page(h.App, c, map[string]any{"Errors": errs}))
	}
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	return c.Redirect(http.StatusSeeOther, "/vault?done=changed")
}

// ShowRecover is the form that sets a new passphrase with the recovery code.
func (h Vault) ShowRecover(c *web.Ctx) error {
	return c.HTML(http.StatusOK, "pages/vault/recover", page(h.App, c, nil))
}

// Recover sets a new passphrase with the recovery code and shows the new code.
func (h Vault) Recover(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	next := c.R.PostFormValue("new_passphrase")
	if errs := h.passphraseRules(c, "new_passphrase", next, c.R.PostFormValue("new_passphrase_confirmation")); errs != nil {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/recover", page(h.App, c, map[string]any{"Errors": errs}))
	}
	code, err := cl.Recover(c.Context(), a, c.R.PostFormValue("recovery_code"), next)
	if errors.Is(err, vaultapi.ErrWrongPassword) {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/recover", page(h.App, c, map[string]any{"Errors": validation.Errors{"recovery_code": {"Wrong recovery code."}}}))
	}
	if errs, ok := formErrors(err, "recovery_code"); ok {
		return c.HTML(http.StatusUnprocessableEntity, "pages/vault/recover", page(h.App, c, map[string]any{"Errors": errs}))
	}
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	clearUnlockCookie(c)
	if token, until, err := cl.Unlock(c.Context(), a, next); err == nil {
		setUnlockCookie(c, token, until)
	}
	noStore(c)
	return c.HTML(http.StatusOK, "pages/vault/recovery", page(h.App, c, map[string]any{"Code": code, "Recovered": true}))
}

// NewRecoveryCode replaces the recovery code (unlocked) and shows it once.
func (h Vault) NewRecoveryCode(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	code, err := cl.NewRecoveryCode(c.Context(), a)
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	noStore(c)
	return c.HTML(http.StatusOK, "pages/vault/recovery", page(h.App, c, map[string]any{"Code": code}))
}

// kindTitles name the kinds of secrets.
var kindTitles = map[string]string{
	"login": "Login", "api_key": "API key", "connection": "Connection", "ssh_key": "SSH key", "note": "Secure note", "custom": "Other",
}

// KindTitle is a kind of secret's name (for the templates' kindTitle).
func KindTitle(kind string) string {
	if t, ok := kindTitles[kind]; ok {
		return t
	}
	return kind
}

// auditTitles say what a log line's action was.
var auditTitles = map[string]string{
	"setup": "Passphrase set", "unlock": "Unlocked", "unlock_failed": "Wrong passphrase", "lock": "Locked",
	"passphrase": "Passphrase changed", "recover": "Recovered with the code", "recovery_code": "New recovery code",
	"vault_create": "Vault made", "vault_rename": "Vault renamed", "vault_delete": "Vault deleted",
	"secret_create": "Secret added", "secret_update": "Secret changed", "secret_delete": "Secret deleted",
	"secret_restore": "Version restored", "reveal": "Revealed", "reveal_denied": "Reveal refused", "master_rewrap": "Key rewrapped",
}

// AuditTitle is a log action's name (for the templates' auditTitle).
func AuditTitle(action string) string {
	if t, ok := auditTitles[action]; ok {
		return t
	}
	return action
}

// AuditRow is a log line as the pages show it.
type AuditRow struct {
	vaultapi.Entry
	Project *models.Application
	Link    string
}

// Activity is what the developer did with their vaults, newest first.
func (h Vault) Activity(c *web.Ctx) error {
	cl, err := h.client()
	if err != nil {
		return err
	}
	a, err := vaultActor(c)
	if err != nil {
		return err
	}
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	p, err := cl.MyAudit(c.Context(), a, before, 50)
	if err != nil {
		return h.fail(c, err, "/vault")
	}
	svc, err := fullstack.Make[*apps.Service](h.App)
	if err != nil {
		return err
	}
	uid, _ := userID(c)
	projects, _ := svc.AppsOf(c.Context(), uid)
	byID := map[string]*models.Application{}
	for i := range projects {
		byID[projects[i].PublicID] = &projects[i]
	}
	rows := auditRows(p.Items, func(e vaultapi.Entry) *models.Application { return byID[e.AppID] })
	next := ""
	if p.Next > 0 {
		next = "/vault/activity?before=" + strconv.FormatInt(p.Next, 10)
	}
	return c.HTML(http.StatusOK, "pages/vault/activity", page(h.App, c, map[string]any{"Rows": rows, "NextURL": next, "MeID": a.User}))
}

func auditRows(items []vaultapi.Entry, project func(vaultapi.Entry) *models.Application) []AuditRow {
	out := make([]AuditRow, len(items))
	for i, e := range items {
		r := AuditRow{Entry: e, Project: project(e)}
		if r.Project != nil && e.VaultID != "" && e.Action != "vault_delete" && e.Action != "secret_delete" {
			r.Link = vaultHome(r.Project, e.VaultID)
			if e.SecretID != "" {
				r.Link = secretHome(r.Project, e.VaultID, e.SecretID)
			}
		}
		out[i] = r
	}
	return out
}

/* ---------------- one vault ---------------- */

// current is the developer's application of {app} (404 for anyone else's),
// the luna-vault client and the actor.
func (h Vault) current(c *web.Ctx) (*vaultapi.Client, *models.Application, vaultapi.Actor, error) {
	_, a, err := Apps(h).current(c)
	if err != nil {
		return nil, nil, vaultapi.Actor{}, err
	}
	act, err := vaultActor(c)
	if err != nil {
		return nil, nil, vaultapi.Actor{}, err
	}
	cl, err := h.client()
	return cl, a, act, err
}

// Show is a vault: its secrets (no values), search, the new-secret menu,
// renaming and deleting.
func (h Vault) Show(c *web.Ctx) error {
	return h.show(c, http.StatusOK, nil, "")
}

func (h Vault) show(c *web.Ctx, status int, errs validation.Errors, name string) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	ctx := c.Context()
	self := vaultHome(a, c.Param("vault"))
	v, err := cl.Vault(ctx, act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	list, err := cl.Secrets(ctx, act, a.PublicID, v.ID, c.Query("q"))
	if err != nil {
		return h.fail(c, err, self)
	}
	st, err := cl.Status(ctx, act)
	if err != nil {
		return h.fail(c, err, self)
	}
	if name == "" {
		name = v.Name
	}
	noStore(c)
	return c.HTML(status, "pages/vault/show", page(h.App, c, map[string]any{
		"Application": a, "Vault": v, "Secrets": list, "Self": self, "Query": c.Query("q"), "Status": st,
		"Kinds": secretKinds, "Errors": errs, "Name": name, "Done": vaultNotice(c.Query("done")),
	}))
}

// Rename renames the vault.
func (h Vault) Rename(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	name := c.R.PostFormValue("name")
	_, err = cl.RenameVault(c.Context(), act, a.PublicID, c.Param("vault"), name)
	if errs, ok := formErrors(err, "name"); ok {
		return h.show(c, http.StatusUnprocessableEntity, errs, name)
	}
	if err != nil {
		return h.fail(c, err, vaultHome(a, c.Param("vault")))
	}
	return c.Redirect(http.StatusSeeOther, vaultHome(a, c.Param("vault"))+"?done=renamed")
}

// Delete deletes the vault and its secrets (the name typed to confirm).
func (h Vault) Delete(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := vaultHome(a, c.Param("vault"))
	v, err := cl.Vault(c.Context(), act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	if strings.TrimSpace(c.R.PostFormValue("confirm")) != v.Name {
		return h.show(c, http.StatusUnprocessableEntity, validation.Errors{"confirm": {"Type the vault's name to delete it."}}, "")
	}
	if err := cl.DeleteVault(c.Context(), act, a.PublicID, v.ID); err != nil {
		return h.fail(c, err, self)
	}
	return c.Redirect(http.StatusSeeOther, "/vault?done=deleted")
}

// Audit is the vault's log.
func (h Vault) Audit(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := vaultHome(a, c.Param("vault"))
	v, err := cl.Vault(c.Context(), act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	p, err := cl.VaultAudit(c.Context(), act, a.PublicID, v.ID, before, 50)
	if err != nil {
		return h.fail(c, err, self)
	}
	next := ""
	if p.Next > 0 {
		next = self + "/audit?before=" + strconv.FormatInt(p.Next, 10)
	}
	return c.HTML(http.StatusOK, "pages/vault/audit", page(h.App, c, map[string]any{
		"Application": a, "Vault": v, "Self": self, "NextURL": next, "MeID": act.User,
		"Rows": auditRows(p.Items, func(vaultapi.Entry) *models.Application { return a }),
	}))
}

/* ---------------- secrets ---------------- */

// SecretKind is a kind of secret with the fields it starts with.
type SecretKind struct {
	Key, Title string
	Fields     []vaultapi.Field
}

var secretKinds = []SecretKind{
	{"login", "Login", []vaultapi.Field{{Key: "username"}, {Key: "password", Secret: true}}},
	{"api_key", "API key", []vaultapi.Field{{Key: "key", Secret: true}}},
	{"connection", "Connection", []vaultapi.Field{{Key: "host"}, {Key: "port"}, {Key: "database"}, {Key: "username"}, {Key: "password", Secret: true}}},
	{"ssh_key", "SSH key", []vaultapi.Field{{Key: "username"}, {Key: "private_key", Secret: true}, {Key: "passphrase", Secret: true}}},
	{"note", "Secure note", []vaultapi.Field{{Key: "notes", Secret: true}}},
	{"custom", "Other", nil},
}

func kindOf(key string) SecretKind {
	for _, k := range secretKinds {
		if k.Key == key {
			return k
		}
	}
	return secretKinds[0]
}

// multiline field names get a text area.
var multiline = map[string]bool{"private_key": true, "notes": true, "certificate": true, "note": true}

// FieldRow is a field of the secret form.
type FieldRow struct {
	N         int
	Key       string
	Value     string
	Secret    bool
	Kept      bool // a stored secret value the form does not show
	Multiline bool
}

// ValueRow is a field as the secret page shows it.
type ValueRow struct {
	Key, Value string
	Secret     bool
}

func valueRows(fields []vaultapi.Field) []ValueRow {
	out := make([]ValueRow, len(fields))
	for i, f := range fields {
		out[i] = ValueRow{Key: f.Key, Secret: f.Secret}
		if f.Value != nil {
			out[i].Value = *f.Value
		}
	}
	return out
}

// SecretForm is the secret form's values.
type SecretForm struct {
	Name, Kind, URL, Tags, RotateAfter string
	Version                            int
	Fields                             []FieldRow
}

func formFromSecret(s vaultapi.Secret) SecretForm {
	f := SecretForm{Name: s.Name, Kind: s.Kind, URL: s.URL, Tags: strings.Join(s.Tags, ", "), Version: s.Version}
	if s.RotateAfter != nil {
		f.RotateAfter = s.RotateAfter.Format("2006-01-02")
	}
	for i, x := range s.Fields {
		r := FieldRow{N: i, Key: x.Key, Secret: x.Secret, Multiline: multiline[x.Key]}
		if x.Value != nil {
			r.Value = *x.Value
		} else if x.Secret {
			r.Kept = true
		}
		f.Fields = append(f.Fields, r)
	}
	return f.withBlanks()
}

// withBlanks adds empty rows for new fields (three; the page's script adds more).
func (f SecretForm) withBlanks() SecretForm {
	n := len(f.Fields)
	for i := 0; i < 3; i++ {
		f.Fields = append(f.Fields, FieldRow{N: n + i})
	}
	return f
}

// readSecretForm reads the posted form: fields fk.N (name), fv.N (value),
// fs.N (secret), fo.N (a stored secret value is kept when fv.N is empty).
func readSecretForm(c *web.Ctx) (SecretForm, vaultapi.SecretInput, validation.Errors) {
	r := c.R
	_ = r.ParseForm()
	f := SecretForm{
		Name: r.PostFormValue("name"), Kind: r.PostFormValue("kind"), URL: r.PostFormValue("url"),
		Tags: r.PostFormValue("tags"), RotateAfter: r.PostFormValue("rotate_after"),
	}
	f.Version, _ = strconv.Atoi(r.PostFormValue("version"))
	in := vaultapi.SecretInput{Name: f.Name, Kind: f.Kind, URL: f.URL}
	for _, t := range strings.Split(f.Tags, ",") {
		if t = strings.TrimSpace(t); t != "" {
			in.Tags = append(in.Tags, t)
		}
	}
	var errs validation.Errors
	if f.RotateAfter != "" {
		t, err := time.Parse("2006-01-02", f.RotateAfter)
		if err != nil {
			errs = validation.Errors{"rotate_after": {"The date must look like 2026-12-31."}}
		} else {
			in.RotateAfter = &t
		}
	}
	var ns []int
	for k := range r.PostForm {
		if rest, ok := strings.CutPrefix(k, "fk."); ok {
			if n, err := strconv.Atoi(rest); err == nil && n >= 0 && n < 200 {
				ns = append(ns, n)
			}
		}
	}
	sort.Ints(ns)
	for _, n := range ns {
		s := strconv.Itoa(n)
		row := FieldRow{N: len(f.Fields), Key: strings.TrimSpace(r.PostFormValue("fk." + s)), Value: r.PostFormValue("fv." + s),
			Secret: r.PostFormValue("fs."+s) != "", Kept: r.PostFormValue("fo."+s) != ""}
		if row.Key == "" && row.Value == "" {
			continue
		}
		row.Multiline = multiline[row.Key] || strings.Contains(row.Value, "\n")
		field := vaultapi.Field{Key: row.Key, Secret: row.Secret}
		if !(row.Kept && row.Secret && row.Value == "") {
			v := row.Value
			field.Value = &v
		}
		in.Fields = append(in.Fields, field)
		if row.Secret {
			row.Value = "" // never sent back into the page
			row.Kept = row.Kept || field.Value != nil
		}
		f.Fields = append(f.Fields, row)
	}
	return f.withBlanks(), in, errs
}

// secretFieldErrors maps luna-vault's "fields.N.key" errors to the form's rows.
func secretFieldErrors(errs validation.Errors) validation.Errors {
	out := validation.Errors{}
	for k, v := range errs {
		if strings.HasPrefix(k, "fields.") {
			out["fields"] = append(out["fields"], v...)
			continue
		}
		out[k] = v
	}
	return out
}

// NewSecret is the form for a secret of ?kind=.
func (h Vault) NewSecret(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := vaultHome(a, c.Param("vault"))
	v, err := cl.Vault(c.Context(), act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	k := kindOf(c.Query("kind"))
	f := SecretForm{Kind: k.Key}
	for i, x := range k.Fields {
		f.Fields = append(f.Fields, FieldRow{N: i, Key: x.Key, Secret: x.Secret, Multiline: multiline[x.Key]})
	}
	return h.newSecretPage(c, http.StatusOK, a, v, f.withBlanks(), nil)
}

func (h Vault) newSecretPage(c *web.Ctx, status int, a *models.Application, v vaultapi.Vault, f SecretForm, errs validation.Errors) error {
	noStore(c)
	return c.HTML(status, "pages/vault/secret_new", page(h.App, c, map[string]any{
		"Application": a, "Vault": v, "Self": vaultHome(a, v.ID), "Form": f, "Kinds": secretKinds, "Errors": errs,
	}))
}

// CreateSecret adds the secret of the form.
func (h Vault) CreateSecret(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := vaultHome(a, c.Param("vault"))
	v, err := cl.Vault(c.Context(), act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	f, in, errs := readSecretForm(c)
	if errs != nil {
		return h.newSecretPage(c, http.StatusUnprocessableEntity, a, v, f, errs)
	}
	s, err := cl.CreateSecret(c.Context(), act, a.PublicID, v.ID, in)
	if errs, ok := formErrors(err, "name"); ok {
		return h.newSecretPage(c, http.StatusUnprocessableEntity, a, v, f, secretFieldErrors(errs))
	}
	if err != nil {
		return h.fail(c, err, self+"/new?kind="+url.QueryEscape(f.Kind))
	}
	return c.Redirect(http.StatusSeeOther, secretHome(a, v.ID, s.ID)+"?done=saved")
}

// Secret is a secret: its fields (secret ones hidden until revealed, one
// click each), the edit form, the versions, deleting.
func (h Vault) Secret(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := secretHome(a, c.Param("vault"), c.Param("secret"))
	v, err := cl.Vault(c.Context(), act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	s, err := cl.Secret(c.Context(), act, a.PublicID, v.ID, c.Param("secret"))
	if err != nil {
		return h.fail(c, err, self)
	}
	return h.secretPage(c, http.StatusOK, a, v, s, formFromSecret(s), nil)
}

func (h Vault) secretPage(c *web.Ctx, status int, a *models.Application, v vaultapi.Vault, s vaultapi.Secret, f SecretForm, errs validation.Errors) error {
	act, _ := vaultActor(c)
	cl, _ := h.client()
	versions, err := cl.Versions(c.Context(), act, a.PublicID, v.ID, s.ID)
	if err != nil {
		return h.fail(c, err, secretHome(a, v.ID, s.ID))
	}
	st, _ := cl.Status(c.Context(), act)
	noStore(c)
	return c.HTML(status, "pages/vault/secret", page(h.App, c, map[string]any{
		"Application": a, "Vault": v, "Secret": s, "Values": valueRows(s.Fields), "Form": f, "Errors": errs, "Versions": versions, "Status": st,
		"Kinds": secretKinds, "Self": secretHome(a, v.ID, s.ID), "VaultURL": vaultHome(a, v.ID), "Kind": kindOf(s.Kind),
		"CSRFToken": auth.CSRFToken(c), "Done": vaultNotice(c.Query("done")),
	}))
}

// UpdateSecret saves the edit form (If-Match: the version it showed).
func (h Vault) UpdateSecret(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := secretHome(a, c.Param("vault"), c.Param("secret"))
	v, err := cl.Vault(c.Context(), act, a.PublicID, c.Param("vault"))
	if err != nil {
		return h.fail(c, err, self)
	}
	f, in, errs := readSecretForm(c)
	if errs == nil {
		_, err = cl.UpdateSecret(c.Context(), act, a.PublicID, v.ID, c.Param("secret"), in, f.Version)
		if err == nil {
			return c.Redirect(http.StatusSeeOther, self+"?done=saved")
		}
		var ok bool
		if errs, ok = formErrors(err, "name"); !ok {
			return h.fail(c, err, self)
		}
		errs = secretFieldErrors(errs)
	}
	s, err := cl.Secret(c.Context(), act, a.PublicID, v.ID, c.Param("secret"))
	if err != nil {
		return h.fail(c, err, self)
	}
	return h.secretPage(c, http.StatusUnprocessableEntity, a, v, s, f, errs)
}

// DeleteSecret deletes a secret and its versions.
func (h Vault) DeleteSecret(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	if err := cl.DeleteSecret(c.Context(), act, a.PublicID, c.Param("vault"), c.Param("secret")); err != nil {
		return h.fail(c, err, secretHome(a, c.Param("vault"), c.Param("secret")))
	}
	return c.Redirect(http.StatusSeeOther, vaultHome(a, c.Param("vault"))+"?done=deleted")
}

// Restore makes a previous version current.
func (h Vault) Restore(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	self := secretHome(a, c.Param("vault"), c.Param("secret"))
	n, err := strconv.Atoi(c.Param("n"))
	if err != nil {
		return web.ErrNotFound
	}
	if _, err := cl.Restore(c.Context(), act, a.PublicID, c.Param("vault"), c.Param("secret"), n); err != nil {
		return h.fail(c, err, self)
	}
	return c.Redirect(http.StatusSeeOther, self+"?done=restored")
}

// Reveal answers the page's script with field values ({"fields": [...]}
// in, {"values": {...}} out). 403 {"code": "unlock_required"} sends the
// page to the unlock form.
func (h Vault) Reveal(c *web.Ctx) error {
	cl, a, act, err := h.current(c)
	if err != nil {
		return err
	}
	var in struct {
		Fields []string `json:"fields"`
	}
	if err := c.DecodeJSON(&in); err != nil {
		return err
	}
	values, err := cl.Reveal(c.Context(), act, a.PublicID, c.Param("vault"), c.Param("secret"), in.Fields)
	noStore(c)
	if err != nil {
		var ve *vaultapi.Error
		if errors.As(err, &ve) && ve.Status < 500 {
			if ve.Code == "unlock_required" {
				clearUnlockCookie(c)
			}
			return c.JSON(ve.Status, map[string]any{"error": ve.Message, "code": ve.Code,
				"unlock": unlockURL(secretHome(a, c.Param("vault"), c.Param("secret")))})
		}
		h.App.Log.Error("vault: reveal", "error", err)
		return c.JSON(http.StatusBadGateway, map[string]string{"error": "luna-vault cannot be reached right now."})
	}
	return c.JSON(http.StatusOK, map[string]any{"values": values})
}
