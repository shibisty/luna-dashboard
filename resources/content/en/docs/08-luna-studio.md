---
title: Luna Studio
description: The site editor on your own computer, with the site kept as a folder of files you can commit, and Claude as a helper.
---
Luna Studio runs the same editor on your computer. The site is a folder (HTML, CSS and the editor's project per page), so you can keep it in git, edit the HTML by hand, and upload it to a project when it is ready.

## Start a project

```bash
npx luna-studio new my-site
cd my-site
npm start
```

`new` makes the folder with a `site/` (an empty home page), `package.json` with the scripts, a README, and the settings for Claude (below), then installs the studio. The editor opens at `http://localhost:5174`.

Without a project, `npx luna-studio start ./site --open` edits any folder (it is created when missing).

## Commands

| Command | |
|---|---|
| `lunastudio new <name>` | a new project (`--title`, `--port`, `--git`, `--no-install`) |
| `lunastudio start [folder]` | the editor (`--port`, `--open`, `--dashboard <url>`, `--mcp`) |
| `lunastudio export [file.zip]` | the site as an archive the dashboard imports |
| `lunastudio import <file.zip>` | replace the site's designs with an archive's (page data stays) |
| `lunastudio mcp` | the MCP server for Claude |

## Connect to the dashboard

**Sign in** in the studio's bar opens the dashboard ({{dashboard}}), which asks you to allow the studio. Then the studio lists your projects:

- **Upload the folder here**: the folder's pages, layouts, templates and forms replace the project's; page data stays.
- **Save to the folder**: the project's designs and forms are written into the folder.
- Or pick a project and edit it directly, as in the dashboard.

The sign-in lasts 30 days of use. **Signed-in studios** in the dashboard's profile menu lists the studios and signs any of them out.

## Claude as a helper

A project made by `new` has `.mcp.json`, so Claude Code in that folder can see and change the open editor: add sections, restyle, fill in texts. Start the editor with `npm start` (it connects to Claude's MCP server), then ask Claude in the same folder. Elsewhere: `claude mcp add luna-studio -- lunastudio mcp` and `lunastudio start --mcp`.

## Working offline

Preview, export and import work without a connection. Forms submitted in a local preview are kept in `.studio/submissions/`, and images are kept inside the pages.
