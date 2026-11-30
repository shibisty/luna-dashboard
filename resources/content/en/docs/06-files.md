---
title: Files
description: Store images and documents per project, public on a CDN or private behind signed links, with versions.
---
Every project has a drive: folders and files, 1 GiB by default. **Files** in the sidebar is its browser; the editor's assets and form uploads go there too.

## Public and private

- **Public** files are served from the CDN at a URL that never changes: use them for images on your site.
- **Private** files are read through a **signed link** that expires after 15 minutes.

## Upload

Small files (up to 10 MiB) in one request, with a server key holding `files:write`:

```bash
curl -H "X-API-Key: $LUNA_KEY" \
  -F visibility=public -F file=@logo.png \
  {{files}}/v1/files
```

Large files (up to 5 GiB) go straight to storage: ask for an upload address, `PUT` the bytes there, then confirm:

```bash
curl -H "X-API-Key: $LUNA_KEY" -H "Content-Type: application/json" \
  -d '{"name": "video.mp4", "size": 73400320, "visibility": "private"}' \
  {{files}}/v1/uploads
# → {"file": {...}, "upload": {"method": "PUT", "url": "...", "headers": {...}}}
curl -H "X-API-Key: $LUNA_KEY" -X POST {{files}}/v1/files/FILE_ID/complete
```

Fields you can add: `folder_id`, `name`, `rename=1` (take a free name instead of `409`), `replace_id` (a new version of an existing file), `dedupe=1` with `sha256` (reuse identical content already stored).

## Read

```bash
curl -H "X-API-Key: $LUNA_KEY" "{{files}}/v1/files?folder_id=&q=report&limit=50"
curl -H "X-API-Key: $LUNA_KEY" {{files}}/v1/files/FILE_ID/url
```

`/url` returns the public URL, or a signed one with `expires_at` (`?download=1` makes the browser save it). Images come with `width` and `height`. A browser key with `files:read` sees public files only.

## Versions

Uploading with `replace_id` keeps the file's id, name and URL and moves the old content to its history (10 versions are kept). `GET /v1/files/{id}/versions` lists them; a version can be downloaded, restored or deleted. Identical content is stored once, so versions of an unchanged file cost nothing.

## Limits

`GET /v1/usage` returns what the project uses. A full drive answers `507`, a file too large `413`.
