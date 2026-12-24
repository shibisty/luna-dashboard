package admin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fullstack"
	database "fullstack-orm"
	"orm"

	"luna-dashboard/app/models"
)

// The directory: what an administrator sees and does. The lists are read
// with plain SQL (counts next to every row); changes go through the
// models, and every change is written to the audit log by the caller's
// Actor.

func (s *Service) sql() (orm.SQLExecutor, error) { return fullstack.Make[orm.SQLExecutor](s.app) }

// ListQuery is what a list is asked for.
type ListQuery struct {
	Q       string // a search in names and emails
	Status  string // developers: "", active, blocked, admins
	Owner   int64  // projects: of one developer
	Sort    string
	Desc    bool
	Page    int
	PerPage int
}

func (q *ListQuery) clean() {
	q.Q = strings.TrimSpace(q.Q)
	if len(q.Q) > 200 {
		q.Q = q.Q[:200]
	}
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PerPage < 1 {
		q.PerPage = 25
	}
	if q.PerPage > 100 {
		q.PerPage = 100
	}
}

// List is a page of a list.
type List[T any] struct {
	Items    []T   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PerPage  int   `json:"per_page"`
	LastPage int   `json:"last_page"`
}

func newList[T any](q ListQuery, total int64) List[T] {
	last := int((total + int64(q.PerPage) - 1) / int64(q.PerPage))
	if last == 0 {
		last = 1
	}
	return List[T]{Items: []T{}, Total: total, Page: q.Page, PerPage: q.PerPage, LastPage: last}
}

// args numbers the placeholders of a query built in pieces.
type args struct{ v []any }

func (a *args) add(v any) string {
	a.v = append(a.v, v)
	return "$" + strconv.Itoa(len(a.v))
}

// like escapes a search for ILIKE and wraps it in %.
func like(q string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
}

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	u := t.Time.UTC()
	return &u
}

// Developer is a developer account as an administrator sees it.
type Developer struct {
	ID            int64      `json:"id"`
	Name          string     `json:"name"`
	Email         string     `json:"email"`
	IsAdmin       bool       `json:"is_admin"`
	Blocked       bool       `json:"blocked"`
	BlockedAt     *time.Time `json:"blocked_at"`
	BlockedReason string     `json:"blocked_reason"`
	CreatedAt     *time.Time `json:"created_at"`
	LastLoginAt   *time.Time `json:"last_login_at"`
	Projects      int        `json:"projects"`
	ActiveKeys    int        `json:"active_keys"`
}

const developerColumns = `u.id, u.name, u.email, u.is_admin, u.blocked_at, u.blocked_reason, u.created_at, u.last_login_at,
	(SELECT count(*) FROM applications a WHERE a.user_id = u.id) AS projects,
	(SELECT count(*) FROM api_keys k JOIN applications a ON a.id = k.application_id WHERE a.user_id = u.id AND k.revoked_at IS NULL) AS active_keys`

func scanDeveloper(row interface{ Scan(...any) error }) (Developer, error) {
	var d Developer
	var blocked, created, login sql.NullTime
	err := row.Scan(&d.ID, &d.Name, &d.Email, &d.IsAdmin, &blocked, &d.BlockedReason, &created, &login, &d.Projects, &d.ActiveKeys)
	d.BlockedAt, d.CreatedAt, d.LastLoginAt = timePtr(blocked), timePtr(created), timePtr(login)
	d.Blocked = d.BlockedAt != nil
	return d, err
}

var developerSorts = map[string]string{
	"created": "u.id", "name": "lower(u.name)", "email": "u.email",
	"projects": "projects", "last_login": "u.last_login_at",
}

func order(sorts map[string]string, q ListQuery, def string) string {
	col, ok := sorts[q.Sort]
	if !ok {
		col = sorts[def]
		q.Desc = true
	}
	dir := "ASC NULLS FIRST"
	if q.Desc {
		dir = "DESC NULLS LAST"
	}
	return " ORDER BY " + col + " " + dir
}

// Developers lists the developer accounts, newest first unless sorted.
func (s *Service) Developers(ctx context.Context, q ListQuery) (List[Developer], error) {
	q.clean()
	db, err := s.sql()
	if err != nil {
		return List[Developer]{}, err
	}
	var a args
	where := " WHERE true"
	if q.Q != "" {
		p := a.add(like(q.Q))
		where += " AND (u.name ILIKE " + p + " OR u.email ILIKE " + p + ")"
	}
	switch q.Status {
	case "blocked":
		where += " AND u.blocked_at IS NOT NULL"
	case "active":
		where += " AND u.blocked_at IS NULL"
	case "admins":
		where += " AND u.is_admin"
	}
	var total int64
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM users u"+where, a.v...).Scan(&total); err != nil {
		return List[Developer]{}, err
	}
	out := newList[Developer](q, total)
	query := "SELECT " + developerColumns + " FROM users u" + where + order(developerSorts, q, "created") +
		", u.id DESC LIMIT " + a.add(q.PerPage) + " OFFSET " + a.add((q.Page-1)*q.PerPage)
	rows, err := db.QueryContext(ctx, query, a.v...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDeveloper(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, d)
	}
	return out, rows.Err()
}

// Developer returns one account, or ErrNotFound.
func (s *Service) Developer(ctx context.Context, id int64) (Developer, error) {
	db, err := s.sql()
	if err != nil {
		return Developer{}, err
	}
	d, err := scanDeveloper(db.QueryRowContext(ctx, "SELECT "+developerColumns+" FROM users u WHERE u.id = $1", id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// Signin is a place an account is signed in from besides the browser:
// luna-studio or Luna Admin.
type Signin struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"` // studio, admin
	Name       string     `json:"name"`
	Client     string     `json:"client"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	CreatedAt  *time.Time `json:"created_at"`
}

// Access is how an account is signed in right now.
type Access struct {
	Sessions int      `json:"sessions"` // browser sessions that have not expired
	Signins  []Signin `json:"signins"`
}

const identityOf = `identity::jsonb->>'provider' = 'local' AND identity::jsonb->>'provider_user_id' = $1`

// AccessOf lists the account's live sessions and signed-in apps.
func (s *Service) AccessOf(ctx context.Context, userID int64) (Access, error) {
	out := Access{Signins: []Signin{}}
	db, err := s.sql()
	if err != nil {
		return out, err
	}
	now := s.now().UTC()
	uid := strconv.FormatInt(userID, 10)
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM passport_sessions WHERE expires_at > $2 AND "+identityOf, uid, now).Scan(&out.Sessions); err != nil {
		return out, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT public_id::text, 'studio', name, client, last_used_at, expires_at, created_at FROM studio_tokens
			WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2
		UNION ALL
		SELECT public_id::text, 'admin', name, client, last_used_at, expires_at, created_at FROM admin_tokens
			WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > $2
		ORDER BY 7 DESC`, userID, now)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var g Signin
		var used, exp, created sql.NullTime
		if err := rows.Scan(&g.ID, &g.Kind, &g.Name, &g.Client, &used, &exp, &created); err != nil {
			return out, err
		}
		g.LastUsedAt, g.ExpiresAt, g.CreatedAt = timePtr(used), timePtr(exp), timePtr(created)
		out.Signins = append(out.Signins, g)
	}
	return out, rows.Err()
}

// Project is a developer's application as an administrator sees it.
type Project struct {
	ID         string     `json:"id"` // the app_id the other services know
	Name       string     `json:"name"`
	CreatedAt  *time.Time `json:"created_at"`
	OwnerID    int64      `json:"owner_id"`
	OwnerName  string     `json:"owner_name"`
	OwnerEmail string     `json:"owner_email"`
	OwnerBlock bool       `json:"owner_blocked"`
	Keys       int        `json:"keys"`
	ActiveKeys int        `json:"active_keys"`
	LastUsedAt *time.Time `json:"last_used_at"` // the latest use of any of its keys

	internalID int64
}

const projectColumns = `a.id, a.public_id::text, a.name, a.created_at, u.id, u.name, u.email, u.blocked_at IS NOT NULL,
	(SELECT count(*) FROM api_keys k WHERE k.application_id = a.id) AS keys,
	(SELECT count(*) FROM api_keys k WHERE k.application_id = a.id AND k.revoked_at IS NULL) AS active_keys,
	(SELECT max(k.last_used_at) FROM api_keys k WHERE k.application_id = a.id) AS last_used`

const projectFrom = " FROM applications a JOIN users u ON u.id = a.user_id"

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var p Project
	var created, used sql.NullTime
	err := row.Scan(&p.internalID, &p.ID, &p.Name, &created, &p.OwnerID, &p.OwnerName, &p.OwnerEmail, &p.OwnerBlock, &p.Keys, &p.ActiveKeys, &used)
	p.CreatedAt, p.LastUsedAt = timePtr(created), timePtr(used)
	return p, err
}

var projectSorts = map[string]string{
	"created": "a.id", "name": "lower(a.name)", "owner": "u.email", "keys": "active_keys", "last_used": "last_used",
}

// Projects lists the projects of every developer (or of q.Owner).
func (s *Service) Projects(ctx context.Context, q ListQuery) (List[Project], error) {
	q.clean()
	db, err := s.sql()
	if err != nil {
		return List[Project]{}, err
	}
	var a args
	where := " WHERE true"
	if q.Q != "" {
		p := a.add(like(q.Q))
		where += " AND (a.name ILIKE " + p + " OR a.public_id::text ILIKE " + p + " OR u.email ILIKE " + p + " OR u.name ILIKE " + p + ")"
	}
	if q.Owner != 0 {
		where += " AND a.user_id = " + a.add(q.Owner)
	}
	var total int64
	if err := db.QueryRowContext(ctx, "SELECT count(*)"+projectFrom+where, a.v...).Scan(&total); err != nil {
		return List[Project]{}, err
	}
	out := newList[Project](q, total)
	query := "SELECT " + projectColumns + projectFrom + where + order(projectSorts, q, "created") +
		", a.id DESC LIMIT " + a.add(q.PerPage) + " OFFSET " + a.add((q.Page-1)*q.PerPage)
	rows, err := db.QueryContext(ctx, query, a.v...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, p)
	}
	return out, rows.Err()
}

// Project returns one project by its public id, or ErrNotFound.
func (s *Service) Project(ctx context.Context, publicID string) (Project, error) {
	if !validUUID(publicID) {
		return Project{}, ErrNotFound
	}
	db, err := s.sql()
	if err != nil {
		return Project{}, err
	}
	p, err := scanProject(db.QueryRowContext(ctx, "SELECT "+projectColumns+projectFrom+" WHERE a.public_id = $1", publicID))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// Key is an API key of a project, without anything secret: the hint is
// what the dashboard shows too (sk_live_…Q9xF).
type Key struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Hint       string     `json:"hint"`
	Scopes     []string   `json:"scopes"`
	Origins    []string   `json:"origins"`
	IPs        []string   `json:"ips"`
	Active     bool       `json:"active"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

func list(l models.StringList) []string {
	if l == nil {
		return []string{}
	}
	return []string(l)
}

// KeysOf lists a project's keys, active first, newest first.
func (s *Service) KeysOf(ctx context.Context, p Project) ([]Key, error) {
	repo, err := database.Repo[models.APIKey](s.app)
	if err != nil {
		return nil, err
	}
	all, err := repo.Where("application_id", "=", p.internalID).OrderByDesc("id").Get(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Key, 0, len(all))
	for _, active := range []bool{true, false} {
		for _, k := range all {
			if k.Active() == active {
				out = append(out, Key{ID: k.PublicID, Name: k.Name, Kind: k.Kind, Hint: k.Hint, Scopes: list(k.Scopes), Origins: list(k.Origins),
					IPs: list(k.IPs), Active: active, LastUsedAt: k.LastUsedAt, RevokedAt: k.RevokedAt, CreatedAt: k.CreatedAt.UTC()})
			}
		}
	}
	return out, nil
}

// Day is a day's count in a series.
type Day struct {
	Date  string `json:"date"` // 2026-12-24 (UTC)
	Count int    `json:"count"`
}

// Overview is the numbers of the whole dashboard.
type Overview struct {
	Developers       int         `json:"developers"`
	Blocked          int         `json:"blocked"`
	Admins           int         `json:"admins"`
	Projects         int         `json:"projects"`
	EmptyAccounts    int         `json:"empty_accounts"` // developers without a project
	ActiveKeys       int         `json:"active_keys"`
	KeysUsed24h      int         `json:"keys_used_24h"`
	ProjectsActive7d int         `json:"projects_active_7d"` // a key used within a week
	Signups7d        int         `json:"signups_7d"`
	Signups30d       int         `json:"signups_30d"`
	Projects7d       int         `json:"projects_7d"`
	Projects30d      int         `json:"projects_30d"`
	Sessions         int         `json:"sessions"`
	Studios          int         `json:"studios"`
	SignupsByDay     []Day       `json:"signups_by_day"`  // the last 30 days, oldest first
	ProjectsByDay    []Day       `json:"projects_by_day"` // the last 30 days, oldest first
	RecentDevelopers []Developer `json:"recent_developers"`
	RecentProjects   []Project   `json:"recent_projects"`
}

// Overview counts the accounts, projects and keys.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	var o Overview
	db, err := s.sql()
	if err != nil {
		return o, err
	}
	now := s.now().UTC()
	err = db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM users),
		(SELECT count(*) FROM users WHERE blocked_at IS NOT NULL),
		(SELECT count(*) FROM users WHERE is_admin),
		(SELECT count(*) FROM applications),
		(SELECT count(*) FROM users u WHERE NOT EXISTS (SELECT 1 FROM applications a WHERE a.user_id = u.id)),
		(SELECT count(*) FROM api_keys WHERE revoked_at IS NULL),
		(SELECT count(*) FROM api_keys WHERE revoked_at IS NULL AND last_used_at > $1),
		(SELECT count(DISTINCT application_id) FROM api_keys WHERE last_used_at > $2),
		(SELECT count(*) FROM users WHERE created_at > $2),
		(SELECT count(*) FROM users WHERE created_at > $3),
		(SELECT count(*) FROM applications WHERE created_at > $2),
		(SELECT count(*) FROM applications WHERE created_at > $3),
		(SELECT count(*) FROM passport_sessions WHERE expires_at > $4),
		(SELECT count(*) FROM studio_tokens WHERE revoked_at IS NULL AND expires_at > $4)`,
		now.Add(-24*time.Hour), now.AddDate(0, 0, -7), now.AddDate(0, 0, -30), now).Scan(
		&o.Developers, &o.Blocked, &o.Admins, &o.Projects, &o.EmptyAccounts, &o.ActiveKeys, &o.KeysUsed24h, &o.ProjectsActive7d,
		&o.Signups7d, &o.Signups30d, &o.Projects7d, &o.Projects30d, &o.Sessions, &o.Studios)
	if err != nil {
		return o, err
	}
	if o.SignupsByDay, err = s.byDay(ctx, db, "users", now); err != nil {
		return o, err
	}
	if o.ProjectsByDay, err = s.byDay(ctx, db, "applications", now); err != nil {
		return o, err
	}
	devs, err := s.Developers(ctx, ListQuery{PerPage: 6})
	if err != nil {
		return o, err
	}
	projects, err := s.Projects(ctx, ListQuery{PerPage: 6})
	if err != nil {
		return o, err
	}
	o.RecentDevelopers, o.RecentProjects = devs.Items, projects.Items
	return o, nil
}

// byDay counts a table's rows by the day they were created, for the last
// 30 days (UTC), days without rows included. The table name is ours.
func (s *Service) byDay(ctx context.Context, db orm.SQLExecutor, table string, now time.Time) ([]Day, error) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := today.AddDate(0, 0, -29)
	rows, err := db.QueryContext(ctx, "SELECT to_char(created_at, 'YYYY-MM-DD'), count(*) FROM "+table+" WHERE created_at >= $1 GROUP BY 1", from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var d string
		var n int
		if err := rows.Scan(&d, &n); err != nil {
			return nil, err
		}
		counts[d] = n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Day, 30)
	for i := range out {
		d := from.AddDate(0, 0, i).Format("2006-01-02")
		out[i] = Day{Date: d, Count: counts[d]}
	}
	return out, nil
}

// Actor is the administrator doing something, for the audit log.
type Actor struct {
	User *models.User
	IP   string
}

func (s *Service) log(ctx context.Context, by Actor, action, targetType, targetID, target string, detail map[string]any) error {
	repo, err := database.Repo[models.AdminAudit](s.app)
	if err != nil {
		return err
	}
	text := ""
	if len(detail) > 0 {
		b, err := json.Marshal(detail)
		if err != nil {
			return err
		}
		text = string(b)
	}
	if len([]rune(target)) > 254 {
		target = string([]rune(target)[:254])
	}
	return repo.Create(ctx, &models.AdminAudit{AdminID: by.User.ID, AdminEmail: by.User.Email, Action: action,
		TargetType: targetType, TargetID: targetID, Target: target, Detail: text, IP: by.IP, CreatedAt: s.now().UTC()})
}

func (s *Service) target(ctx context.Context, id int64) (*orm.Repository[models.User], *models.User, error) {
	repo, err := s.users()
	if err != nil {
		return nil, nil, err
	}
	u, err := repo.Find(ctx, id)
	if errors.Is(err, orm.ErrNotFound) {
		return nil, nil, ErrNotFound
	}
	return repo, u, err
}

// Block stops an account: it is signed out everywhere, cannot sign in,
// and its applications' API keys are refused (services notice within
// their cache time, 60 s) until Unblock.
func (s *Service) Block(ctx context.Context, by Actor, id int64, reason string) error {
	repo, u, err := s.target(ctx, id)
	if err != nil {
		return err
	}
	if u.ID == by.User.ID {
		return &Refused{"You cannot block your own account."}
	}
	if u.IsAdmin {
		return &Refused{"An administrator cannot be blocked. Take the administrator right away first."}
	}
	reason = strings.Join(strings.Fields(reason), " ")
	if len([]rune(reason)) > 300 {
		reason = string([]rune(reason)[:300])
	}
	now := s.now().UTC()
	u.BlockedAt, u.BlockedReason = &now, reason
	if err := repo.Update(ctx, u); err != nil {
		return err
	}
	if _, err := s.endAccess(ctx, u.ID); err != nil {
		return err
	}
	return s.log(ctx, by, "developer.block", "developer", strconv.FormatInt(u.ID, 10), u.Email, map[string]any{"reason": reason})
}

// Unblock lets a blocked account sign in again; its keys work again.
func (s *Service) Unblock(ctx context.Context, by Actor, id int64) error {
	repo, u, err := s.target(ctx, id)
	if err != nil {
		return err
	}
	if !u.Blocked() {
		return nil
	}
	u.BlockedAt, u.BlockedReason = nil, ""
	if err := repo.Update(ctx, u); err != nil {
		return err
	}
	return s.log(ctx, by, "developer.unblock", "developer", strconv.FormatInt(u.ID, 10), u.Email, nil)
}

// SetAdmin gives or takes the administrator right. Nobody changes their
// own: an administrator cannot lock everyone out by mistake.
func (s *Service) SetAdmin(ctx context.Context, by Actor, id int64, on bool) error {
	repo, u, err := s.target(ctx, id)
	if err != nil {
		return err
	}
	if u.ID == by.User.ID {
		return &Refused{"You cannot change your own administrator right."}
	}
	if on && u.Blocked() {
		return &Refused{"A blocked account cannot be an administrator. Unblock it first."}
	}
	if u.IsAdmin == on {
		return nil
	}
	u.IsAdmin = on
	if err := repo.Update(ctx, u); err != nil {
		return err
	}
	action := "developer.admin.grant"
	if !on {
		action = "developer.admin.revoke"
		if err := s.endAdminTokens(ctx, u.ID); err != nil {
			return err
		}
	}
	return s.log(ctx, by, action, "developer", strconv.FormatInt(u.ID, 10), u.Email, nil)
}

// SignOut ends every login of an account: browser sessions, their refresh
// tokens, luna-studio and Luna Admin. The account can sign in again.
func (s *Service) SignOut(ctx context.Context, by Actor, id int64) (int64, error) {
	_, u, err := s.target(ctx, id)
	if err != nil {
		return 0, err
	}
	if u.ID == by.User.ID {
		return 0, &Refused{"Sign out of your own account from the app's menu."}
	}
	n, err := s.endAccess(ctx, u.ID)
	if err != nil {
		return 0, err
	}
	return n, s.log(ctx, by, "developer.signout", "developer", strconv.FormatInt(u.ID, 10), u.Email, map[string]any{"ended": n})
}

func (s *Service) endAdminTokens(ctx context.Context, userID int64) error {
	db, err := s.sql()
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "UPDATE admin_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL", userID, s.now().UTC())
	return err
}

// endAccess ends the account's sessions, refresh tokens and app tokens.
func (s *Service) endAccess(ctx context.Context, userID int64) (int64, error) {
	db, err := s.sql()
	if err != nil {
		return 0, err
	}
	uid := strconv.FormatInt(userID, 10)
	now := s.now().UTC()
	var n int64
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{"DELETE FROM passport_sessions WHERE " + identityOf, []any{uid}},
		{"DELETE FROM passport_refresh_tokens WHERE " + identityOf, []any{uid}},
		{"UPDATE studio_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL", []any{userID, now}},
		{"UPDATE admin_tokens SET revoked_at = $2 WHERE user_id = $1 AND revoked_at IS NULL", []any{userID, now}},
	} {
		res, err := db.ExecContext(ctx, q.sql, q.args...)
		if err != nil {
			return n, err
		}
		n += res.RowsAffected
	}
	return n, nil
}

// DeleteDeveloper deletes an account with its projects and their keys.
// confirm must be the account's email. What the projects keep in the
// other services (users, sites, files, forms) is not deleted here, as
// when a developer deletes a project in the dashboard; the controller
// deletes their vaults in luna-vault.
func (s *Service) DeleteDeveloper(ctx context.Context, by Actor, id int64, confirm string) error {
	repo, u, err := s.target(ctx, id)
	if err != nil {
		return err
	}
	if u.ID == by.User.ID {
		return &Refused{"You cannot delete your own account."}
	}
	if u.IsAdmin {
		return &Refused{"An administrator cannot be deleted. Take the administrator right away first."}
	}
	if strings.ToLower(strings.TrimSpace(confirm)) != u.Email {
		return &Refused{"Type the account's email to confirm."}
	}
	d, err := s.Developer(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.endAccess(ctx, u.ID); err != nil {
		return err
	}
	if err := repo.Delete(ctx, u.ID); err != nil {
		return err
	}
	return s.log(ctx, by, "developer.delete", "developer", strconv.FormatInt(u.ID, 10), u.Email, map[string]any{"name": u.Name, "projects": d.Projects})
}

// DeleteProject deletes a project with its keys. confirm must be the
// project's name. See DeleteDeveloper about the other services.
func (s *Service) DeleteProject(ctx context.Context, by Actor, publicID, confirm string) error {
	p, err := s.Project(ctx, publicID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(confirm) != strings.TrimSpace(p.Name) {
		return &Refused{"Type the project's name to confirm."}
	}
	repo, err := database.Repo[models.Application](s.app)
	if err != nil {
		return err
	}
	if err := repo.Delete(ctx, p.internalID); err != nil {
		return err
	}
	return s.log(ctx, by, "project.delete", "project", p.ID, p.Name, map[string]any{"owner": p.OwnerEmail, "keys": p.Keys})
}

// RevokeKey stops a project's key; services notice within their cache
// time (60 s).
func (s *Service) RevokeKey(ctx context.Context, by Actor, publicID, keyID string) error {
	p, err := s.Project(ctx, publicID)
	if err != nil {
		return err
	}
	if !validUUID(keyID) {
		return ErrNotFound
	}
	repo, err := database.Repo[models.APIKey](s.app)
	if err != nil {
		return err
	}
	k, err := repo.Where("public_id", "=", keyID).Where("application_id", "=", p.internalID).First(ctx)
	if errors.Is(err, orm.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !k.Active() {
		return nil
	}
	now := s.now().UTC()
	k.RevokedAt = &now
	if err := repo.Update(ctx, k); err != nil {
		return err
	}
	return s.log(ctx, by, "key.revoke", "key", k.PublicID, k.Name, map[string]any{"project": p.Name, "project_id": p.ID, "hint": k.Hint})
}

// LogUser records a change of a project's end user (made in luna-auth by
// the controller).
func (s *Service) LogUser(ctx context.Context, by Actor, action string, p Project, userID, email string) error {
	return s.log(ctx, by, action, "user", userID, email, map[string]any{"project": p.Name, "project_id": p.ID})
}

// AuditEntry is a line of the audit log.
type AuditEntry struct {
	ID         int64           `json:"id"`
	At         time.Time       `json:"at"`
	AdminID    int64           `json:"admin_id"`
	AdminEmail string          `json:"admin_email"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Target     string          `json:"target"`
	Detail     json.RawMessage `json:"detail"`
	IP         string          `json:"ip"`
}

// Audit lists what administrators did, newest first; q searches the
// actions, the targets and the administrators' emails.
func (s *Service) Audit(ctx context.Context, q ListQuery) (List[AuditEntry], error) {
	q.clean()
	repo, err := database.Repo[models.AdminAudit](s.app)
	if err != nil {
		return List[AuditEntry]{}, err
	}
	b := repo.Query()
	if q.Q != "" {
		p := like(q.Q)
		b = b.WhereGroup(func(g *orm.Query) {
			g.Where("action", "ILIKE", p).OrWhere("target", "ILIKE", p).OrWhere("admin_email", "ILIKE", p).OrWhere("target_id", "ILIKE", p)
		})
	}
	page, err := b.OrderByDesc("id").Paginate(ctx, q.Page, q.PerPage)
	if err != nil {
		return List[AuditEntry]{}, fmt.Errorf("admin: audit: %w", err)
	}
	out := newList[AuditEntry](q, page.Total)
	for _, e := range page.Items {
		detail := json.RawMessage("null")
		if e.Detail != "" {
			detail = json.RawMessage(e.Detail)
		}
		out.Items = append(out.Items, AuditEntry{ID: e.ID, At: e.CreatedAt.UTC(), AdminID: e.AdminID, AdminEmail: e.AdminEmail, Action: e.Action,
			TargetType: e.TargetType, TargetID: e.TargetID, Target: e.Target, Detail: detail, IP: e.IP})
	}
	return out, nil
}

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}
