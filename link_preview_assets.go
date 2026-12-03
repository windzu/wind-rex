package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"gorex/internal/rex"
	"gorex/locales"
)

type previewImageState int

const (
	previewImageLoading previewImageState = iota
	previewImageReady
	previewImageError
)

// previewImageEntry holds the cached fetch/decode state of one embedded
// Markdown image inside a Side Preview.
type previewImageEntry struct {
	mu       sync.Mutex
	state    previewImageState
	src      ui.ImageSource
	w, h     float32
	errText  string
	errIcon  string // lucide icon name when state == previewImageError
	errWarn  bool   // use k.attention instead of k.danger for soft notices/caps
	external string // non-empty for http(s):// image URLs (click opens browser)
}

func decodePreviewImage(data []byte, path string) (ui.ImageSource, error) {
	if strings.EqualFold(filepath.Ext(path), ".svg") {
		svg, err := ui.ParseSVG(data)
		if err != nil {
			return nil, err
		}
		return svg, nil
	}
	bmp, err := ui.DecodeBitmapScaled(data, previewMaxImageSide)
	if err == nil {
		return bmp, nil
	}
	return ui.DecodeImage(data)
}

type mdImageItem struct {
	alt      string
	dest     string
	title    string
	linkDest string
	pending  bool
}

// markdownImageItems reports whether a paragraph's inlines contain only
// standalone images (or linked images [![alt](src)](href)) and whitespace.
func markdownImageItems(in []parser.Inline) ([]mdImageItem, bool) {
	var items []mdImageItem
	for k := 0; k < len(in); k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Image:
			items = append(items, mdImageItem{
				alt:     parser.PlainText(in[k+1 : n.Next]),
				dest:    n.Dest,
				title:   n.Title,
				pending: n.Pending,
			})
		case parser.Link:
			// Support [![alt](src)](href) paragraphs as clickable images.
			child, ok := singleImageChild(in, k+1, n.Next)
			if !ok {
				return nil, false
			}
			child.linkDest = n.Dest
			items = append(items, child)
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(n.Text) != "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return items, len(items) > 0
}

func singleImageChild(in []parser.Inline, from, to int) (mdImageItem, bool) {
	var item mdImageItem
	found := false
	for k := from; k < to; k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Image:
			if found {
				return mdImageItem{}, false
			}
			item = mdImageItem{
				alt:     parser.PlainText(in[k+1 : n.Next]),
				dest:    n.Dest,
				title:   n.Title,
				pending: n.Pending,
			}
			found = true
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(n.Text) != "" {
				return mdImageItem{}, false
			}
		default:
			return mdImageItem{}, false
		}
	}
	return item, found
}

// previewMarkdownImage returns the cached entry for dest, starting an async
// load on first sight.
func (a *App) previewMarkdownImage(c *ui.Context, pv *linkPreview, dest string) *previewImageEntry {
	if v, ok := pv.mdImages.Load(dest); ok {
		return v.(*previewImageEntry)
	}
	entry := &previewImageEntry{state: previewImageLoading}
	kind, clean := parseMarkdownAssetDest(dest)
	switch kind {
	case mdDestIgnore:
		entry.state = previewImageError
		entry.errText = locales.PreviewImageUnsupported()
		entry.errIcon = "circle-alert"
		entry.errWarn = true
		v, _ := pv.mdImages.LoadOrStore(dest, entry)
		return v.(*previewImageEntry)
	case mdDestExternal:
		lower := strings.ToLower(clean)
		entry.state = previewImageError
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			entry.external = clean
			entry.errText = locales.PreviewImageExternal()
			entry.errIcon = "globe"
			entry.errWarn = true
		} else {
			entry.errText = locales.PreviewImageUnsupported()
			entry.errIcon = "circle-alert"
			entry.errWarn = true
		}
		v, _ := pv.mdImages.LoadOrStore(dest, entry)
		return v.(*previewImageEntry)
	case mdDestUnsupported:
		entry.state = previewImageError
		entry.errText = locales.PreviewImageUnsupported()
		entry.errIcon = "circle-alert"
		entry.errWarn = true
		v, _ := pv.mdImages.LoadOrStore(dest, entry)
		return v.(*previewImageEntry)
	}

	v, loaded := pv.mdImages.LoadOrStore(dest, entry)
	entry = v.(*previewImageEntry)
	if !loaded {
		services := c.Services()
		go a.loadPreviewMarkdownImage(pv, entry, clean, services)
	}
	return entry
}

func (a *App) loadPreviewMarkdownImage(pv *linkPreview, entry *previewImageEntry, cleanDest string, services ui.Services) {
	ctx := pv.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	finish := func(fn func()) {
		if ctx.Err() != nil {
			return
		}
		entry.mu.Lock()
		fn()
		entry.mu.Unlock()
		services.Invalidate()
	}
	fail := func(icon string, warn bool, msg string) {
		finish(func() {
			entry.state = previewImageError
			entry.errIcon = icon
			entry.errWarn = warn
			entry.errText = msg
		})
	}

	if pv.isRemote() {
		a.loadRemoteMarkdownImage(ctx, pv, cleanDest, finish, fail, entry)
		return
	}
	a.loadLocalMarkdownImage(pv, cleanDest, finish, fail, entry)
}

func (a *App) loadRemoteMarkdownImage(
	ctx context.Context,
	pv *linkPreview,
	cleanDest string,
	finish func(func()),
	fail func(icon string, warn bool, msg string),
	entry *previewImageEntry,
) {
	remotePath := resolveRemoteRelative(pv.displayPath, cleanDest)
	if remotePath == "" || isUnsafeLocalPath(remotePath) {
		fail("circle-alert", true, locales.PreviewUnsafePathDetail())
		return
	}
	p := pv.originPane
	if p == nil || p.host == nil || !transfersFiles(p) {
		fail("circle-alert", false, locales.PreviewRemoteUnsupported(pv.hostLabel))
		return
	}
	c := p.host.current()
	if c == nil {
		fail("wifi-off", false, locales.PreviewRemoteOffline(pv.hostLabel))
		return
	}
	if pv.imgSem != nil {
		select {
		case pv.imgSem <- struct{}{}:
			defer func() { <-pv.imgSem }()
		case <-ctx.Done():
			return
		}
	}
	// Re-check host connection after waiting for a concurrency slot.
	c = p.host.current()
	if c == nil {
		fail("wifi-off", false, locales.PreviewRemoteOffline(pv.hostLabel))
		return
	}
	rc, ans, err := c.GetFile(ctx, p.SID, remotePath)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		icon, msg := formatRemoteAssetError(pv.hostLabel, err)
		fail(icon, false, msg)
		return
	}
	defer rc.Close()

	if ans.Size > previewMaxImageBytes {
		fail("circle-alert", true, locales.PreviewImageTooLarge(byteSize(ans.Size), byteSize(previewMaxImageBytes)))
		return
	}
	data, err := io.ReadAll(io.LimitReader(rc, previewMaxImageBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		icon, msg := formatRemoteAssetError(pv.hostLabel, err)
		fail(icon, false, msg)
		return
	}
	if int64(len(data)) > previewMaxImageBytes {
		fail("circle-alert", true, locales.PreviewImageTooLarge(byteSize(int64(len(data))), byteSize(previewMaxImageBytes)))
		return
	}
	img, err := decodePreviewImage(data, remotePath)
	if err != nil {
		fail("circle-alert", true, locales.PreviewImageFailedTitle()+": "+err.Error())
		return
	}
	w, h := ui.ImageSize(img)
	finish(func() {
		entry.state = previewImageReady
		entry.src = img
		entry.w, entry.h = w, h
	})
}

func (a *App) loadLocalMarkdownImage(
	pv *linkPreview,
	cleanDest string,
	finish func(func()),
	fail func(icon string, warn bool, msg string),
	entry *previewImageEntry,
) {
	if pv.localPath == "" {
		fail("circle-alert", false, locales.PreviewUnreadableTitle())
		return
	}
	target := cleanDest
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(pv.localPath), filepath.FromSlash(cleanDest))
	}
	if isUnsafeLocalPath(target) {
		fail("circle-alert", true, locales.PreviewUnsafePathDetail())
		return
	}
	fi, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			fail("circle-alert", false, locales.PreviewNotFoundTitle())
			return
		}
		fail("circle-alert", false, locales.PreviewUnreadableTitle()+": "+shortFSError(err))
		return
	}
	if fi.IsDir() {
		fail("circle-alert", false, locales.PreviewUnreadableTitle())
		return
	}
	if fi.Size() > previewMaxImageBytes {
		fail("circle-alert", true, locales.PreviewImageTooLarge(byteSize(fi.Size()), byteSize(previewMaxImageBytes)))
		return
	}
	data, err := os.ReadFile(target)
	if err != nil {
		fail("circle-alert", false, locales.PreviewUnreadableTitle()+": "+shortFSError(err))
		return
	}
	img, err := decodePreviewImage(data, target)
	if err != nil {
		fail("circle-alert", true, locales.PreviewImageFailedTitle()+": "+err.Error())
		return
	}
	w, h := ui.ImageSize(img)
	finish(func() {
		entry.state = previewImageReady
		entry.src = img
		entry.w, entry.h = w, h
	})
}

func formatRemoteAssetError(hostLabel string, err error) (icon string, msg string) {
	if rex.Lost(err) {
		return "wifi-off", locales.PreviewRemoteOffline(hostLabel)
	}
	if rex.Folder(err) {
		return "circle-alert", locales.PaneDownloadFolder()
	}
	raw := strings.TrimPrefix(err.Error(), "rex: ")
	lower := strings.ToLower(raw)
	switch {
	case strings.Contains(lower, "no such file"),
		strings.Contains(lower, "does not exist"),
		strings.Contains(lower, "cannot find the file"),
		strings.Contains(lower, "cannot find the path"):
		return "circle-alert", locales.PreviewNotFoundTitle()
	case strings.Contains(lower, "permission denied"),
		strings.Contains(lower, "access is denied"):
		return "circle-alert", locales.PreviewUnreadableTitle()
	default:
		return "circle-alert", raw
	}
}
