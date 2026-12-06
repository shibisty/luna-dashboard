---
title: Користувачі
description: Реєстрація, вхід з оновлюваними токенами, скидання пароля й ваші дані про кожного користувача.
---
Luna зберігає тих, хто користується вашим застосунком: реєстрація, вхід за іменем користувача або email, скидання пароля й невелике сховище ваших даних про кожного користувача. **Користувачі** в боковій панелі показують їх; там само можна додавати, змінювати й видаляти користувачів та їхні дані.

## Реєстрація та вхід

З ключем із правом `auth:login` (підійде й браузерний):

```bash
curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"email": "ann@example.com", "username": "ann", "password": "довгий пароль"}' \
  {{auth}}/v1/users

curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"login": "ann", "password": "довгий пароль"}' \
  {{auth}}/v1/sessions
```

Обидва відповідають:

```json
{"user": {...}, "access_token": "eyJ...", "refresh_token": "...", "token_type": "Bearer", "expires_in": 900}
```

- **Access-токен** — JWT на 15 хвилин; передавайте його як `Authorization: Bearer …` у `GET /v1/me`.
- **Refresh-токен** живе 30 днів і змінюється під час кожного використання: `POST /v1/tokens/refresh` з `{"refresh_token": "…"}` видає нову пару. Повторне використання старого refresh-токена завершує цей вхід усюди.
- `POST /v1/tokens/revoke` — вихід.
- Ваш бекенд може перевірити access-токен через `POST /v1/tokens/verify` (`{active, sub, exp, user}`).

Ім'я користувача — 3–32 символи з `a-z 0-9 . _ -`; логін з `@` вважається email. Вхід і реєстрація обмежені 10 запитами на хвилину на проєкт і адресу (`429` з `Retry-After`).

## Скидання пароля

Укажіть **URL скидання пароля** в налаштуваннях проєкту (сторінка вашого застосунку). `POST /v1/password/forgot` з `{"email": "…"}` надішле користувачеві посилання на цю сторінку з `?token=`; ваша сторінка надсилає `POST /v1/password/reset` з `{"token", "password"}`. Після цього всі входи користувача завершуються.

## Ваші дані про користувачів

Зберігайте невеликі значення в кожного користувача, до 100 ключів по 16 КіБ тексту, серверним ключем:

```bash
curl -X PUT -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"value": "Kyiv"}' {{auth}}/v1/users/USER_ID/data/profile.city

curl -X PATCH -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"data": {"plan": "pro", "trial": null}}' {{auth}}/v1/users/USER_ID/data
```

`null` видаляє ключ. Користувач може читати (але не змінювати) свої дані своїм access-токеном: `GET /v1/me/data`.

## Керування користувачами із сервера

`auth:users.read` — список і пошук користувачів (`GET /v1/users?q=ann`); `auth:users.write` — зміна email, імені чи пароля та видалення. Новий пароль або видалення завершують входи користувача.
