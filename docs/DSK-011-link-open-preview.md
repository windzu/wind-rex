---
name: DSK-011
description: "Defines the desktop terminal link opening rules for HTTP(S) URLs, local paths, OSC 8 hyperlinks, remote host downloads with Markdown/HTML relative asset bundling, and configurable external editors. Use when you change terminal link routing, remote file downloads, asset bundling, or external file opening."
metadata:
  created: "2026-11-26"
  updated: "2026-12-16"
---

# DSK-011: Desktop terminal link opening and external file handoff

Status: built (Refs #42, #70; Side Preview removed in favor of external opening + remote asset bundling).

This document defines predictable link opening rules for desktop terminal links in WindRex. It extends [`DSK-010`](DSK-010-trim-browser-and-web.md).

## Problem

1. Agents print web URLs, local paths, remote paths, and OSC 8 hyperlinks in terminal panes. Links need consistent routing, clear errors when a file is missing or a remote host is offline, and protection against unsafe device/pipe paths.
2. An earlier in-window Side Preview panel sat beside the active tab's panes (`inset` layout). Opening and closing it shrank and expanded every terminal pane, sending two `Resize` (`SIGWINCH`) cycles to remote shells and TUIs; on high-latency hosts this caused noticeable full-screen redraw and scroll-back churn. Meanwhile, desktop OSes already provide superior native viewers (Preview.app, browsers, VS Code/Cursor/Zed) that never resize or occlude the terminal.

## Goal

- Route every clicked terminal link cleanly to an external application without ever resizing or occluding terminal panes.
- Keep all HTTP(S) links (web pages, online docs, direct image URLs) in the system default browser (`DSK-010`).
- Open local files directly and download remote files into `~/Downloads` (with macOS quarantine) before opening externally.
- When downloading a remote Markdown (`.md`, `.markdown`, `.mdx`) or HTML (`.html`, `.htm`) file that references relative assets (images, stylesheets, scripts), bundle those relative assets alongside the downloaded document in a dedicated subfolder of `~/Downloads` so external viewers (VS Code, Typora, browsers) render all images and styles intact.
- Provide a **Settings › Terminal › Open Code & Docs With** preference (`fileOpener` in `settings.json`): System Default (default), Visual Studio Code, Cursor, Zed, or a custom application name/path, with `:line` jump support for VS Code, Cursor, and Zed. Hold `⌥` (`Option`/`Alt`) while clicking to always open in the system default app.
- Show clear inline banner or transfer errors when a file is missing, blocked, or on an offline/unsupported host.

## Non-goals

- In-window Side Preview drawer or embedded image/Markdown renderer on Desktop (removed to eliminate terminal resize/redraw churn and reduce maintenance surface).
- Changing iOS or web client link handling. iOS keeps its built-in Quick Look and HTML/SVG WKWebView previews (`docs/IOS-025-html-svg-preview.md`).
- Changing terminal inline image protocols (Kitty, Sixel, iTerm2).

## Design

### Behavior

1. **Trigger gestures**: On macOS, `⌘`-click (`Ctrl`-click on Linux and Windows) follows the rule matrix below. Holding Option/Alt (`⌥⌘`-click) bypasses any custom `fileOpener` setting and opens the file directly in the system default application.
2. **HTTP(S) links**: All `http://`, `https://`, and schemeless web links (`docs.example.com/guide`) open in the system default browser. On local panes, an existing local file at the same relative path takes precedence over a schemeless web path.
3. **Local files and folders**: Plain paths and OSC 8 `file://` URIs (with optional `:line` or `:line:col`) are checked with `isUnsafeLocalPath`, resolved against the pane's working directory, and verified with `os.Stat`. Missing or unreadable files show a banner error instead of failing silently. Directories open in the system file manager; files open via the configured `fileOpener` (for code/Markdown/text) or system default app (for images, HTML, PDFs, and other formats).
4. **Remote files**: On a remote host that supports file transfer, clicking a file downloads it into `~/Downloads` (showing progress in the pane's transfer toast without touching pane layout), applies macOS `com.apple.quarantine`, and opens it externally. Offline or unsupported hosts show a banner error naming the host.
5. **Remote Markdown & HTML relative asset bundling**:
   - After downloading a remote `.md`/`.markdown`/`.mdx` or `.html`/`.htm` file (up to 4 MB UTF-8 text), WindRex inspects it for relative local asset references:
     - Markdown: AST image nodes (`![alt](dest)`, including inside lists/blockquotes/tables and linked images `[![alt](src)](href)`) and embedded HTML `<img src="...">` tags.
     - HTML: relative `src` / `href` / `data` references on `<img>`, `<link>`, `<script>`, `<source>`, and `<object>`.
   - Remote `http(s)://`, `data:`, `mailto:`, `javascript:`, and `#anchor` references are left untouched.
   - If no relative assets are referenced, the downloaded file stays directly in `~/Downloads` and opens immediately.
   - If relative assets are referenced, WindRex creates a dedicated folder under `~/Downloads` (e.g. `~/Downloads/<stem>` or `~/Downloads/<stem> (1)`), places the document inside it, and downloads up to 32 unique referenced assets (concurrency 4, 20 MB per asset, 64 MB total) from the same remote host via `rex.Client.GetFile`, resolving paths against the original remote document's directory (`resolveRemoteRelative`).
   - Safe in-tree relative paths (`./charts/loss.png`, `img/a.svg`) are written to the matching relative path under the bundle folder and quarantined, so original links work verbatim. Parent-traversing (`../shared/fig.png`) or remote-absolute (`/work/fig.png`) asset references are written under `<bundle>/_assets/<hash>-<name>` (never escaping the bundle directory), quarantined, and rewritten in the downloaded copy of the document.
   - Individual missing or unreadable assets are skipped gracefully so the document still opens.
6. **External editor (`fileOpener`)**:
   - Stored in `settings.json` as `fileOpener` (`""` = System Default, `"vscode"`, `"cursor"`, `"zed"`, or a custom app name/path).
   - Applies to clicked Markdown, code, config, and plain-text files (`isCodeOrDocPath`). Images, HTML, PDFs, folders, and binaries always use the system default app.
   - For `"vscode"` / `"cursor"`, uses the CLI (`code -g path:line` / `cursor -g path:line`) when available on `PATH` (or standard macOS app bundle path), falling back to `open -a "Visual Studio Code"` / `open -a "Cursor"` on macOS. For `"zed"`, uses `zed path:line` or `open -a "Zed"`. For custom values, runs `open -a <name> <path>` on macOS (or direct executable invocation when a path/binary is given). If launching the configured app fails, falls back to the system default app (`Services.OpenURL`).

### Rule Matrix

| Link or Content Type | Local Session (`⌘`-click) | Remote Session (`⌘`-click) | Bypass (`⌥⌘`-click) |
| --- | --- | --- | --- |
| `http://`, `https://`, schemeless web URL | System default browser | System default browser | System default browser |
| Other URL schemes (`mailto:`, etc.) | System default handler | System default handler | System default handler |
| Images (`.png`, `.jpg`, `.svg`, etc.), PDF, HTML, binaries | System default app (Preview / Browser) | Download to `~/Downloads` (HTML bundles relative assets if any), quarantine, open in system default app | System default app |
| Markdown (`.md`, `.markdown`, `.mdx`) | Configured `fileOpener` (or system default) | Download to `~/Downloads` (bundles relative images if any), quarantine, open in `fileOpener` (or system default) | System default app |
| Code, config, logs (`.go`, `.ts`, `.py`, `.json`, `.txt`, etc., optional `:line`) | Configured `fileOpener` with `:line` jump (or system default) | Download to `~/Downloads`, quarantine, open in `fileOpener` with `:line` jump (or system default) | System default app |
| Folders / directories | System file manager (Finder) | Transfer error (`Folders are not downloaded yet`) | Same |
| Unsafe device/pipe path, missing local file, offline remote host | Error banner (no crash, no silent failure) | Error banner naming host and cause | Same |

### Code

- `link_preview.go`: External file opening (`App.openLinkWith`, `App.openLocalFileLink`, `App.openRemoteFileLink`, `App.openLocalFile`, `externalOpenCmd`, `App.openExternal`) and error banner feedback.
- `link_preview_route.go`: Link classification (`linkDest`, `linkPlan`, `classifyLink`, `parseFileLink`, `isCodeOrDocPath`, `needsAssetBundle`, `isUnsafeLocalPath`) and remote relative path resolution (`parseMarkdownAssetDest`, `resolveRemoteRelative`).
- `link_bundle.go`: Bounded remote Markdown/HTML relative asset extraction (`extractMarkdownAssets`, `extractHTMLAssets`), safe bundle directory creation, concurrent `GetFile` fetching, quarantine, and safe `_assets/` link rewriting.
- `upload.go`: `App.downloadWith(p, plan)` downloads remote files into `~/Downloads`, invokes `bundleRemoteDocument` for `.md`/`.html`, quarantines, and opens via `App.openLocalFile`.
- `find.go`: Routes `App.openLink` to `App.openLinkWith(p, link, a.mods&ui.Alt != 0)` and guards `isLink` with `isUnsafeLocalPath`.
- `settings.go`, `settingsview.go`: `FileOpener` preference (`fileOpener`) and **Settings › Terminal › Open Code & Docs With** selector (System Default / VS Code / Cursor / Zed / Custom).
- `locales/en.json`, `locales/zh-Hans.json`, `locales/catalog_gen.go`: Localized labels and error messages.

## Security

- **Untrusted device and pipe paths**: `isUnsafeLocalPath` rejects Windows device, pipe, and redirector forms (`\\.\`, `\\?\`, `\??\`, `\\;`) and checks `rex.VolumePath` before any `os.Stat`, `os.ReadFile`, or remote `GetFile` call (including every asset reference inside a remote Markdown or HTML file).
- **Quarantine preserved**: Every downloaded main file and bundled asset receives macOS `com.apple.quarantine` before external launch.
- **No path traversal in bundles**: In-tree relative asset paths are verified to stay strictly within `bundleDir`; `..` or absolute references are flattened into `<bundleDir>/_assets/<hash>-<base>` with link rewriting.
- **No shell injection**: External editors are launched directly via `exec.Command` argument arrays (never `sh -c`).
- **Bounded work**: Asset bundling caps document inspection at 4 MB, asset count at 32, per-asset size at 20 MB, total bundle bytes at 64 MB, and concurrent fetches at 4.

## Tests

- `link_preview_route_test.go`: Classification of URLs, plain paths, OSC 8 `file://`, `:line:col`, `isCodeOrDocPath`, `needsAssetBundle`, `resolveRemoteRelative`, and unsafe device/pipe path blocking.
- `link_open_test.go`: Local file opening (default app, VS Code/Cursor/Zed `:line` command building, custom app, `⌥⌘` bypass, missing file & unsafe path banner errors), remote file download + quarantine + external opening, remote Markdown & HTML relative asset bundling (in-tree `./charts/plot.png`, parent `../shared/logo.svg` rewrite to `_assets/`, missing asset tolerance, offline host error), and verification that clicking links never resizes terminal panes.
- `TestDesignTokens`, `TestGlassInk`, `TestCatalogsAgree`, `TestNoThreeDots`.
