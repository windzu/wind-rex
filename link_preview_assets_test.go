package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gorex/locales"
)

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
