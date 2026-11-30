---
title: Getting started
description: Create an account and a project, make an API key and read your first published page.
---
Luna is a backend for websites and apps. Every **project** in the dashboard gets its own end users, site, files and forms, and you reach them over HTTPS with the project's API keys. This guide takes you from an empty account to a page served by the API.

## 1. Create an account

Open [the dashboard]({{dashboard}}/register), enter your name, email and a password. You are signed in right away. *Remember me* keeps you signed in for 30 days on that browser.

## 2. Create a project

Click **+** next to the project picker in the sidebar and give the project a name, for example *Shop*. The picker decides which project the lists show; *All projects* shows every one of them.

## 3. Make an API key

Open **Settings**, click the project's name and, under **API keys**, click **Create a key**:

- a **server key** (`sk_live_…`) for your backend: any scopes, optionally limited to your servers' networks;
- a **browser key** (`pk_live_…`) for code in a web page: only the origins you list, and only `auth:login`, `pages:read` and `files:read`.

The secret is shown **once**. Copy it into your server's configuration (an environment variable, never your repository). See [Projects and API keys](/docs/projects-and-keys) for scopes and rotation.

## 4. Design a page

Open **Templates**: with a project picked it opens the site editor. Add a page, drag in a few blocks, and click **Publish**. See [The site editor](/docs/site-editor).

## 5. Read it over the API

A key with `pages:read` renders the published page with its layout and CSS:

```bash
curl -H "X-API-Key: $LUNA_KEY" "{{pages}}/v1/render?slug=/"
```

The answer is JSON with `html`, `css`, `title` and `seo`: put them into your own site's template, or serve them as they are.

## What next

- Put structured data on pages (products, articles, team members): [Page data](/docs/page-data).
- Collect messages and sign-ups: [Forms](/docs/forms).
- Let people register and sign in to your app: [End users](/docs/users).
- Store images and documents: [Files](/docs/files).
- Edit a site on your own computer: [Luna Studio](/docs/luna-studio).
