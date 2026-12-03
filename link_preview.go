package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"gorex/locales"
)

// previewKind identifies the renderer used inside WindRex's Side Preview.
type previewKind int

const (
	previewNone previewKind = iota
	previewImage
	previewMarkdown
	previewText
)

// previewState is the lifecycle state of a Side Preview panel.
type previewState int

const (
	previewLoading previewState = iota
	previewReady
	previewFallback
	previewError
)

const (
	// previewMaxImageBytes caps images decoded into Side Preview (20 MB).
	previewMaxImageBytes = 20 << 20
	// previewMaxTextBytes caps Markdown and plain-text files read into Side Preview (2 MB).
	previewMaxTextBytes = 2 << 20
	// previewMaxImageSide bounds bitmap decoding so huge photos stay light in memory.
	previewMaxImageSide = 2048
	// previewMaxImageFetches bounds concurrent embedded Markdown image fetches.
	previewMaxImageFetches = 4
	// previewMinW and previewMaxW bound the Side Preview panel width.
	previewMinW = 320
	previewMaxW = 480
)

// linkPreview holds the active Side Preview drawer state for a window.
type linkPreview struct {
	originPane *Pane
	hostLabel  string
	name       string
	// displayPath is shown in the header subtitle: the remote path for remote
	// files, or the resolved local path for local files.
	displayPath string
	// localPath is the local file on disk (resolved path for local files, or
	// downloaded path in Downloads for remote files). When non-empty, "Open in
	// Default App" hands it off via Services.OpenURL.
	localPath string
	line      int

	kind  previewKind
	state previewState

	// Loading state for remote downloads.
	transfer *fileTransfer

	// Ready state payloads.
	image    ui.ImageSource
	imgW     int
	imgH     int
	text     string
	fileSize int64
	empty    bool
	md       markdown.Options
	mdTheme  *markdown.Theme
	mdKey    themeKey
	ctx      context.Context
	cancel   context.CancelFunc
	mdImages sync.Map // raw dest -> *previewImageEntry
	imgSem   chan struct{}

	// Fallback or error messaging.
	title  string
	detail string

	// wantFocus moves keyboard focus into the Side Preview on the next frame
	// so Esc dismisses it immediately.
	wantFocus bool
}

func (pv *linkPreview) isRemote() bool {
	return pv != nil && (pv.hostLabel != "" || (pv.originPane != nil && pv.originPane.host != nil))
}

// openExternal opens u in the system default application (browser for HTTP(S),
// default viewer for file://).
func (a *App) openExternal(u string) {
	if u == "" {
		return
	}
	if a.openURLHook != nil {
		a.openURLHook(u)
		return
	}
	a.services.OpenURL(u)
}

// openLinkWith executes the DSK-011 rule matrix for link clicked in pane p.
// When forceExternal is true (Option+Cmd click), previewable files bypass
// Side Preview and hand off directly to the system default application.
func (a *App) openLinkWith(p *Pane, link string, forceExternal bool) bool {
	plan := classifyLink(p, link, forceExternal)
	switch plan.dest {
	case linkDestNone:
		return false
	case linkDestBrowser:
		a.openExternal(plan.url)
		return true
	case linkDestExternal:
		if plan.url != "" {
			a.openExternal(plan.url)
			return true
		}
	}

	// Remote file path or remote file:// hyperlink.
	if plan.remote {
		return a.openRemoteFileLink(p, plan)
	}

	// Local file path or local file:// hyperlink.
	return a.openLocalFileLink(p, plan)
}

func (a *App) openLocalFileLink(p *Pane, plan linkPlan) bool {
	if isUnsafeLocalPath(plan.rawPath) {
		a.showPreviewError(p, "", filepath.Base(plan.rawPath), plan.rawPath, plan.line,
			locales.PreviewUnsafePathTitle(), locales.PreviewUnsafePathDetail())
		return true
	}
	resolved, ok := resolvePath(p, plan.rawPath)
	if !ok {
		return false
	}
	if isUnsafeLocalPath(resolved) {
		a.showPreviewError(p, "", filepath.Base(resolved), resolved, plan.line,
			locales.PreviewUnsafePathTitle(), locales.PreviewUnsafePathDetail())
		return true
	}

	fi, err := os.Stat(resolved)
	if err != nil {
		title := locales.PreviewUnreadableTitle()
		if errors.Is(err, fs.ErrNotExist) {
			title = locales.PreviewNotFoundTitle()
		}
		a.showPreviewError(p, "", filepath.Base(resolved), resolved, plan.line, title, shortFSError(err))
		return true
	}

	if fi.IsDir() || plan.dest == linkDestExternal {
		a.openExternal(fileURL(resolved))
		return true
	}

	a.openLocalPreview(p, resolved, plan.previewKind, plan.line)
	return true
}

func (a *App) openRemoteFileLink(p *Pane, plan linkPlan) bool {
	hostLabel := p.host.label()
	remotePath := hostPath(p.info.Dir, plan.rawPath)
	name := pathBaseAny(remotePath)

	if !transfersFiles(p) {
		a.showPreviewError(p, hostLabel, name, remotePath, plan.line,
			locales.PreviewRemoteFailedTitle(), locales.PreviewRemoteUnsupported(hostLabel))
		return true
	}
	if p.host.current() == nil {
		a.showPreviewError(p, hostLabel, name, remotePath, plan.line,
			locales.PreviewRemoteFailedTitle(), locales.PreviewRemoteOffline(hostLabel))
		return true
	}
	return a.downloadWith(p, plan)
}

func shortFSError(err error) string {
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) && pe.Err != nil {
		return pe.Err.Error()
	}
	return err.Error()
}

// setPreview replaces the active Side Preview and cancels any background
// Markdown asset fetches started for the previous preview.
func (a *App) setPreview(pv *linkPreview) {
	if a.preview != nil && a.preview != pv && a.preview.cancel != nil {
		a.preview.cancel()
	}
	a.preview = pv
}

// openLocalPreview opens the Side Preview panel for a local file and loads its
// content into memory subject to safe size caps.
func (a *App) openLocalPreview(p *Pane, path string, kind previewKind, line int) {
	ctx, cancel := context.WithCancel(context.Background())
	pv := &linkPreview{
		originPane:  p,
		name:        filepath.Base(path),
		displayPath: path,
		localPath:   path,
		line:        line,
		kind:        kind,
		ctx:         ctx,
		cancel:      cancel,
		wantFocus:   true,
	}
	a.loadPreviewFile(pv, path)
	a.setPreview(pv)
	a.focusReq = nil
	a.changed()
}

// openRemotePreview opens the Side Preview panel in loading state for an
// in-flight remote download and returns the preview handle so download
// completion can populate it if still active.
func (a *App) openRemotePreview(p *Pane, hostLabel, name, remotePath string, kind previewKind, line int, x *fileTransfer) *linkPreview {
	ctx, cancel := context.WithCancel(context.Background())
	pv := &linkPreview{
		originPane:  p,
		hostLabel:   hostLabel,
		name:        name,
		displayPath: remotePath,
		line:        line,
		kind:        kind,
		state:       previewLoading,
		transfer:    x,
		ctx:         ctx,
		cancel:      cancel,
		wantFocus:   true,
	}
	a.setPreview(pv)
	a.focusReq = nil
	a.changed()
	return pv
}

// showPreviewError opens the Side Preview panel with a clear error message.
func (a *App) showPreviewError(p *Pane, hostLabel, name, displayPath string, line int, title, detail string) {
	a.setPreview(&linkPreview{
		originPane:  p,
		hostLabel:   hostLabel,
		name:        cmp.Or(name, displayPath),
		displayPath: displayPath,
		line:        line,
		state:       previewError,
		title:       title,
		detail:      detail,
		wantFocus:   true,
	})
	a.focusReq = nil
	a.changed()
}

// loadPreviewFile reads localPath into pv, enforcing size caps, binary checks,
// and image decoding. It leaves pv in previewReady, previewFallback, or
// previewError state.
func (a *App) loadPreviewFile(pv *linkPreview, localPath string) {
	pv.localPath = localPath
	pv.transfer = nil
	fi, err := os.Stat(localPath)
	if err != nil {
		title := locales.PreviewUnreadableTitle()
		if errors.Is(err, fs.ErrNotExist) {
			title = locales.PreviewNotFoundTitle()
		}
		pv.state, pv.title, pv.detail = previewError, title, shortFSError(err)
		pv.localPath = ""
		return
	}
	pv.fileSize = fi.Size()

	switch pv.kind {
	case previewImage:
		if fi.Size() > previewMaxImageBytes {
			pv.state = previewFallback
			pv.title = locales.PreviewTooLargeTitle()
			pv.detail = locales.PreviewTooLargeDetail(byteSize(fi.Size()), byteSize(previewMaxImageBytes))
			return
		}
		data, err := os.ReadFile(localPath)
		if err != nil {
			pv.state, pv.title, pv.detail = previewError, locales.PreviewUnreadableTitle(), shortFSError(err)
			return
		}
		img, err := decodePreviewImage(data, localPath)
		if err != nil {
			pv.state, pv.title, pv.detail = previewFallback, locales.PreviewImageFailedTitle(), err.Error()
			return
		}
		w, h := ui.ImageSize(img)
		pv.image, pv.imgW, pv.imgH = img, int(w), int(h)
		pv.state = previewReady

	case previewMarkdown, previewText:
		if fi.Size() > previewMaxTextBytes {
			pv.state = previewFallback
			pv.title = locales.PreviewTooLargeTitle()
			pv.detail = locales.PreviewTooLargeDetail(byteSize(fi.Size()), byteSize(previewMaxTextBytes))
			return
		}
		data, err := os.ReadFile(localPath)
		if err != nil {
			pv.state, pv.title, pv.detail = previewError, locales.PreviewUnreadableTitle(), shortFSError(err)
			return
		}
		if len(data) == 0 {
			pv.empty = true
			pv.state = previewReady
			return
		}
		if looksBinary(data) {
			pv.state = previewFallback
			pv.title = locales.PreviewBinaryTitle()
			pv.detail = locales.PreviewBinaryDetail()
			return
		}
		pv.text = string(data)
		if pv.kind == previewMarkdown {
			if pv.ctx == nil {
				pv.ctx, pv.cancel = context.WithCancel(context.Background())
			}
			if pv.imgSem == nil {
				pv.imgSem = make(chan struct{}, previewMaxImageFetches)
			}
			pv.md.OnLink = func(dest string) {
				a.openPreviewMarkdownLink(pv, dest)
			}
			// Embedded images are loaded and rendered by renderPreviewMarkdownBlock
			// so both local and remote previews share one bounded loader and clear
			// inline error feedback without ever reading unrelated files in ~/Downloads.
			pv.md.LoadImage = nil
		}
		pv.state = previewReady

	default:
		pv.state = previewFallback
		pv.title = locales.PreviewBinaryTitle()
		pv.detail = locales.PreviewBinaryDetail()
	}
}

// looksBinary reports whether data looks like binary content rather than UTF-8 text.
func looksBinary(data []byte) bool {
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(data)
}

// openPreviewExternal hands the currently previewed local file to the system
// default application.
func (a *App) openPreviewExternal() {
	if a.preview == nil || a.preview.localPath == "" {
		return
	}
	a.openExternal(fileURL(a.preview.localPath))
}

// closePreview dismisses the Side Preview panel and restores keyboard focus to
// the originating terminal pane (or the active tab's focused pane).
func (a *App) closePreview() {
	pv := a.preview
	if pv == nil {
		return
	}
	if pv.cancel != nil {
		pv.cancel()
	}
	a.preview = nil
	target := pv.originPane
	t := a.tab()
	if target == nil || target.closed || (t != nil && target.Tab != t) {
		if t != nil {
			target = t.Focus
		} else {
			target = nil
		}
	}
	if target != nil && !target.closed {
		if target.Tab != nil {
			target.Tab.setFocus(target)
		}
		a.focusReq = target
	}
	a.changed()
}
