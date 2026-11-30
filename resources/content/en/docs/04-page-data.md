---
title: Page data
description: Templates with fields, pages filled in through forms, and catalogues read over the API.
---
Some pages share one design and differ only in their data: products, articles, team members. In Luna the design is a **template**, and each product is a **page with data** that shows it.

## Give a page a template

1. In **Templates** (the editor), open the page that will be the design, for example `/products`.
2. Open the **Storage** panel and give the page a template of fields: mark elements as fields (`title` as text, `price` as a number with the format `0.00`, `photo` as an image, `specs` as a list).
3. Publish the page.

You can also type placeholders in text and links: `{{title}}` becomes a text field at once, and `{{entry.url}}` is the page's own address.

## Fill in pages

**Pages** in the sidebar lists the data of every template. **New entry** asks for the template, a name and an optional address; without an address the page goes under the design's, for example `/products/coffee-grinder`. The form has one input per field:

| Field type | Input |
|---|---|
| text, rich text | a line or an editor |
| number, date | checked as you save |
| image | URL and alt text (or pick from Files) |
| link | URL and label |
| yes/no | a checkbox; *no* hides the element |
| list | rows you add and remove |
| select | one of the template's options |

**Save** keeps a draft; **Publish** makes it live. Deleting an entry deletes its page.

## Read the data

```bash
# One page, rendered: the template's design filled with the page's values
curl -H "X-API-Key: $LUNA_KEY" "{{pages}}/v1/render?slug=/products/coffee-grinder"

# A catalogue: published pages of a template with their values
curl -H "X-API-Key: $LUNA_KEY" "{{pages}}/v1/pages?template=product&sort=-published_at&per_page=20"

# One page's values without HTML
curl -H "X-API-Key: $LUNA_KEY" "{{pages}}/v1/pages/PAGE_ID"
```

`/v1/pages` takes `template` (name or id), `parent`, `page`, `per_page` and `sort` (`published_at`, `title`, `slug`, `position`; `-` for descending). Each item has `fields` (the values), `seo` and `meta`.

> With `pages:write`, `?draft=1` on `/v1/render` shows the draft values: useful for a preview button in your own admin.

## How values are filled in

Text is escaped and rich text cleaned; images get `src` and `alt`; links get `href` and text; numbers and dates follow the field's format; a *no* removes the element; a list repeats its first item per row. A field without a value keeps the template's placeholder text.
