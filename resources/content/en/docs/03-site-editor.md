---
title: The site editor
description: Design pages, layouts and templates in the visual editor, then publish them.
---
**Templates** in the sidebar opens the site editor of the project you picked (with *All projects* it lists every project's pages first). The editor is GrapesJS with Luna's plugins: the same editor runs in [Luna Studio](/docs/luna-studio) on your computer.

## What a site is made of

- **Site**: the styles every page shares (colors, fonts, global CSS) and settings.
- **Layouts**: a header and a footer around a slot; a page in a layout is put into its slot.
- **Pages**: a tree of pages with addresses (`/`, `/about`, `/products`). A page can be a design of its own, or carry a **template** of fields (see [Page data](/docs/page-data)).
- **Components**: blocks you reuse across pages (a header, a card). Change one and every copy follows.

## Working in the editor

- Drag blocks from **Blocks** onto the canvas; select an element to change its **Styles** and **Settings**.
- **Pages** (the sidebar's tree) adds, moves and nests pages; drag to reorder, *Alt + arrows* to move with the keyboard.
- **Fonts** adds Google Fonts, Bunny, Fontsource and Fontshare families.
- **Assets** uploads images to the project's [Files](/docs/files) and picks public ones.
- Edits are saved as you go (a draft); nothing changes on your site until you publish.

## Publishing

**Publish** makes the draft live: the page's HTML and CSS become what the API serves. Each publish is a revision; **Revisions** lists the last 20 and restores one as the draft. **Unpublish** takes a page off the site.

What a published page may contain is checked: scripts, iframes and unknown attributes are removed unless the site allows custom code or the iframe's host in its settings. When something is removed, the editor tells you after publishing.

## Previews

**Preview** opens the page as the site will show it (the published design, with draft data filled in) in a sandboxed tab.

## Export and import

The **⤓** and **⤒** buttons in the pages panel export the whole site as a ZIP (one folder per page, with its HTML, CSS and the editor's project) and import one back, replacing pages by address or adding copies. Page data stays out of the archive.

## Reading pages from your site

```bash
curl -H "X-API-Key: $LUNA_KEY" "{{pages}}/v1/render?slug=/about"
curl -H "X-API-Key: $LUNA_KEY" "{{pages}}/v1/site"
```

`/v1/render` returns the page in its layout with `html`, `css` (site, layout and page CSS in order), `title` and `seo`. `/v1/site` returns the site's name, settings, global CSS and its menu (published pages marked *in menu*). Answers carry an `ETag` and `Cache-Control: public, max-age=60`; send `If-None-Match` to get `304` when nothing changed.
