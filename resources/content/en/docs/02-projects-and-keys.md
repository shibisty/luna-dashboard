---
title: Projects and API keys
description: How projects separate your apps, which keys to use where, the scopes and how to rotate a secret.
---
A **project** is one application of yours: a site, a mobile app, a game. Its users, pages, files, forms and keys belong to it alone; the same email registered in two projects is two different accounts.

## Server keys and browser keys

| | Server key | Browser key |
|---|---|---|
| Prefix | `sk_live_…` | `pk_live_…` |
| Where | your backend, scripts, CI | JavaScript in a web page |
| Scopes | any | `auth:login`, `pages:read`, `files:read` |
| Limited by | an optional list of networks (CIDR) | the origins you allow (`https://shop.example`) |

A server key sent from a browser (with an `Origin` header) is refused, so a leaked page cannot use it. A browser key is public by design: it can only do what any visitor may do (sign in, read published pages, read public files).

## Scopes

| Scope | Allows |
|---|---|
| `auth:login` | register, log in and log out end users, reset passwords |
| `auth:users.read`, `auth:users.write` | list, read, change and delete end users |
| `auth:data.read`, `auth:data.write` | your data about each user (key–value) |
| `pages:read` | published pages, the site and its menu |
| `pages:write` | the editor's API: drafts, publishing (and previews with `?draft=1`) |
| `files:read` | list and read files (browser keys: public files only) |
| `files:write` | upload, change and delete files |
| `forms:read`, `forms:write` | forms and their submissions |

Give each key the fewest scopes it needs: a site's front end needs `pages:read`; the server that registers users needs `auth:login`.

## Sending a key

Every service reads the key from the `X-API-Key` header, never from the URL:

```bash
curl -H "X-API-Key: $LUNA_KEY" {{auth}}/v1/ping
```

`/v1/ping` answers with the project the key belongs to, which is a quick way to check a key.

## The secret is shown once

Luna keeps only a hash of the secret. If you lose it, open the key and click **New secret**: the old secret stops working within a minute (services cache a valid key for 60 seconds). **Revoke** removes a key for good. The keys list shows when each key was last used.
