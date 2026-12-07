---
name: IOS-025
description: "WindRex previews tapped remote HTML and SVG files on iOS in an isolated WKWebView backed by a custom WKURLSchemeHandler that streams relative remote sub-resources on demand, while keeping QuickLook and Pane Gallery for raster images and other files. Use when changing iOS file preview, HTML/SVG rendering, or WebKit navigation security."
metadata:
  created: "2026-12-07"
  updated: "2026-12-07"
---

# IOS-025: Interactive HTML and SVG preview on iOS

Status: Implemented.

This design extends [`WEB-001`](WEB-001-open-files.md) (The iOS client) and complements [`IOS-007`](IOS-007-pane-gallery.md) (Pane Gallery).

## Problem

On iOS, WindRex already handles raster image previews (`png`, `jpg`, `jpeg`, `gif`, `webp`, `heic`, `avif`, `bmp`, `tiff`) through Kitty inline graphics, Pane Gallery (`ios/GoRex/Gallery/`), and QuickLook (`TerminalView+Open.swift`).

However, when a terminal prints a path to an `.html`, `.htm`, or `.svg` file (such as an agent-generated interactive chart, benchmark dashboard, Mermaid/ECharts/Plotly report, or vector diagram), tapping the link downloads only that single file and hands it to `QLPreviewController`:

1. **JavaScript is disabled in QuickLook**: Interactive HTML reports render blank or broken.
2. **Relative sub-resources fail**: Local images (`./chart.png`), stylesheets (`./style.css`), scripts (`./app.js`), and sibling `.html` links cannot load because QuickLook only sees the single downloaded HTML file.
3. **SVG scaling is inconsistent**: QuickLook does not consistently render or zoom vector `.svg` files across iOS releases, and `GalleryScanner` skips `.svg` because ImageIO does not decode it.

## Goal

- Render tapped `.html`, `.htm`, and `.svg` files in an isolated `WKWebView` with JavaScript enabled for interactive reports and native pinch-to-zoom.
- Load relative sub-resources (`<img>`, `<link>`, `<script>`, `<image>`, and clicked sibling `.html` links) on demand from the same remote host, session, and block via `Host.download`, without writing sub-resources permanently to disk or polluting the share sheet.
- Keep QuickLook (`QLPreviewController`) for raster images, PDFs, and all other file types, and offer one-tap handoff to Share or QuickLook from the web preview toolbar.
- Restore terminal keyboard focus (`typingBeforeLink`) on both Close tap and interactive swipe-to-dismiss, matching `OpenedFiles.Preview`.

## Non-goals

- Turning WindRex into a general-purpose web browser (no address bar, bookmarks, tabs, or persistent cookies).
- Replacing Pane Gallery (`IOS-007`) or QuickLook for raster images and PDFs.
- Rendering remote Markdown files with embedded images on iOS (tracked separately from HTML/SVG preview).

## Design

### Routing

In `TerminalView+Open.swift`, after `Host.download` saves the tapped file to `OpenedFiles.folder/<uuid>/<filename>`:

- If `WebPreviewSupport.shouldUseWebPreview(for: url)` is true (`.html`, `.htm`, `.svg`, case-insensitive), present `WebPreviewController` inside a `UINavigationController` (`.pageSheet` / full modal presentation with clean iOS 26 navigation chrome).
- Otherwise, keep presenting `OpenedFiles.Preview` (`QLPreviewController`) unchanged.

### Custom `WKURLSchemeHandler` (`windrex-preview://`)

Rather than loading from `file://` (which breaks relative remote assets and carries local filesystem origin risks), `WebPreviewController` registers `RemotePreviewSchemeHandler` for the `windrex-preview` scheme:

- **Canonical origin encoding** (`WebPreviewSupport.rootURL(for:)` and `remotePath(from:)`):
  - Absolute POSIX path `/tmp/report/index.html` → `windrex-preview://abs/tmp/report/index.html`
  - Relative path `reports/index.html` (or `./reports/index.html`) → `windrex-preview://rel/reports/index.html`
  - Home-relative path `~/reports/index.html` → `windrex-preview://home/reports/index.html`
  - Windows drive path `C:/dir/index.html` → `windrex-preview://win/C:/dir/index.html`
  - Because the root kind lives in the URL `host` (`abs`, `rel`, `home`, `win`), standard RFC 3986 relative resolution in WebKit handles `chart.png`, `./assets/a.css`, `../shared/logo.svg`, and (for `abs`) root-relative `/tmp/other/a.png` automatically without prefix collisions.
- **Root document served from memory**: The already-downloaded root file's bytes are served directly when WebKit requests `rootURL` (avoiding a duplicate download on initial load). Clicking Reload re-downloads the root file from the host if requested, or reloads the page.
- **On-demand remote sub-resources**: Any other `windrex-preview://` request resolves to a remote host path via `WebPreviewSupport.remotePath(from:)`, downloads it via `host.download(remotePath, block: block, session: sid, maxBytes: perAssetMaxBytes)`, reads the bytes into memory, deletes the temp download immediately, and replies with an `HTTPURLResponse` (`200` + MIME type from extension / `UTType`) or `404` on `no_file`.
- **Safe task lifecycle**: Every active `WKURLSchemeTask` is tracked by `ObjectIdentifier` on `@MainActor`. When `webView(_:stop:)` fires or the preview dismisses, the Swift `Task` is cancelled and its identifier is removed so late completions never invoke `didReceive`/`didFinish`/`didFailWithError` on a stopped task.

### Security

- **Ephemeral storage**: `WKWebViewConfiguration.websiteDataStore = .nonPersistent()` ensures zero persistent cookies, `localStorage`, IndexedDB, or cache leakage between previews.
- **Bounded remote fetches**: Sub-resource fetches are capped at `20 MiB` per asset and `64 MiB` total per preview session, with `FileLink.remote`, backslash, and NUL-byte rejections enforced before any `Host.download` call.
- **Relative path containment**: For `rel`, `home`, and `win` roots, paths that climb past the base with `..` are rejected rather than escaping unpredictably; for `abs`, paths are cleaned with `FileLink.clean` and still checked against `FileLink.remote`.
- **Strict navigation policy (`WKNavigationDelegate`)**:
  - `windrex-preview://` navigations are allowed in-place (enabling multi-page HTML reports).
  - `about:blank`, `data:`, and `blob:` stay inside the WebView (for inline frames and JS-generated blobs).
  - User-tapped `http://`, `https://`, and `mailto:` links (`navigationType == .linkActivated`, main frame) open externally via `UIApplication.shared.open(url)` and cancel in-WebView navigation.
  - Non-user main-frame redirects to external origins, `file://` URLs, and arbitrary custom URL schemes (`tel:`, `sms:`, etc.) are blocked.
  - `target="_blank"` / `window.open` (`WKUIDelegate.createWebViewWith`) opens safe `http`/`https` URLs externally and returns `nil`.

### UI and lifecycle

- Navigation bar shows the file name, a leading **Close** button (`xmark`), and trailing **Share** (`square.and.arrow.up`) and **More** menu (`Reload`, `Quick Look`) buttons, plus **Back / Forward** controls when navigation history exists and `allowsBackForwardNavigationGestures = true`.
- A thin top `UIProgressView` tracks `webView.estimatedProgress` and hides when loading finishes.
- Choosing **Quick Look** from the menu hands the downloaded file to `QLPreviewController` on demand (for raw inspection or system markup).
- Dismissing by button or swipe-down cancels all in-flight asset downloads, removes the temporary folder (`url.deletingLastPathComponent()`), and calls `closed()` once to restore terminal keyboard focus.

## Alternatives

- **Pre-download all assets into a temp directory and call `loadFileURL`**: Rejected because parsing HTML/CSS/JS statically misses dynamically loaded assets (e.g. `fetch("./data.json")`, JS-constructed `<img>` URLs, and multi-page relative links), and `file://` origin semantics differ from HTTP.
- **Inline `<script>`/`<img>` into a single `loadHTMLString`**: Rejected for the same dynamic-fetch limitation and because large binary assets bloat HTML strings.
- **Disable JavaScript in `WKWebView`**: Rejected because the primary motivation over QuickLook is viewing interactive HTML reports (ECharts, Plotly, Mermaid, D3, interactive dashboards). Ephemeral data store + strict navigation policy isolate untrusted HTML safely.

## Tests

- `ios/GoRexTests/WebPreviewTests.swift`:
  - Extension routing (`html`, `htm`, `HTML`, `svg`, `png`, `md`, `pdf`, extensionless).
  - MIME type mapping for HTML, SVG, JS/MJS, CSS, JSON, raster images, fonts, and unknown extensions.
  - `rootURL` and `remotePath` round-trips for absolute POSIX, relative, `./`, `~/`, Windows drive paths, spaces/CJK characters, RFC 3986 relative resolution (`chart.png`, `../shared/a.png`, root-relative `/tmp/b.png`), and security rejections (UNC `//host/share`, `/??/`, backslashes, NUL bytes, wrong scheme/host, `..` escaping `rel` root).
  - Navigation policy decisions for `windrex-preview://`, user-tapped vs programmatic `https://`, `mailto:`, `file://`, `tel:`, `javascript:`, and `about:blank`.
  - `RemotePreviewSchemeHandler` unit tests with a mock async fetcher: root HTML served from memory, relative sub-resource fetched and returned with proper MIME type, `no_file` mapped to HTTP 404, per-session byte budget enforcement, and safe no-op after `webView(_:stop:)`.
- Simulator build & test run via `xcodebuild test` (`GoRexTests`) and visual simulator verification of rendered HTML (with JS + relative image) and SVG.
