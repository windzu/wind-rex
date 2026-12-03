package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gorex/internal/rex"
	"gorex/locales"
)

// TestLinkPreviewMatrix checks every category of the DSK-011 rule matrix:
// HTTP(S) web/doc/image URLs, schemeless web links, other URL schemes,
// local & remote plain paths and OSC 8 file:// URIs, previewable vs external
// formats, and Option+Cmd bypass.
func TestLinkPreviewMatrix(t *testing.T) {
	dir := t.TempDir()
	localFile := filepath.Join(dir, "docs.example.com", "guide.md")
	if err := os.MkdirAll(filepath.Dir(localFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localFile, []byte("# local"), 0o600); err != nil {
		t.Fatal(err)
	}

	localPane := &Pane{info: rex.SessionInfo{Dir: dir}}
	remotePane := &Pane{info: rex.SessionInfo{Dir: "/srv/app"}, host: newHostConn(savedHost{ID: "h1", Name: "office-mac"})}

	cases := []struct {
		name          string
		pane          *Pane
		link          string
		forceExternal bool
		wantDest      linkDest
		wantKind      previewKind
		wantURL       string
		wantLine      int
	}{
		// HTTP(S) always goes to the default browser (web pages, docs, direct image URLs).
		{name: "https webpage local", pane: localPane, link: "https://example.com/overview", wantDest: linkDestBrowser, wantURL: "https://example.com/overview"},
		{name: "https online doc remote", pane: remotePane, link: "https://docs.example.com/guide.md", wantDest: linkDestBrowser, wantURL: "https://docs.example.com/guide.md"},
		{name: "https image url local", pane: localPane, link: "https://cdn.example.com/diagram.png", wantDest: linkDestBrowser, wantURL: "https://cdn.example.com/diagram.png"},
		{name: "http image url remote", pane: remotePane, link: "http://example.com/chart.webp", wantDest: linkDestBrowser, wantURL: "http://example.com/chart.webp"},
		{name: "schemeless web remote", pane: remotePane, link: "docs.example.com/guide.md", wantDest: linkDestBrowser, wantURL: "https://docs.example.com/guide.md"},
		{name: "schemeless web local missing", pane: localPane, link: "support.github.com/tickets", wantDest: linkDestBrowser, wantURL: "https://support.github.com/tickets"},
		// Local file wins over schemeless web address when the file exists locally.
		{name: "local file beats schemeless web", pane: localPane, link: "docs.example.com/guide.md", wantDest: linkDestPreview, wantKind: previewMarkdown},
		// Other external schemes.
		{name: "mailto link", pane: localPane, link: "mailto:alice@example.com", wantDest: linkDestExternal, wantURL: "mailto:alice@example.com"},
		// Images: plain & OSC 8 file://.
		{name: "local png", pane: localPane, link: "./shot.png", wantDest: linkDestPreview, wantKind: previewImage},
		{name: "local jpeg uppercase", pane: localPane, link: "PHOTO.JPG", wantDest: linkDestPreview, wantKind: previewImage},
		{name: "remote webp", pane: remotePane, link: "out/fig.webp", wantDest: linkDestPreview, wantKind: previewImage},
		{name: "osc8 file svg", pane: localPane, link: "file:///tmp/diagram.svg", wantDest: linkDestPreview, wantKind: previewImage},
		{name: "local png bypass", pane: localPane, link: "./shot.png", forceExternal: true, wantDest: linkDestExternal, wantKind: previewImage},
		// Markdown: plain & OSC 8 file://.
		{name: "local md", pane: localPane, link: "./README.md", wantDest: linkDestPreview, wantKind: previewMarkdown},
		{name: "remote osc8 md", pane: remotePane, link: "file://office-mac/srv/app/spec.markdown", wantDest: linkDestPreview, wantKind: previewMarkdown},
		{name: "local md bypass", pane: localPane, link: "./README.md", forceExternal: true, wantDest: linkDestExternal, wantKind: previewMarkdown},
		// Text / code / config / logs with :line:col.
		{name: "local go with line col", pane: localPane, link: "src/main.go:42:7", wantDest: linkDestPreview, wantKind: previewText, wantLine: 42},
		{name: "local json", pane: localPane, link: "config.json", wantDest: linkDestPreview, wantKind: previewText},
		{name: "remote log", pane: remotePane, link: "logs/build.log:108", wantDest: linkDestPreview, wantKind: previewText, wantLine: 108},
		{name: "extensionless Makefile", pane: localPane, link: "Makefile", wantDest: linkDestPreview, wantKind: previewText},
		// PDFs, folders, and unsupported binaries -> external default app.
		{name: "local pdf", pane: localPane, link: "./report.pdf", wantDest: linkDestExternal, wantKind: previewNone},
		{name: "osc8 remote pdf", pane: remotePane, link: "file://office-mac/srv/app/report.pdf", wantDest: linkDestExternal, wantKind: previewNone},
		{name: "local folder", pane: localPane, link: "docs/", wantDest: linkDestExternal, wantKind: previewNone},
		{name: "local zip", pane: localPane, link: "archive.zip", wantDest: linkDestExternal, wantKind: previewNone},
		{name: "remote docx", pane: remotePane, link: "proposal.docx", wantDest: linkDestExternal, wantKind: previewNone},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLink(tc.pane, tc.link, tc.forceExternal)
			if got.dest != tc.wantDest {
				t.Errorf("dest = %v, want %v (plan=%+v)", got.dest, tc.wantDest, got)
			}
			if got.previewKind != tc.wantKind {
				t.Errorf("previewKind = %v, want %v", got.previewKind, tc.wantKind)
			}
			if tc.wantURL != "" && got.url != tc.wantURL {
				t.Errorf("url = %q, want %q", got.url, tc.wantURL)
			}
			if tc.wantLine != 0 && got.line != tc.wantLine {
				t.Errorf("line = %d, want %d", got.line, tc.wantLine)
			}
		})
	}
}

// TestLinkPreviewUnsafePaths verifies that Windows device, pipe, and redirector
// paths are refused before touching the filesystem (docs/lessons.md).
func TestLinkPreviewUnsafePaths(t *testing.T) {
	bad := []string{
		`\\.\pipe\rex`,
		`\\?\C:\secret.txt`,
		`//./pipe/rex`,
		`//?/C:/secret.txt`,
		`\??\C:\secret.txt`,
		`\\;LanmanRedirector\host\share\a.txt`,
		`//;LanmanRedirector/host/share/a.txt`,
	}
	var opened []string
	a := &App{openURLHook: func(u string) { opened = append(opened, u) }}
	p := &Pane{info: rex.SessionInfo{Dir: t.TempDir()}}
	for _, path := range bad {
		if !isUnsafeLocalPath(path) {
			t.Errorf("isUnsafeLocalPath(%q) = false, want true", path)
		}
		a.preview = nil
		if !a.openLinkWith(p, path, false) {
			t.Errorf("openLinkWith(%q) = false, want true (blocked error state)", path)
		}
		if a.preview == nil || a.preview.state != previewError || a.preview.title != locales.PreviewUnsafePathTitle() {
			t.Errorf("openLinkWith(%q) preview = %+v, want blocked error state", path, a.preview)
		}
	}
	if len(opened) != 0 {
		t.Errorf("unsafe paths opened externally: %q", opened)
	}
}

// TestLinkPreviewMarkdownLinks checks that links clicked inside a Markdown Side
// Preview ignore unsafe non-HTTP schemes (javascript:, data:, file:) without
// clobbering the active preview, open safe HTTP(S) links externally, and resolve
// relative links on remote previews against the remote directory (never leaking
// the local ~/Downloads path).
func TestLinkPreviewMarkdownLinks(t *testing.T) {
	// 1. Unsafe schemes are ignored without replacing the active preview.
	dir := t.TempDir()
	mdPath := filepath.Join(dir, "doc.md")
	otherPath := filepath.Join(dir, "other.md")
	if err := os.WriteFile(mdPath, []byte("# Doc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherPath, []byte("# Other"), 0o600); err != nil {
		t.Fatal(err)
	}
	var opened []string
	a := &App{openURLHook: func(u string) { opened = append(opened, u) }}
	localPane := &Pane{info: rex.SessionInfo{Dir: dir}}
	a.openLocalPreview(localPane, mdPath, previewMarkdown, 0)
	orig := a.preview
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,<h1>x</h1>", "file:///etc/passwd", "#heading"} {
		a.openPreviewMarkdownLink(orig, bad)
		if a.preview != orig {
			t.Fatalf("unsafe/anchor link %q replaced active preview: %+v", bad, a.preview)
		}
	}
	if len(opened) != 0 {
		t.Fatalf("unsafe links opened externally: %q", opened)
	}
	// Safe HTTP(S) link opens externally without closing the preview.
	a.openPreviewMarkdownLink(orig, "https://example.com/docs")
	if !slices.Equal(opened, []string{"https://example.com/docs"}) || a.preview != orig {
		t.Fatalf("https link: opened=%q previewSame=%v", opened, a.preview == orig)
	}
	// Local relative link with #anchor resolves against local directory.
	a.openPreviewMarkdownLink(orig, "other.md#section")
	if a.preview == orig || a.preview == nil || a.preview.localPath != otherPath {
		t.Fatalf("local relative link preview = %+v, want %q", a.preview, otherPath)
	}

	// 2. Remote relative link resolves against pv.displayPath (never pv.localPath).
	if got := resolveRemoteRelative("/srv/app/docs/spec.md", "../README.md"); got != "/srv/app/README.md" {
		t.Errorf("resolveRemoteRelative POSIX parent = %q, want /srv/app/README.md", got)
	}
	if got := resolveRemoteRelative("/srv/app/docs/spec.md", "notes.md"); got != "/srv/app/docs/notes.md" {
		t.Errorf("resolveRemoteRelative POSIX sibling = %q, want /srv/app/docs/notes.md", got)
	}
	if got := resolveRemoteRelative(`C:\repo\docs\spec.md`, "notes.md"); got != `C:\repo\docs\notes.md` {
		t.Errorf("resolveRemoteRelative Windows sibling = %q, want C:\\repo\\docs\\notes.md", got)
	}

	// End-to-end remote Markdown preview: clicking a relative link requests the
	// remote sibling path and never leaks the local Downloads directory.
	app2, tt := newTestApp(t)
	there := testDir(t)
	t.Cleanup(func() { os.RemoveAll(there) })
	docsSub := filepath.Join(there, "docs")
	if err := os.MkdirAll(docsSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsSub, "index.md"), []byte("# Index\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsSub, "child.md"), []byte("# Child\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, rp := remotePane(t, app2, tt, there)
	downloads := downloadsHere(t)

	x := clicked(t, app2, tt, rp, "docs/index.md")
	if !x.ok || app2.preview == nil || app2.preview.state != previewReady {
		t.Fatalf("index.md remote preview failed: x=%+v pv=%+v", x, app2.preview)
	}
	if app2.preview.md.LoadImage != nil {
		t.Error("remote Markdown preview set local FileImages on ~/Downloads")
	}
	app2.openPreviewMarkdownLink(app2.preview, "child.md#top")
	last := listOf(rp)[len(listOf(rp))-1]
	waitFor(t, tt, "remote child.md download", func() bool { return last.ok || last.err != "" })
	if !last.ok {
		t.Fatalf("remote child.md download failed: %+v", last)
	}
	if strings.Contains(last.from, downloads) {
		t.Fatalf("remote relative link leaked local downloads path %q in %q", downloads, last.from)
	}
	if app2.preview == nil || app2.preview.state != previewReady || !strings.Contains(app2.preview.text, "# Child") {
		t.Fatalf("remote child.md preview = %+v", app2.preview)
	}
}

// TestLinkPreviewRemoteRelativePaths verifies resolveRemoteRelative and
// parseMarkdownAssetDest across POSIX absolute, ~/ home-relative, relative,
// Windows drive, Windows UNC, percent-encoded, fragment/query, and scheme inputs.
func TestLinkPreviewRemoteRelativePaths(t *testing.T) {
	relCases := []struct {
		display string
		dest    string
		want    string
	}{
		{"/srv/app/docs/report.md", "./assets/chart.png", "/srv/app/docs/assets/chart.png"},
		{"/srv/app/docs/report.md", "../README.md", "/srv/app/README.md"},
		{"/srv/work/../project/docs/report.md", "./assets/chart.png", "/srv/project/docs/assets/chart.png"},
		{"~/docs/report.md", "./assets/chart.png", "~/docs/assets/chart.png"},
		{"~/docs/report.md", "../README.md", "~/README.md"},
		{"~/report.md", "./assets/chart.png", "~/assets/chart.png"},
		{"docs/report.md", "./assets/chart.png", "docs/assets/chart.png"},
		{"report.md", "./assets/chart.png", "assets/chart.png"},
		{`C:\repo\docs\report.md`, "./assets/chart.png", `C:\repo\docs\assets\chart.png`},
		{`C:\repo\docs\report.md`, "../README.md", `C:\repo\README.md`},
		{`\\fileserver\share\docs\report.md`, "./assets/chart.png", `\\fileserver\share\docs\assets\chart.png`},
		{"/srv/app/docs/report.md", "/abs/pic.png", "/abs/pic.png"},
		{"/srv/app/docs/report.md", "~/pic.png", "~/pic.png"},
	}
	for _, tc := range relCases {
		if got := resolveRemoteRelative(tc.display, tc.dest); got != tc.want {
			t.Errorf("resolveRemoteRelative(%q, %q) = %q, want %q", tc.display, tc.dest, got, tc.want)
		}
	}

	destCases := []struct {
		raw       string
		wantKind  mdDestKind
		wantClean string
	}{
		{"", mdDestIgnore, ""},
		{"#heading", mdDestIgnore, ""},
		{"https://example.com/chart.png", mdDestExternal, "https://example.com/chart.png"},
		{"http://example.com/doc", mdDestExternal, "http://example.com/doc"},
		{"mailto:alice@example.com", mdDestExternal, "mailto:alice@example.com"},
		{"javascript:alert(1)", mdDestUnsupported, ""},
		{"data:image/png;base64,AA==", mdDestUnsupported, ""},
		{"file:///etc/passwd", mdDestUnsupported, ""},
		{"./assets/my%20chart.png?v=1#top", mdDestFile, "./assets/my chart.png"},
		{"./sibling.md#section-2", mdDestFile, "./sibling.md"},
		{`C:\repo\chart.png`, mdDestFile, `C:\repo\chart.png`},
	}
	for _, tc := range destCases {
		gotKind, gotClean := parseMarkdownAssetDest(tc.raw)
		if gotKind != tc.wantKind || gotClean != tc.wantClean {
			t.Errorf("parseMarkdownAssetDest(%q) = (%v, %q), want (%v, %q)", tc.raw, gotKind, gotClean, tc.wantKind, tc.wantClean)
		}
	}
}
