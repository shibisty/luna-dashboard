---
title: Privacy policy
description: What personal data Luna collects, why, how long it is kept, and your rights.
---
*Last updated: {{updated}}*

This policy explains how {{operator}} ("we") handles personal data in Luna: the dashboard at {{dashboard}} and its services. It covers two groups of people: **developers**, who have an account in the dashboard, and **end users** of the projects developers build with Luna.

## Developers: what we collect

| Data | Why | Kept |
|---|---|---|
| Name, email, password (as a hash) | your account and signing in | until you delete the account |
| Sessions and sign-in tokens, the browser's address and user agent | keeping you signed in, security | 30 days |
| Your projects, keys (as hashes), pages, files, forms | providing the service | until you delete them |
| Language and theme choices | showing the dashboard your way (cookies) | 1 year |
| Analytics, only if you allow it | understanding how the site is used | see below |

The legal bases are the contract with you (providing Luna), our legitimate interest in keeping it secure, and your consent for analytics.

## End users of your projects

When your app uses Luna, we store your end users' accounts, the data you keep about them, their form submissions and files **on your behalf**. You decide what is collected and why; we are your processor. We do not use that data for our own purposes, sell it, or share it except as needed to run the service (hosting below). End users should contact the project's owner first; we help developers answer their requests.

## Cookies

- `session_id`, `luna_refresh`, `luna_remember`: keep you signed in (needed).
- `csrf_token`: protects forms (needed).
- `luna_lang`, `luna_theme`, `luna_project`, `luna_sidebar`: your preferences (needed for the dashboard to remember them).
- `luna_consent`: your answer about analytics.
- `_ga`, `_ga_*` and the cookies of the tags in our Google Tag Manager container: Google Analytics and Google Tag Manager, **only after you click Accept** in the banner. They never load on the vault's pages.

## Analytics

If you accept, the site loads Google Analytics 4 and Google Tag Manager (which runs our analytics tags) to count visits and see which pages are used. Google receives the pages you open, your browser's details and an address it shortens; we do not send it your name, email or project data. You can change your answer at any time with **Cookie settings** at the bottom of every page. See [how Google uses data](https://policies.google.com/technologies/partner-sites).

## Where data is kept

Luna runs on DigitalOcean (Kubernetes and Spaces object storage) and sends email from its own mail server. Google (analytics, with consent) may process data in the United States under the EU's standard contractual clauses.

## Security

Passwords and API keys are stored only as hashes; traffic is encrypted (HTTPS); services reach each other over a private network; files are private unless you make them public.

## Your rights

You can see, correct, export and delete your data: most of it in the dashboard (your profile, your projects and deleting them), the rest, including deleting your account, by writing to {{email}}. You can object to processing, withdraw consent for analytics at any time, and complain to your data protection authority. We answer within 30 days.

## Changes

We will post changes here and update the date above; for significant ones we will tell you in the dashboard or by email.

## Contact

{{operator}}, {{email}}.
