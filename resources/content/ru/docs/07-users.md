---
title: Пользователи
description: Регистрация, вход с обновляемыми токенами, сброс пароля и ваши данные о каждом пользователе.
---
Luna хранит тех, кто пользуется вашим приложением: регистрация, вход по имени пользователя или email, сброс пароля и небольшое хранилище ваших данных о каждом пользователе. **Пользователи** в боковой панели показывают их; там же можно добавлять, менять и удалять пользователей и их данные.

## Регистрация и вход

С ключом с правом `auth:login` (подойдёт и браузерный):

```bash
curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"email": "ann@example.com", "username": "ann", "password": "длинный пароль"}' \
  {{auth}}/v1/users

curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"login": "ann", "password": "длинный пароль"}' \
  {{auth}}/v1/sessions
```

Оба отвечают:

```json
{"user": {...}, "access_token": "eyJ...", "refresh_token": "...", "token_type": "Bearer", "expires_in": 900}
```

- **Access-токен** — JWT на 15 минут; передавайте его как `Authorization: Bearer …` в `GET /v1/me`.
- **Refresh-токен** живёт 30 дней и меняется при каждом использовании: `POST /v1/tokens/refresh` с `{"refresh_token": "…"}` выдаёт новую пару. Повторное использование старого refresh-токена завершает этот вход везде.
- `POST /v1/tokens/revoke` — выход.
- Ваш бэкенд может проверить access-токен через `POST /v1/tokens/verify` (`{active, sub, exp, user}`).

Имя пользователя — 3–32 символа из `a-z 0-9 . _ -`; логин с `@` считается email. Вход и регистрация ограничены 10 запросами в минуту на проект и адрес (`429` с `Retry-After`).

## Сброс пароля

Укажите **URL сброса пароля** в настройках проекта (страница вашего приложения). `POST /v1/password/forgot` с `{"email": "…"}` отправит пользователю ссылку на эту страницу с `?token=`; ваша страница отправляет `POST /v1/password/reset` с `{"token", "password"}`. После этого все входы пользователя завершаются.

## Ваши данные о пользователях

Храните небольшие значения у каждого пользователя, до 100 ключей по 16 КиБ текста, серверным ключом:

```bash
curl -X PUT -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"value": "Kyiv"}' {{auth}}/v1/users/USER_ID/data/profile.city

curl -X PATCH -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"data": {"plan": "pro", "trial": null}}' {{auth}}/v1/users/USER_ID/data
```

`null` удаляет ключ. Пользователь может читать (но не менять) свои данные своим access-токеном: `GET /v1/me/data`.

## Управление пользователями с сервера

`auth:users.read` — список и поиск пользователей (`GET /v1/users?q=ann`); `auth:users.write` — смена email, имени или пароля и удаление. Новый пароль или удаление завершают входы пользователя.
