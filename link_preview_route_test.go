package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorex/internal/rex"
	"gorex/locales"
)

// TestLinkOpenMatrix checks every category of the DSK-011 rule matrix:
// HTTP(S) web/doc/image URLs, schemeless web links, other URL schemes,
// local & remote plain paths and OSC 8 file:// URIs, code/doc classification,
// asset-bundle detection, and Option+Cmd forceDefault bypass.
func TestLinkOpenMatrix(t *testing.T) {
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
		name         string
		pane         *Pane
		link         string
		forceDefault bool
		wantDest     linkDest
		wantURL      string
		wantLine     int
		wantCodeDoc  bool
		wantBundle   bool
	}{
		// HTTP(S) always goes to the default browser.
		{name: "https webpage local", pane: localPane, link: "https://example.com/overview", wantDest: linkDestBrowser, wantURL: "https://example.com/overview"},
		{name: "https online doc remote", pane: remotePane, link: "https://docs.example.com/guide.md", wantDest: linkDestBrowser, wantURL: "https://docs.example.com/guide.md"},
		{name: "https image url local", pane: localPane, link: "https://cdn.example.com/diagram.png", wantDest: linkDestBrowser, wantURL: "https://cdn.example.com/diagram.png"},
		{name: "http image url remote", pane: remotePane, link: "http://example.com/chart.webp", wantDest: linkDestBrowser, wantURL: "http://example.com/chart.webp"},
		{name: "schemeless web remote", pane: remotePane, link: "docs.example.com/guide.md", wantDest: linkDestBrowser, wantURL: "https://docs.example.com/guide.md"},
		{name: "schemeless web local missing", pane: localPane, link: "support.github.com/tickets", wantDest: linkDestBrowser, wantURL: "https://support.github.com/tickets"},
		// Local file wins over schemeless web address when the file exists locally.
		{name: "local file beats schemeless web", pane: localPane, link: "docs.example.com/guide.md", wantDest: linkDestExternal, wantCodeDoc: true, wantBundle: true},
		// Other external schemes.
		{name: "mailto link", pane: localPane, link: "mailto:alice@example.com", wantDest: linkDestExternal, wantURL: "mailto:alice@example.com"},
		// Images & HTML & PDFs & binaries -> system default (HTML bundles assets).
		{name: "local png", pane: localPane, link: "./shot.png", wantDest: linkDestExternal},
		{name: "remote webp", pane: remotePane, link: "out/fig.webp", wantDest: linkDestExternal},
		{name: "osc8 file svg", pane: localPane, link: "file:///tmp/diagram.svg", wantDest: linkDestExternal},
		{name: "remote html bundles", pane: remotePane, link: "reports/index.html", wantDest: linkDestExternal, wantBundle: true},
		{name: "local pdf", pane: localPane, link: "./report.pdf", wantDest: linkDestExternal},
		{name: "local folder", pane: localPane, link: "docs/", wantDest: linkDestExternal},
		{name: "local zip", pane: localPane, link: "archive.zip", wantDest: linkDestExternal},
		// Markdown & code/text -> eligible for FileOpener (+ Markdown bundles assets).
		{name: "local md", pane: localPane, link: "./README.md", wantDest: linkDestExternal, wantCodeDoc: true, wantBundle: true},
		{name: "remote osc8 md", pane: remotePane, link: "file://office-mac/srv/app/spec.markdown", wantDest: linkDestExternal, wantCodeDoc: true, wantBundle: true},
		{name: "local go with line col", pane: localPane, link: "src/main.go:42:7", wantDest: linkDestExternal, wantLine: 42, wantCodeDoc: true},
		{name: "remote log with line", pane: remotePane, link: "logs/build.log:108", wantDest: linkDestExternal, wantLine: 108, wantCodeDoc: true},
		{name: "extensionless Makefile", pane: localPane, link: "Makefile", wantDest: linkDestExternal, wantCodeDoc: true},
		{name: "option bypass", pane: localPane, link: "src/main.go:42", forceDefault: true, wantDest: linkDestExternal, wantLine: 42, wantCodeDoc: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLink(tc.pane, tc.link, tc.forceDefault)
			if got.dest != tc.wantDest {
				t.Errorf("dest = %v, want %v (plan=%+v)", got.dest, tc.wantDest, got)
			}
			if tc.wantURL != "" && got.url != tc.wantURL {
				t.Errorf("url = %q, want %q", got.url, tc.wantURL)
			}
			if tc.wantLine != 0 && got.line != tc.wantLine {
				t.Errorf("line = %d, want %d", got.line, tc.wantLine)
			}
			if got.rawPath != "" {
				if isCodeOrDocPath(got.rawPath) != tc.wantCodeDoc {
					t.Errorf("isCodeOrDocPath(%q) = %v, want %v", got.rawPath, isCodeOrDocPath(got.rawPath), tc.wantCodeDoc)
				}
				if needsAssetBundle(got.rawPath) != tc.wantBundle {
					t.Errorf("needsAssetBundle(%q) = %v, want %v", got.rawPath, needsAssetBundle(got.rawPath), tc.wantBundle)
				}
			}
			if tc.forceDefault && !got.forceDefault {
				t.Errorf("forceDefault = false, want true")
			}
		})
	}
}

// TestLinkOpenUnsafePaths verifies that Windows device, pipe, and redirector
// paths are refused before touching the filesystem (docs/lessons.md).
func TestLinkOpenUnsafePaths(t *testing.T) {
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
		a.err = ""
		if !a.openLinkWith(p, path, false) {
			t.Errorf("openLinkWith(%q) = false, want true (blocked error banner)", path)
		}
		if !strings.Contains(a.err, locales.PreviewUnsafePathTitle()) {
			t.Errorf("openLinkWith(%q) err = %q, want %q", path, a.err, locales.PreviewUnsafePathTitle())
		}
	}
	if len(opened) != 0 {
		t.Errorf("unsafe paths opened externally: %q", opened)
	}
}

// TestLinkOpenRemoteRelativePaths verifies resolveRemoteRelative and
// parseMarkdownAssetDest across POSIX absolute, ~/ home-relative, relative,
// Windows drive, Windows UNC, percent-encoded, fragment/query, and scheme inputs.
func TestLinkOpenRemoteRelativePaths(t *testing.T) {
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
