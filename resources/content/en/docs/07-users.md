---
title: End users
description: Registration, sign-in with refreshing tokens, password resets and your own data about each user.
---
Luna keeps the people who use your app: registration, sign-in by username or email, password resets, and a small store of your data about each user. **Users** in the sidebar lists them; you can add, edit and delete users and their data there.

## Register and sign in

With a key holding `auth:login` (a browser key works):

```bash
curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"email": "ann@example.com", "username": "ann", "password": "a long password"}' \
  {{auth}}/v1/users

curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"login": "ann", "password": "a long password"}' \
  {{auth}}/v1/sessions
```

Both answer:

```json
{"user": {...}, "access_token": "eyJ...", "refresh_token": "...", "token_type": "Bearer", "expires_in": 900}
```

- The **access token** is a JWT valid for 15 minutes; send it as `Authorization: Bearer …` to `GET /v1/me`.
- The **refresh token** lasts 30 days and is replaced on every use: `POST /v1/tokens/refresh` with `{"refresh_token": "…"}` returns a new pair. Reusing an old refresh token ends that sign-in everywhere.
- `POST /v1/tokens/revoke` signs out.
- Your backend can check an access token with `POST /v1/tokens/verify` (`{active, sub, exp, user}`).

Usernames are 3–32 characters of `a-z 0-9 . _ -`; a login with `@` is an email. Sign-in and registration are limited to 10 a minute per project and address (`429` with `Retry-After`).

## Password reset

Set the project's **Password reset URL** in its settings (a page of your app). `POST /v1/password/forgot` with `{"email": "…"}` emails the user a link to that page with `?token=`; your page sends `POST /v1/password/reset` with `{"token", "password"}`. Every sign-in of that user then ends.

## Your data about users

Store small values per user, up to 100 keys of 16 KiB text each, with a server key:

```bash
curl -X PUT -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"value": "Kyiv"}' {{auth}}/v1/users/USER_ID/data/profile.city

curl -X PATCH -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"data": {"plan": "pro", "trial": null}}' {{auth}}/v1/users/USER_ID/data
```

`null` deletes a key. Users can read (not change) their own data with their access token at `GET /v1/me/data`.

## Managing users from your server

`auth:users.read` lists and searches users (`GET /v1/users?q=ann`); `auth:users.write` changes an email, a username or a password, or deletes a user. A new password or a deletion ends the user's sign-ins.
