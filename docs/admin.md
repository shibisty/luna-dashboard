# The admin API (`/admin/v1`)

For Luna Admin, the administrators' desktop app (repository `luna-admin`).
Code: `app/admin`, `app/http/controllers/admin.go`; tests: `tests/admin_test.go`.

## Administrators

An administrator is a developer account with `users.is_admin`.

    go run . admin:grant <email>     # the first one; later ones can be made in the app
    go run . admin:revoke <email>
    go run . admin:list

The Platform seeder makes the owner an administrator.

## Signing in

OAuth 2.0 authorization code with PKCE (S256), like `/studio`, with the client
`luna-admin` and redirects to loopback http only (`http://127.0.0.1:<port>/…`,
`http://localhost:<port>/…`).

| | |
|---|---|
| `GET /admin/authorize` | the consent page (needs a dashboard login; 403 for an account that is not an administrator) |
| `POST /admin/token` | code + `code_verifier` → `{access_token: "lat_…", token_type, expires_in, administrator}`; 30 a minute |
| `POST /admin/revoke` | ends the calling token |

Tokens are kept as SHA-256 in `admin_tokens` and live `DASHBOARD_ADMIN_TTL`
(default `168h`) after their last use. Every call of `/admin/v1` checks that
the account is still an administrator and is not blocked: 401 for a token that
does not work, 403 for an account without the right.

## Endpoints

All JSON, `Authorization: Bearer lat_…`, `Cache-Control: no-store`. Errors are
`{"error": "…"}`; 409 is a refusal with the reason.

| | |
|---|---|
| `GET /me` | the administrator; the dashboard's name and connected services |
| `GET /overview` | counts, 30 days of new accounts and projects, the newest of both |
| `GET /developers` | `?q, status=active\|blocked\|admins, sort=created\|name\|email\|projects\|last_login, dir, page, per_page` |
| `GET /developers/{id}` | the account, its projects, its sessions and signed-in apps |
| `POST /developers/{id}/block` | `{"reason"}`; signs the account out, refuses its logins and its projects' API keys |
| `POST /developers/{id}/unblock` | |
| `POST /developers/{id}/admin` | `{"admin": true\|false}` |
| `POST /developers/{id}/signout` | ends sessions, refresh tokens, studio and admin tokens |
| `POST /developers/{id}/delete` | `{"confirm": the email}`; with its projects and keys |
| `GET /projects` | `?q, owner, sort=created\|name\|owner\|keys\|last_used, dir, page, per_page` |
| `GET /projects/{app}` | the project, its owner, its keys (hint, scopes, origins, networks; never a secret or a hash) |
| `GET /projects/{app}/usage` | what it holds in luna-auth, luna-pages, luna-files, luna-forms; each part says `connected` and may carry `error` |
| `POST /projects/{app}/delete` | `{"confirm": the name}` |
| `POST /projects/{app}/keys/{key}/revoke` | |
| `GET /projects/{app}/users` | the project's end users (luna-auth): `?q, page, per_page` |
| `GET /projects/{app}/users/{user}` | the user and the project's data about them |
| `POST /projects/{app}/users/{user}/delete` | `{"confirm": the email}` |
| `GET /audit` | what administrators changed: `?q, page, per_page` |

An administrator cannot block, delete or change the right of their own
account, and cannot block or delete another administrator (the right is taken
away first). Every change is a row of `admin_audit` (who, what, the target,
details, the client address from nginx's `X-Real-IP`).

Deleting a project or an account here does what deleting a project in the
dashboard does: the rows of this database. and its vaults in luna-vault. What the project keeps in
luna-auth, luna-pages, luna-files and luna-forms is not deleted.
