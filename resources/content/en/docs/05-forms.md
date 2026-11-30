---
title: Forms
description: Add a form to a page, collect submissions with files, export them as CSV or read them over the API.
---
Forms are built in the site editor and kept by Luna: you do not need a server to receive them.

## Add a form

1. In **Templates**, drag a **Form** block onto a page.
2. Select it to set its fields (text, email, phone, number, date, select, checkboxes, files…), which are required, their checks and the messages shown after sending.
3. Publish the page. The published form sends to Luna on its own; nothing else to wire.

Spam protection is built in: a hidden honeypot field and a limit of 10 submissions a minute per visitor (300 per project). Files sent with a form are stored privately in the project's [Files](/docs/files), in *Form uploads/<form name>*, and count against its quota (up to 10 files, 10 MiB each).

## Read submissions

**Forms** in the sidebar lists the forms with how many submissions each has and when the last arrived. Open a form for a table of its submissions (newest first), links to the files, **Download CSV** and deleting a submission (its files go with it).

## Over the API

A server key with `forms:read` (and `forms:write` to change forms or delete submissions):

```bash
curl -H "X-API-Key: $LUNA_KEY" {{forms}}/v1/forms
curl -H "X-API-Key: $LUNA_KEY" "{{forms}}/v1/forms/FORM_ID/submissions?limit=50&offset=0"
```

Each submission has `data` (the fields), `files` and `meta`: the page it came from, the referrer, the language, and the visitor's address with its end cut off.

## Sending from your own code

The address the published form uses also takes JSON, so a form of your own app can post to it:

```bash
curl -X POST -H "Content-Type: application/json" \
  -d '{"data": {"email": "ann@example.com", "message": "Hello"}}' \
  {{forms}}/submit/PROJECT_ID/forms/FORM_ID/submissions
```

It needs no key and allows any origin. Answers: `201` kept, `422` with `errors` by field, `429` too many.
