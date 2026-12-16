package main

import (
	"bytes"
	"errors"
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

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 0x33, G: 0x88, B: 0xee, A: 0xff})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestExternalOpenCmd verifies argv generation for presets (vscode, cursor, zed)
// with and without :line, macOS open -a fallback, custom apps, and system default.
func TestExternalOpenCmd(t *testing.T) {
	noBin := func(string) (string, error) { return "", errors.New("not found") }
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	hasBin := func(want, resolved string) func(string) (string, error) {
		return func(name string) (string, error) {
			if name == want {
				return resolved, nil
			}
			return "", errors.New("not found")
		}
	}

	// Empty opener uses Services.OpenURL.
	if _, _, useURL := externalOpenCmd("darwin", noBin, noStat, "", "/tmp/a.md", 0); !useURL {
		t.Error("empty opener should useURL=true")
	}

	// VS Code CLI with :line uses -g path:line.
	name, args, useURL := externalOpenCmd("darwin", hasBin("code", "/usr/local/bin/code"), noStat, "vscode", "/tmp/main.go", 42)
	if useURL || name != "/usr/local/bin/code" || !slices.Equal(args, []string{"-g", "/tmp/main.go:42"}) {
		t.Errorf("vscode CLI with line: (%q, %q, %v)", name, args, useURL)
	}

	// Cursor CLI without line omits -g.
	name, args, useURL = externalOpenCmd("linux", hasBin("cursor", "/usr/bin/cursor"), noStat, "cursor", "/tmp/doc.md", 0)
	if useURL || name != "/usr/bin/cursor" || !slices.Equal(args, []string{"/tmp/doc.md"}) {
		t.Errorf("cursor CLI without line: (%q, %q, %v)", name, args, useURL)
	}

	// Zed CLI with :line passes path:line directly.
	name, args, useURL = externalOpenCmd("darwin", hasBin("zed", "/usr/local/bin/zed"), noStat, "zed", "/tmp/app.go", 12)
	if useURL || name != "/usr/local/bin/zed" || !slices.Equal(args, []string{"/tmp/app.go:12"}) {
		t.Errorf("zed CLI with line: (%q, %q, %v)", name, args, useURL)
	}

	// macOS fallback to `open -a` when CLI is absent.
	name, args, useURL = externalOpenCmd("darwin", noBin, noStat, "vscode", "/tmp/doc.md", 5)
	if useURL || name != "open" || !slices.Equal(args, []string{"-a", "Visual Studio Code", "/tmp/doc.md"}) {
		t.Errorf("darwin fallback: (%q, %q, %v)", name, args, useURL)
	}

	// Custom app name on macOS uses `open -a`.
	name, args, useURL = externalOpenCmd("darwin", noBin, noStat, "Typora", "/tmp/doc.md", 0)
	if useURL || name != "open" || !slices.Equal(args, []string{"-a", "Typora", "/tmp/doc.md"}) {
		t.Errorf("darwin custom app: (%q, %q, %v)", name, args, useURL)
	}

	// Custom .app bundle on macOS uses `open -a`.
	name, args, useURL = externalOpenCmd("darwin", noBin, noStat, "/Applications/Sublime Text.app", "/tmp/doc.md", 0)
	if useURL || name != "open" || !slices.Equal(args, []string{"-a", "/Applications/Sublime Text.app", "/tmp/doc.md"}) {
		t.Errorf("darwin custom .app: (%q, %q, %v)", name, args, useURL)
	}
}

// TestOpenLocalFileOpenerRouting verifies FileOpener applies to code/Markdown/text
// files, leaves images/HTML/PDFs to the system default app, respects Option
// bypass, falls back on launch error, and reports missing files clearly.
func TestOpenLocalFileOpenerRouting(t *testing.T) {
	old := prefs
	t.Cleanup(func() { prefs = old })

	dir := t.TempDir()
	mdFile := filepath.Join(dir, "guide.md")
	goFile := filepath.Join(dir, "main.go")
	pngFile := filepath.Join(dir, "chart.png")
	htmlFile := filepath.Join(dir, "report.html")
	for p, b := range map[string][]byte{
		mdFile:   []byte("# Guide\n"),
		goFile:   []byte("package main\n"),
		pngFile:  makeTestPNG(t, 16, 16),
		htmlFile: []byte("<h1>Hi</h1>"),
	} {
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var urls []string
	var cmds [][]string
	var cmdErr error
	a := &App{
		openURLHook: func(u string) { urls = append(urls, u) },
		openCmdHook: func(name string, args []string) error {
			cmds = append(cmds, append([]string{name}, args...))
			return cmdErr
		},
	}
	p := &Pane{info: rex.SessionInfo{Dir: dir}}

	// With custom FileOpener set: .md and .go:42 use openCmdHook; .png and .html use system default.
	prefs.FileOpener = "/usr/local/bin/my-editor"
	if !a.openLinkWith(p, "guide.md", false) {
		t.Fatal("guide.md not handled")
	}
	if !a.openLinkWith(p, "main.go:42", false) {
		t.Fatal("main.go:42 not handled")
	}
	if !a.openLinkWith(p, "chart.png", false) {
		t.Fatal("chart.png not handled")
	}
	if !a.openLinkWith(p, "report.html", false) {
		t.Fatal("report.html not handled")
	}
	// Option+click bypasses FileOpener even for code/Markdown.
	if !a.openLinkWith(p, "guide.md", true) {
		t.Fatal("guide.md forceDefault not handled")
	}
	if len(cmds) != 2 {
		t.Fatalf("custom opener invocations = %q, want 2 (guide.md, main.go)", cmds)
	}
	wantURLs := []string{fileURL(pngFile), fileURL(htmlFile), fileURL(mdFile)}
	if !slices.Equal(urls, wantURLs) {
		t.Fatalf("system default URLs = %q, want %q", urls, wantURLs)
	}

	// Launch failure falls back gracefully to system default app.
	urls, cmds = nil, nil
	cmdErr = errors.New("not installed")
	if !a.openLinkWith(p, "main.go", false) {
		t.Fatal("main.go fallback not handled")
	}
	if !slices.Equal(urls, []string{fileURL(goFile)}) {
		t.Fatalf("fallback URLs = %q, want [%q]", urls, fileURL(goFile))
	}

	// Missing local file reports a clear error banner and opens nothing.
	urls, a.err = nil, ""
	if !a.openLinkWith(p, "does-not-exist.md", false) {
		t.Fatal("missing file not handled")
	}
	if len(urls) != 0 || !strings.Contains(a.err, locales.PreviewNotFoundTitle()) {
		t.Fatalf("missing file: urls=%q err=%q", urls, a.err)
	}
}

// TestRemoteMarkdownAndHTMLAssetBundling checks that clicking a remote Markdown
// or HTML file with relative assets downloads the document and its referenced
// assets into a quarantined bundle folder in Downloads, rewrites ../ links into
// _assets/, leaves plain Markdown flat, and never resizes the terminal pane.
func TestRemoteMarkdownAndHTMLAssetBundling(t *testing.T) {
	a, tt := newTestApp(t)
	old := prefs
	t.Cleanup(func() { prefs = old })
	prefs.FileOpener = ""

	there := testDir(t)
	t.Cleanup(func() { os.RemoveAll(there) })
	docsDir := filepath.Join(there, "docs")
	figsDir := filepath.Join(docsDir, "figs")
	sharedDir := filepath.Join(there, "shared")
	for _, d := range []string{figsDir, sharedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pngBytes := makeTestPNG(t, 32, 16)
	svgBytes := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"></svg>`)
	os.WriteFile(filepath.Join(figsDir, "loss.png"), pngBytes, 0o644)
	os.WriteFile(filepath.Join(figsDir, "bar.svg"), svgBytes, 0o644)
	os.WriteFile(filepath.Join(sharedDir, "arch.png"), pngBytes, 0o644)
	os.WriteFile(filepath.Join(docsDir, "style.css"), []byte("body { color: #222; }\n"), 0o644)
	os.WriteFile(filepath.Join(sharedDir, "chart.js"), []byte("console.log('ok');\n"), 0o644)

	mdContent := strings.Join([]string{
		"# Training Report",
		"",
		"![Loss](./figs/loss.png)",
		`<img src="figs/bar.svg" width="100">`,
		"![Arch](../shared/arch.png)",
		"![Missing](./figs/nope.png)",
		"![Web](https://example.com/external.png)",
		"![Blocked](file:///etc/passwd)",
		"",
	}, "\n")
	os.WriteFile(filepath.Join(docsDir, "report.md"), []byte(mdContent), 0o644)
	os.WriteFile(filepath.Join(docsDir, "plain.md"), []byte("# Plain\n\nNo images here.\n"), 0o644)

	htmlContent := `<!doctype html><html><head><link rel="stylesheet" href="./style.css"></head>` +
		`<body><img src="figs/loss.png"><script src="../shared/chart.js"></script></body></html>`
	os.WriteFile(filepath.Join(docsDir, "index.html"), []byte(htmlContent), 0o644)

	_, _, p := remotePane(t, a, tt, there)
	downloads := downloadsHere(t)

	// Record terminal pane dimensions before opening any remote files.
	tt.Frame()
	colsBefore, rowsBefore := p.term.Size()

	// 1. Remote Markdown with relative + parent images -> bundled folder in Downloads.
	x := clicked(t, a, tt, p, "docs/report.md")
	if !x.ok {
		t.Fatalf("report.md transfer failed: %+v", x)
	}
	bundleDir := filepath.Join(downloads, "report")
	bundledMD := filepath.Join(bundleDir, "report.md")
	if !slices.Contains(tt.OpenedURLs(), fileURL(bundledMD)) {
		t.Fatalf("bundled report.md not opened: %q", tt.OpenedURLs())
	}
	if !quarantined(t, bundledMD) {
		t.Errorf("bundled report.md not quarantined")
	}
	for _, rel := range []string{"figs/loss.png", "figs/bar.svg"} {
		assetPath := filepath.Join(bundleDir, filepath.FromSlash(rel))
		if _, err := os.Stat(assetPath); err != nil {
			t.Errorf("in-tree asset %q missing: %v", rel, err)
		} else if !quarantined(t, assetPath) {
			t.Errorf("in-tree asset %q not quarantined", rel)
		}
	}
	// Parent-traversing ../shared/arch.png must be placed inside _assets/ and rewritten.
	assetsEntries, err := os.ReadDir(filepath.Join(bundleDir, "_assets"))
	if err != nil || len(assetsEntries) != 1 || !strings.HasSuffix(assetsEntries[0].Name(), "-arch.png") {
		t.Fatalf("_assets entries = %v, err = %v", assetsEntries, err)
	}
	rewrittenArch := "_assets/" + assetsEntries[0].Name()
	if !quarantined(t, filepath.Join(bundleDir, filepath.FromSlash(rewrittenArch))) {
		t.Errorf("rewritten asset %q not quarantined", rewrittenArch)
	}
	gotMD, err := os.ReadFile(bundledMD)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotMD), "("+rewrittenArch+")") {
		t.Errorf("report.md did not rewrite ../shared/arch.png to %q:\n%s", rewrittenArch, gotMD)
	}
	if !strings.Contains(string(gotMD), "(./figs/loss.png)") || !strings.Contains(string(gotMD), "https://example.com/external.png") {
		t.Errorf("report.md unexpectedly altered in-tree or external links:\n%s", gotMD)
	}

	// 2. Plain remote Markdown with no relative images stays flat in Downloads.
	x = clicked(t, a, tt, p, "docs/plain.md")
	if !x.ok {
		t.Fatalf("plain.md transfer failed: %+v", x)
	}
	flatPlain := filepath.Join(downloads, "plain.md")
	if !slices.Contains(tt.OpenedURLs(), fileURL(flatPlain)) {
		t.Fatalf("plain.md not opened flat: %q", tt.OpenedURLs())
	}
	if _, err := os.Stat(filepath.Join(downloads, "plain")); !os.IsNotExist(err) {
		t.Errorf("plain.md unexpectedly created a bundle folder")
	}

	// 3. Remote HTML with CSS, image, and ../ JS -> bundled & opened in system browser
	// even when FileOpener is set to VS Code.
	prefs.FileOpener = "vscode"
	var editorCalls int
	a.openCmdHook = func(name string, args []string) error {
		editorCalls++
		return nil
	}
	x = clicked(t, a, tt, p, "docs/index.html")
	if !x.ok {
		t.Fatalf("index.html transfer failed: %+v", x)
	}
	htmlBundle := filepath.Join(downloads, "index")
	bundledHTML := filepath.Join(htmlBundle, "index.html")
	if !slices.Contains(tt.OpenedURLs(), fileURL(bundledHTML)) {
		t.Fatalf("bundled index.html not opened via system default: %q", tt.OpenedURLs())
	}
	if editorCalls != 0 {
		t.Errorf("index.html invoked code editor %d times, want 0", editorCalls)
	}
	for _, rel := range []string{"style.css", "figs/loss.png"} {
		if _, err := os.Stat(filepath.Join(htmlBundle, filepath.FromSlash(rel))); err != nil {
			t.Errorf("HTML bundled asset %q missing: %v", rel, err)
		}
	}
	jsEntries, err := os.ReadDir(filepath.Join(htmlBundle, "_assets"))
	if err != nil || len(jsEntries) != 1 || !strings.HasSuffix(jsEntries[0].Name(), "-chart.js") {
		t.Fatalf("HTML _assets entries = %v, err = %v", jsEntries, err)
	}
	gotHTML, _ := os.ReadFile(bundledHTML)
	if !strings.Contains(string(gotHTML), `src="_assets/`+jsEntries[0].Name()+`"`) {
		t.Errorf("index.html did not rewrite ../shared/chart.js:\n%s", gotHTML)
	}

	// 4. Terminal pane dimensions never changed during link clicks/downloads.
	tt.Frame()
	colsAfter, rowsAfter := p.term.Size()
	if colsAfter != colsBefore || rowsAfter != rowsBefore {
		t.Errorf("terminal pane resized during file open: was %dx%d, now %dx%d", colsBefore, rowsBefore, colsAfter, rowsAfter)
	}
}

// TestSettingsFileOpener renders Settings › Terminal and verifies the Open code
// & docs with selector and custom app field.
func TestSettingsFileOpener(t *testing.T) {
	a, _ := newTestApp(t)
	old := prefs
	t.Cleanup(func() {
		prefs = old
		settingsUI.fileOpenerCustom = false
		settingsUI.fileOpenerDraft = ""
	})
	prefs.FileOpener = ""
	settingsUI.section = "terminal"
	settingsUI.fileOpenerCustom = false
	settingsUI.fileOpenerDraft = ""

	tt := ui.NewTester(a.settingsView, 780, 900)
	tt.Frame()
	if !tt.HasText(locales.SettingsFileOpener()) {
		t.Fatalf("Settings › Terminal missing %q; texts %q", locales.SettingsFileOpener(), tt.Texts())
	}
	if !tt.HasText(locales.SettingsFileOpenerSystem()) {
		t.Fatalf("Settings › Terminal missing %q; texts %q", locales.SettingsFileOpenerSystem(), tt.Texts())
	}

	// Switching to a custom app shows the Application text field.
	prefs.FileOpener = "Typora"
	settingsUI.fileOpenerCustom = true
	settingsUI.fileOpenerDraft = "Typora"
	tt.Frame()
	if !tt.HasText(locales.SettingsFileOpenerCustomLabel()) {
		t.Fatalf("custom opener row missing %q; texts %q", locales.SettingsFileOpenerCustomLabel(), tt.Texts())
	}
}
