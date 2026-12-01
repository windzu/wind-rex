package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"gorex/internal/rex"
	"gorex/locales"
)

func testPNGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 46, G: 111, B: 208, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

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

func TestLinkPreviewFitImageSize(t *testing.T) {
	w, h := fitImageSize(1600, 800, 400, 400)
	if w != 400 || h != 200 {
		t.Errorf("wide fit = (%v, %v), want (400, 200)", w, h)
	}
	w, h = fitImageSize(400, 1200, 400, 300)
	if w != 100 || h != 300 {
		t.Errorf("tall fit = (%v, %v), want (100, 300)", w, h)
	}
	w, h = fitImageSize(120, 80, 400, 400)
	if w != 120 || h != 80 {
		t.Errorf("small image enlarged to (%v, %v), want (120, 80)", w, h)
	}
}

// TestLinkPreviewLocalFlow exercises local link opening across images,
// Markdown, plain text, OSC 8 file:// links, PDFs, binaries, folders,
// oversized/binary/corrupt/empty/missing files, and Option+Cmd bypass.
func TestLinkPreviewLocalFlow(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "diagram.png")
	mdPath := filepath.Join(dir, "my report.md")
	txtPath := filepath.Join(dir, "app.go")
	emptyPath := filepath.Join(dir, "empty.txt")
	bigPath := filepath.Join(dir, "huge.log")
	binPath := filepath.Join(dir, "fake.log")
	badPNGPath := filepath.Join(dir, "broken.png")
	pdfPath := filepath.Join(dir, "spec.pdf")
	zipPath := filepath.Join(dir, "bundle.zip")
	subDir := filepath.Join(dir, "docs")

	if err := os.WriteFile(pngPath, testPNGBytes(t, 64, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mdPath, []byte("# Title\n\nHello preview.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtPath, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bigPath, bytes.Repeat([]byte("a"), previewMaxTextBytes+64), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badPNGPath, []byte("not a png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zipPath, []byte("PK\x03\x04"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	var opened []string
	a := &App{openURLHook: func(u string) { opened = append(opened, u) }}
	p := &Pane{info: rex.SessionInfo{Dir: dir}}

	// 1. HTTP(S) image URL goes to browser, never Side Preview.
	if !a.openLinkWith(p, "https://example.com/chart.png", false) {
		t.Fatal("https image url not taken")
	}
	if a.preview != nil || !slices.Equal(opened, []string{"https://example.com/chart.png"}) {
		t.Fatalf("https image url: preview=%v opened=%q", a.preview != nil, opened)
	}

	// 2. Local PNG opens in Side Preview with decoded image.
	if !a.openLinkWith(p, "diagram.png", false) {
		t.Fatal("diagram.png not taken")
	}
	if a.preview == nil || a.preview.state != previewReady || a.preview.kind != previewImage || a.preview.image == nil || a.preview.imgW != 64 || a.preview.imgH != 32 {
		t.Fatalf("diagram.png preview = %+v", a.preview)
	}

	// 3. OSC 8 file:// Markdown with space in name opens in Side Preview.
	mdURL := fileURL(mdPath)
	if !a.openLinkWith(p, mdURL, false) {
		t.Fatal("osc8 md not taken")
	}
	if a.preview == nil || a.preview.state != previewReady || a.preview.kind != previewMarkdown || !strings.Contains(a.preview.text, "Hello preview.") {
		t.Fatalf("osc8 md preview = %+v", a.preview)
	}

	// 4. Plain text/code with :line:col opens in Side Preview with line badge.
	if !a.openLinkWith(p, "app.go:2:5", false) {
		t.Fatal("app.go:2:5 not taken")
	}
	if a.preview == nil || a.preview.state != previewReady || a.preview.kind != previewText || a.preview.line != 2 {
		t.Fatalf("app.go preview = %+v", a.preview)
	}

	// 5. Empty file shows ready empty state with localPath for external handoff.
	if !a.openLinkWith(p, "empty.txt", false) {
		t.Fatal("empty.txt not taken")
	}
	if a.preview == nil || a.preview.state != previewReady || !a.preview.empty || a.preview.localPath != emptyPath {
		t.Fatalf("empty.txt preview = %+v", a.preview)
	}

	// 6. Oversized file shows fallback state offering Open in Default App.
	if !a.openLinkWith(p, "huge.log", false) {
		t.Fatal("huge.log not taken")
	}
	if a.preview == nil || a.preview.state != previewFallback || a.preview.title != locales.PreviewTooLargeTitle() || a.preview.localPath != bigPath {
		t.Fatalf("huge.log preview = %+v", a.preview)
	}

	// 7. Binary file with text extension shows fallback state offering Open in Default App.
	if !a.openLinkWith(p, "fake.log", false) {
		t.Fatal("fake.log not taken")
	}
	if a.preview == nil || a.preview.state != previewFallback || a.preview.title != locales.PreviewBinaryTitle() || a.preview.localPath != binPath {
		t.Fatalf("fake.log preview = %+v", a.preview)
	}

	// 8. Corrupt image shows fallback state offering Open in Default App.
	if !a.openLinkWith(p, "broken.png", false) {
		t.Fatal("broken.png not taken")
	}
	if a.preview == nil || a.preview.state != previewFallback || a.preview.title != locales.PreviewImageFailedTitle() || a.preview.localPath != badPNGPath {
		t.Fatalf("broken.png preview = %+v", a.preview)
	}

	// 9. Missing file (plain and OSC 8 file://) shows error state without external open.
	missingURL := fileURL(filepath.Join(dir, "nope.md"))
	for _, link := range []string{"nope.md", missingURL} {
		if !a.openLinkWith(p, link, false) {
			t.Fatalf("%s not taken", link)
		}
		if a.preview == nil || a.preview.state != previewError || a.preview.title != locales.PreviewNotFoundTitle() || a.preview.localPath != "" {
			t.Fatalf("%s preview = %+v", link, a.preview)
		}
	}

	// 10. PDF, unsupported binary, and directory open directly in system default app.
	a.preview = nil
	opened = nil
	pdfURL := fileURL(pdfPath)
	for _, link := range []string{"spec.pdf", pdfURL, "bundle.zip", "docs/"} {
		if !a.openLinkWith(p, link, false) {
			t.Fatalf("%s not taken", link)
		}
		if a.preview != nil {
			t.Fatalf("%s unexpectedly opened Side Preview", link)
		}
	}
	wantExternal := []string{fileURL(pdfPath), fileURL(pdfPath), fileURL(zipPath), fileURL(subDir)}
	if !slices.Equal(opened, wantExternal) {
		t.Fatalf("external opens = %q, want %q", opened, wantExternal)
	}

	// 11. Option+Cmd bypass opens previewable Markdown and PNG directly in default app.
	opened = nil
	if !a.openLinkWith(p, "diagram.png", true) || !a.openLinkWith(p, mdURL, true) {
		t.Fatal("bypass click not taken")
	}
	if a.preview != nil || !slices.Equal(opened, []string{fileURL(pngPath), fileURL(mdPath)}) {
		t.Fatalf("bypass: preview=%v opened=%q", a.preview != nil, opened)
	}
}

// TestLinkPreviewUIAndFocusRestoration drives Side Preview end-to-end in
// headless ui.NewTester: opens a Markdown preview and an image preview,
// clicks "Open in Default App", closes via Esc and via the × button, and
// verifies keyboard focus returns cleanly to the originating terminal pane.
func TestLinkPreviewUIAndFocusRestoration(t *testing.T) {
	a, tt := newTestApp(t)
	p := a.tab().Focus
	waitFor(t, tt, "the shell", func() bool { return p.term != nil && strings.Contains(p.term.Text(), testShell.prompt) })

	dir := t.TempDir()
	mdPath := filepath.Join(dir, "notes.md")
	pngPath := filepath.Join(dir, "chart.png")
	if err := os.WriteFile(mdPath, []byte("# Design Summary\n\nAll links follow one matrix.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngPath, testPNGBytes(t, 120, 60), 0o600); err != nil {
		t.Fatal(err)
	}

	// Open Markdown file in Side Preview.
	if !a.openLink(p, mdPath) {
		t.Fatal("mdPath not taken")
	}
	tt.Frame()
	if a.preview == nil || a.preview.originPane != p {
		t.Fatalf("preview did not open for origin pane: %+v", a.preview)
	}
	for _, want := range []string{"notes.md", "Open in Default App", "Design Summary"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in Side Preview; texts %q", want, tt.Texts())
		}
	}

	// Click "Open in Default App" -> hands off to system default app.
	if err := tt.Click("Open in Default App"); err != nil {
		t.Fatalf("click Open in Default App: %v", err)
	}
	tt.Frame()
	if !slices.Contains(tt.OpenedURLs(), fileURL(mdPath)) {
		t.Fatalf("Open in Default App did not open %q; opened %q", fileURL(mdPath), tt.OpenedURLs())
	}

	// Press Esc -> closes Side Preview and restores focus to the terminal pane.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.preview != nil {
		t.Fatal("Esc did not close Side Preview")
	}
	if a.tab().Focus != p {
		t.Fatal("tab focus did not stay on origin pane after Esc")
	}
	// Verify keyboard input reaches the restored terminal pane immediately.
	tt.Type("echo preview_esc_ok")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "terminal input after Esc", func() bool {
		return strings.Contains(p.term.Text(), "preview_esc_ok")
	})

	// Open PNG image in Side Preview, render in dark & light themes, then close with × button.
	if !a.openLink(p, pngPath) {
		t.Fatal("pngPath not taken")
	}
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("chart.png") || !tt.HasText("120 × 60") {
		t.Fatalf("image preview missing metadata; texts %q", tt.Texts())
	}
	tt.SetDark(false)
	tt.Frame()

	if err := tt.Click("Close Preview"); err != nil {
		t.Fatalf("click Close Preview: %v", err)
	}
	tt.Frame()
	if a.preview != nil {
		t.Fatal("Close Preview button did not close Side Preview")
	}
	// Verify keyboard input reaches the restored terminal pane after × button close.
	tt.Type("echo preview_btn_ok")
	tt.Key(0, ui.KeyEnter)
	waitFor(t, tt, "terminal input after Close button", func() bool {
		return strings.Contains(p.term.Text(), "preview_btn_ok")
	})

	// Hold Option+Cmd -> bypasses Side Preview and opens directly externally.
	before := len(tt.OpenedURLs())
	tt.HoldModifiers(ui.Cmd | ui.Alt)
	tt.Frame()
	if !a.openLink(p, pngPath) {
		t.Fatal("Option+Cmd click not taken")
	}
	tt.HoldModifiers(0)
	tt.Frame()
	if a.preview != nil {
		t.Fatal("Option+Cmd click opened Side Preview instead of external app")
	}
	if got := tt.OpenedURLs()[before:]; !slices.Equal(got, []string{fileURL(pngPath)}) {
		t.Fatalf("Option+Cmd opened %q, want [%q]", got, fileURL(pngPath))
	}
}

// TestLinkPreviewRemoteFlowAndErrors verifies remote previewable files download,
// receive macOS quarantine, render inside Side Preview with the remote host
// badge, and hand off via Open in Default App; non-previewable PDFs open
// externally; and closing during a download prevents stale reopening.
func TestLinkPreviewRemoteFlowAndErrors(t *testing.T) {
	a, tt := newTestApp(t)
	there := testDir(t)
	t.Cleanup(func() { os.RemoveAll(there) })
	if err := os.WriteFile(filepath.Join(there, "summary.md"), []byte("# Remote Report\n\nDownloaded cleanly.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(there, "spec.pdf"), []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, proxy, p := remotePane(t, a, tt, there)
	downloads := downloadsHere(t)

	// 1. Remote Markdown downloads into Downloads, quarantines, and opens Side Preview.
	x := clicked(t, a, tt, p, "summary.md")
	if !x.ok {
		t.Fatalf("remote summary.md download failed: %+v", x)
	}
	gotPath := filepath.Join(downloads, "summary.md")
	if !quarantined(t, gotPath) {
		t.Errorf("%s not quarantined", gotPath)
	}
	tt.Frame()
	if a.preview == nil || a.preview.state != previewReady || a.preview.hostLabel != "office-mac" || a.preview.localPath != gotPath {
		t.Fatalf("remote preview = %+v", a.preview)
	}
	for _, want := range []string{"summary.md", "office-mac", "Remote Report"} {
		if !tt.HasText(want) {
			t.Fatalf("remote Side Preview missing %q; texts %q", want, tt.Texts())
		}
	}
	if len(tt.OpenedURLs()) != 0 {
		t.Fatalf("remote previewable file opened externally too early: %q", tt.OpenedURLs())
	}
	if err := tt.Click("Open in Default App"); err != nil {
		t.Fatalf("click Open in Default App: %v", err)
	}
	tt.Frame()
	if !slices.Equal(tt.OpenedURLs(), []string{fileURL(gotPath)}) {
		t.Fatalf("remote Open in Default App opened %q, want [%q]", tt.OpenedURLs(), fileURL(gotPath))
	}
	a.closePreview()
	tt.Frame()

	// 2. Remote PDF downloads, quarantines, and opens directly in default app.
	x = clicked(t, a, tt, p, "spec.pdf")
	if !x.ok {
		t.Fatalf("remote spec.pdf failed: %+v", x)
	}
	pdfGot := filepath.Join(downloads, "spec.pdf")
	if !quarantined(t, pdfGot) {
		t.Errorf("%s not quarantined", pdfGot)
	}
	if a.preview != nil || !slices.Contains(tt.OpenedURLs(), fileURL(pdfGot)) {
		t.Fatalf("remote pdf: preview=%v opened=%q", a.preview != nil, tt.OpenedURLs())
	}

	// 3. Remote missing file shows error state in Side Preview.
	x = clicked(t, a, tt, p, "missing.md")
	if x.err == "" {
		t.Fatalf("remote missing.md succeeded unexpectedly: %+v", x)
	}
	tt.Frame()
	if a.preview == nil || a.preview.state != previewError || a.preview.title != locales.PreviewRemoteFailedTitle() {
		t.Fatalf("remote missing preview = %+v", a.preview)
	}
	a.closePreview()

	// 4. Closing Side Preview while a remote download is in flight does not reopen it when done.
	gate := make(chan struct{})
	proxy.mu.Lock()
	proxy.gate = gate
	proxy.mu.Unlock()
	if !a.openLink(p, "summary.md") {
		t.Fatal("summary.md second click not taken")
	}
	if a.preview == nil || a.preview.state != previewLoading {
		t.Fatalf("expected loading Side Preview, got %+v", a.preview)
	}
	a.closePreview()
	close(gate)
	last := listOf(p)[len(listOf(p))-1]
	waitFor(t, tt, "second summary.md download", func() bool { return last.ok || last.err != "" })
	tt.Frame()
	if a.preview != nil {
		t.Fatalf("closed preview reopened after download finished: %+v", a.preview)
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

func mdImageEntryState(pv *linkPreview, dest string) (state previewImageState, ok bool, w, h float32, errText, errIcon string) {
	v, loaded := pv.mdImages.Load(dest)
	if !loaded {
		return 0, false, 0, 0, "", ""
	}
	e := v.(*previewImageEntry)
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state, true, e.w, e.h, e.errText, e.errIcon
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

// TestLinkPreviewRemoteMarkdownAssets verifies issue #70 end to end against a
// real remote rex server: opening docs/report.md from another working directory
// renders embedded images via GetFile (without writing them into ~/Downloads),
// opens relative image and sibling Markdown links against the document's own
// directory even after the terminal cwd changes, shows inline errors for missing
// images while keeping body text readable, and sends HTTP(S) links to the browser.
func TestLinkPreviewRemoteMarkdownAssets(t *testing.T) {
	a, tt := newTestApp(t)
	root := testDir(t)
	t.Cleanup(func() { os.RemoveAll(root) })

	docsDir := filepath.Join(root, "project", "docs")
	assetsDir := filepath.Join(docsDir, "assets")
	otherDir := filepath.Join(root, "other")
	otherDir2 := filepath.Join(root, "other2")
	for _, d := range []string{assetsDir, otherDir, otherDir2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "chart.png"), testPNGBytes(t, 64, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "sibling.md"), []byte("# Sibling Doc\n\nResolved from document dir.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reportMD := strings.Join([]string{
		"# Remote Report",
		"",
		"![结果图](./assets/chart.png)",
		"",
		"[查看原图](./assets/chart.png)",
		"",
		"[相邻文档](./sibling.md)",
		"",
		"![缺失图](./assets/missing.png)",
		"",
		"![外链图](https://example.com/online.png)",
		"",
		"[官网文档](https://example.com/docs)",
		"",
		"Report body remains readable.",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(docsDir, "report.md"), []byte(reportMD), 0o644); err != nil {
		t.Fatal(err)
	}

	// Open report.md from a DIFFERENT working directory (otherDir).
	_, _, rp := remotePane(t, a, tt, otherDir)
	downloads := downloadsHere(t)

	x := clicked(t, a, tt, rp, "../project/docs/report.md")
	if !x.ok || a.preview == nil || a.preview.state != previewReady || a.preview.kind != previewMarkdown {
		t.Fatalf("remote report.md preview failed: x=%+v pv=%+v", x, a.preview)
	}
	pv := a.preview
	tt.Frame()

	// 1. Embedded chart.png loads asynchronously via GetFile and renders at 64x32.
	waitFor(t, tt, "remote embedded chart.png", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pv, "./assets/chart.png")
		return ok && st != previewImageLoading
	})
	st, _, w, h, errText, _ := mdImageEntryState(pv, "./assets/chart.png")
	if st != previewImageReady || w != 64 || h != 32 {
		t.Fatalf("embedded chart.png = state %v (%vx%v) err=%q, want ready 64x32", st, w, h, errText)
	}
	// Embedded images stay in memory and do not pollute ~/Downloads.
	if _, err := os.Stat(filepath.Join(downloads, "chart.png")); !os.IsNotExist(err) {
		t.Fatalf("embedded remote image unexpectedly written to Downloads: err=%v", err)
	}

	// 2. Missing embedded image reports a clear inline error while body stays readable.
	waitFor(t, tt, "remote missing image error", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pv, "./assets/missing.png")
		return ok && st != previewImageLoading
	})
	st, _, _, _, errText, _ = mdImageEntryState(pv, "./assets/missing.png")
	if st != previewImageError || errText != locales.PreviewNotFoundTitle() {
		t.Fatalf("missing embedded image = state %v err=%q, want error %q", st, errText, locales.PreviewNotFoundTitle())
	}
	tt.Frame()
	if _, ok := tt.Find("结果图"); !ok {
		t.Fatalf("embedded image label 结果图 not rendered; texts %q", tt.Texts())
	}
	for _, want := range []string{"缺失图", locales.PreviewNotFoundTitle(), "Report body remains readable."} {
		if !tt.HasText(want) {
			t.Fatalf("Markdown preview missing %q; texts %q", want, tt.Texts())
		}
	}

	// 3. HTTP(S) embedded image notice & HTTP(S) link both open in system browser.
	if err := tt.Click("外链图"); err != nil {
		t.Fatalf("click external image card: %v", err)
	}
	tt.Frame()
	a.openPreviewMarkdownLink(pv, "https://example.com/docs")
	tt.Frame()
	if !slices.Contains(tt.OpenedURLs(), "https://example.com/online.png") ||
		!slices.Contains(tt.OpenedURLs(), "https://example.com/docs") {
		t.Fatalf("HTTP(S) links opened %q, want online.png and docs", tt.OpenedURLs())
	}
	if a.preview != pv {
		t.Fatalf("HTTP(S) links replaced active preview")
	}

	// 4. Even after the terminal cwd changes, relative [查看原图] resolves against
	// report.md's directory and opens remote image preview.
	rp.info.Dir = otherDir2
	a.openPreviewMarkdownLink(pv, "./assets/chart.png")
	last := listOf(rp)[len(listOf(rp))-1]
	waitFor(t, tt, "remote chart.png preview download", func() bool { return last.ok || last.err != "" })
	tt.Frame()
	if !last.ok {
		t.Fatalf("remote chart.png link download failed: %+v", last)
	}
	if a.preview == nil || a.preview.state != previewReady || a.preview.kind != previewImage || a.preview.imgW != 64 || a.preview.imgH != 32 {
		t.Fatalf("clicked 查看原图 preview = %+v, want ready 64x32 image", a.preview)
	}
	if !quarantined(t, a.preview.localPath) {
		t.Errorf("downloaded chart.png %q not quarantined", a.preview.localPath)
	}

	// 5. Reopen report.md from otherDir2 using an absolute remote path and follow
	// [相邻文档](./sibling.md) to verify sibling doc resolution.
	x = clicked(t, a, tt, rp, filepath.Join(docsDir, "report.md"))
	if !x.ok || a.preview == nil || a.preview.state != previewReady {
		t.Fatalf("reopen report.md failed: x=%+v pv=%+v", x, a.preview)
	}
	a.openPreviewMarkdownLink(a.preview, "./sibling.md")
	last = listOf(rp)[len(listOf(rp))-1]
	waitFor(t, tt, "remote sibling.md download", func() bool { return last.ok || last.err != "" })
	tt.Frame()
	if !last.ok || a.preview == nil || a.preview.state != previewReady || !strings.Contains(a.preview.text, "Sibling Doc") {
		t.Fatalf("remote sibling.md preview = %+v (transfer %+v)", a.preview, last)
	}
}

// TestLinkPreviewRemoteMarkdownOfflineAndErrors verifies offline, corrupt-image,
// folder-as-image, and preview-close cancellation behavior for remote Markdown
// embedded images while keeping the document body readable.
func TestLinkPreviewRemoteMarkdownOfflineAndErrors(t *testing.T) {
	a, tt := newTestApp(t)
	root := testDir(t)
	t.Cleanup(func() { os.RemoveAll(root) })

	docsDir := filepath.Join(root, "docs")
	assetsDir := filepath.Join(docsDir, "assets")
	if err := os.MkdirAll(filepath.Join(assetsDir, "folder.png"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assetsDir, "corrupt.png"), []byte("not a valid png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "errors.md"), []byte(strings.Join([]string{
		"# Error Cases",
		"",
		"![坏图](./assets/corrupt.png)",
		"",
		"![目录图](./assets/folder.png)",
		"",
		"Still readable after image errors.",
		"",
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "offline.md"), []byte("# Offline Doc\n\n![离线图](./assets/chart.png)\n\nBody stays readable offline.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, rp := remotePane(t, a, tt, root)
	_ = downloadsHere(t)

	// 1. Corrupt image and folder-as-image show inline errors without blocking text.
	x := clicked(t, a, tt, rp, "docs/errors.md")
	if !x.ok || a.preview == nil || a.preview.state != previewReady {
		t.Fatalf("errors.md download failed: x=%+v pv=%+v", x, a.preview)
	}
	pv := a.preview
	tt.Frame()
	waitFor(t, tt, "corrupt image error", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pv, "./assets/corrupt.png")
		return ok && st != previewImageLoading
	})
	waitFor(t, tt, "folder image error", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pv, "./assets/folder.png")
		return ok && st != previewImageLoading
	})
	stCorrupt, _, _, _, errCorrupt, _ := mdImageEntryState(pv, "./assets/corrupt.png")
	if stCorrupt != previewImageError || !strings.Contains(errCorrupt, locales.PreviewImageFailedTitle()) {
		t.Fatalf("corrupt image = state %v err=%q", stCorrupt, errCorrupt)
	}
	stFolder, _, _, _, errFolder, _ := mdImageEntryState(pv, "./assets/folder.png")
	if stFolder != previewImageError || errFolder != locales.PaneDownloadFolder() {
		t.Fatalf("folder image = state %v err=%q, want %q", stFolder, errFolder, locales.PaneDownloadFolder())
	}
	tt.Frame()
	if !tt.HasText("Still readable after image errors.") {
		t.Fatalf("body text hidden after image errors; texts %q", tt.Texts())
	}

	// Closing preview cancels its background fetch context.
	prevCtx := pv.ctx
	a.closePreview()
	if prevCtx.Err() == nil {
		t.Error("closePreview did not cancel Markdown preview context")
	}

	// 2. Remote host offline: embedded image reports offline error clearly while
	// document body remains readable, and clicking a relative link reports offline.
	x = clicked(t, a, tt, rp, "docs/offline.md")
	if !x.ok || a.preview == nil || a.preview.state != previewReady {
		t.Fatalf("offline.md download failed: x=%+v pv=%+v", x, a.preview)
	}
	offlineLocal := a.preview.localPath
	offlineRemote := a.preview.displayPath
	a.closePreview()
	// Disconnect the remote host, then reopen the downloaded remote Markdown so
	// the embedded image fetch runs against an offline host deterministically.
	rp.host.mu.Lock()
	rp.host.client = nil
	rp.host.mu.Unlock()
	pvOff := a.openRemotePreview(rp, "office-mac", "offline.md", offlineRemote, previewMarkdown, 0, nil)
	a.loadPreviewFile(pvOff, offlineLocal)
	tt.Frame()
	waitFor(t, tt, "offline embedded image error", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pvOff, "./assets/chart.png")
		return ok && st != previewImageLoading
	})
	stOff, _, _, _, errOff, iconOff := mdImageEntryState(pvOff, "./assets/chart.png")
	if stOff != previewImageError || errOff != locales.PreviewRemoteOffline("office-mac") || iconOff != "wifi-off" {
		t.Fatalf("offline image = state %v err=%q icon=%q", stOff, errOff, iconOff)
	}
	tt.Frame()
	for _, want := range []string{"离线图", locales.PreviewRemoteOffline("office-mac"), "Body stays readable offline."} {
		if !tt.HasText(want) {
			t.Fatalf("offline Markdown preview missing %q; texts %q", want, tt.Texts())
		}
	}
	a.openPreviewMarkdownLink(pvOff, "./assets/chart.png")
	tt.Frame()
	if a.preview == nil || a.preview.state != previewError || a.preview.detail != locales.PreviewRemoteOffline("office-mac") {
		t.Fatalf("offline link click preview = %+v", a.preview)
	}
}

// TestLinkPreviewLocalMarkdownImages verifies local Markdown previews share the
// same embedded image renderer: valid images load and missing images show an
// inline error without hiding the document body.
func TestLinkPreviewLocalMarkdownImages(t *testing.T) {
	a, tt := newTestApp(t)
	dir := t.TempDir()
	assets := filepath.Join(dir, "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(assets, "pic.png"), testPNGBytes(t, 48, 24), 0o644); err != nil {
		t.Fatal(err)
	}
	mdPath := filepath.Join(dir, "local.md")
	if err := os.WriteFile(mdPath, []byte("# Local\n\n![本地图](./assets/pic.png)\n\n![缺失](./assets/nope.png)\n\nLocal body readable.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := a.tab().Focus
	p.info.Dir = dir
	if !a.openLinkWith(p, "local.md", false) {
		t.Fatal("local.md not opened")
	}
	pv := a.preview
	tt.Frame()
	waitFor(t, tt, "local embedded image", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pv, "./assets/pic.png")
		return ok && st != previewImageLoading
	})
	waitFor(t, tt, "local missing image", func() bool {
		st, ok, _, _, _, _ := mdImageEntryState(pv, "./assets/nope.png")
		return ok && st != previewImageLoading
	})
	st, _, w, h, errText, _ := mdImageEntryState(pv, "./assets/pic.png")
	if st != previewImageReady || w != 48 || h != 24 {
		t.Fatalf("local embedded image = state %v (%vx%v) err=%q", st, w, h, errText)
	}
	stMiss, _, _, _, errMiss, _ := mdImageEntryState(pv, "./assets/nope.png")
	if stMiss != previewImageError || errMiss != locales.PreviewNotFoundTitle() {
		t.Fatalf("local missing image = state %v err=%q", stMiss, errMiss)
	}
	tt.Frame()
	if !tt.HasText("Local body readable.") {
		t.Fatalf("local Markdown body missing; texts %q", tt.Texts())
	}
}
