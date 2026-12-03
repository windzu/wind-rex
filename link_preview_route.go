package main

import (
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"gorex/internal/rex"
)

// linkDest is where a clicked terminal link goes (docs/DSK-011-link-open-preview.md).
type linkDest int

const (
	linkDestNone linkDest = iota
	// linkDestBrowser opens HTTP(S) web pages, online docs, image URLs, and
	// schemeless web links in the system default browser.
	linkDestBrowser
	// linkDestExternal hands off files (PDFs, folders, unsupported binaries,
	// or Option+Cmd bypass) and non-HTTP schemes to the system default app.
	linkDestExternal
	// linkDestPreview opens lightweight images, Markdown, and text/code/log
	// files inside WindRex's Side Preview panel.
	linkDestPreview
)

// linkPlan is the resolved routing decision for a single terminal link click.
type linkPlan struct {
	dest        linkDest
	previewKind previewKind
	url         string
	rawPath     string
	line        int
	remote      bool
	isFileURL   bool
}

var imagePreviewExts = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".gif":  true,
	".webp": true,
	".bmp":  true,
	".svg":  true,
}

var markdownPreviewExts = map[string]bool{
	".md":       true,
	".markdown": true,
	".mdx":      true,
}

var textPreviewExts = map[string]bool{
	".txt":          true,
	".log":          true,
	".json":         true,
	".jsonl":        true,
	".yaml":         true,
	".yml":          true,
	".toml":         true,
	".csv":          true,
	".tsv":          true,
	".xml":          true,
	".ini":          true,
	".conf":         true,
	".cfg":          true,
	".env":          true,
	".sh":           true,
	".bash":         true,
	".zsh":          true,
	".fish":         true,
	".go":           true,
	".mod":          true,
	".sum":          true,
	".ts":           true,
	".tsx":          true,
	".js":           true,
	".jsx":          true,
	".mjs":          true,
	".cjs":          true,
	".py":           true,
	".rs":           true,
	".swift":        true,
	".c":            true,
	".h":            true,
	".cc":           true,
	".cpp":          true,
	".hpp":          true,
	".java":         true,
	".kt":           true,
	".rb":           true,
	".php":          true,
	".sql":          true,
	".css":          true,
	".scss":         true,
	".html":         true,
	".htm":          true,
	".diff":         true,
	".patch":        true,
	".dockerfile":   true,
	".makefile":     true,
	".gitignore":    true,
	".editorconfig": true,
}

var textPreviewNames = map[string]bool{
	"makefile":   true,
	"dockerfile": true,
	"readme":     true,
	"license":    true,
	"changelog":  true,
}

// previewKindForPath reports whether path's extension or basename maps to a
// Side Preview renderer. PDFs, directories, and unsupported binaries return
// previewNone so they open in the system default application.
func previewKindForPath(path string) previewKind {
	if path == "" || strings.HasSuffix(path, "/") || strings.HasSuffix(path, `\`) {
		return previewNone
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch {
	case imagePreviewExts[ext]:
		return previewImage
	case markdownPreviewExts[ext]:
		return previewMarkdown
	case textPreviewExts[ext]:
		return previewText
	case ext == "":
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(path, `\`, "/")))
		if textPreviewNames[base] {
			return previewText
		}
	}
	return previewNone
}

// isUnsafeLocalPath reports whether path uses a Windows device, pipe, or
// redirector prefix that must never reach os.Stat or os.Open.
func isUnsafeLocalPath(path string) bool {
	if path == "" {
		return false
	}
	norm := strings.ReplaceAll(path, "/", `\`)
	for _, prefix := range []string{`\\.\`, `\\?\`, `\??\`, `\\;`} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	if _, ok := rex.VolumePath(path); !ok {
		return true
	}
	return false
}

// splitPathLine strips an optional :line or :line:col suffix from path and
// returns the cleaned path and 1-based line number (0 when absent).
func splitPathLine(path string) (string, int) {
	if m := linkLine.FindStringSubmatch(path); m != nil {
		line, _ := strconv.Atoi(strings.TrimPrefix(m[2], ":"))
		return m[1], line
	}
	return path, 0
}

// parseFileLink parses either a plain file path (with optional :line:col) or
// an OSC 8 file:// URI into a path, optional line number, and whether it came
// from a file:// URL.
func parseFileLink(link string) (path string, line int, isFileURL bool, ok bool) {
	if u, err := url.Parse(link); err == nil && strings.EqualFold(u.Scheme, "file") {
		p := u.Path
		if len(p) > 2 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		}
		if p == "" {
			return "", 0, true, false
		}
		p, line = splitPathLine(p)
		return p, line, true, p != ""
	}
	if strings.Contains(link, "://") {
		return "", 0, false, false
	}
	p, line := splitPathLine(link)
	return p, line, false, p != ""
}

// classifyLink decides where a clicked terminal link should go according to
// the DSK-011 rule matrix.
func classifyLink(p *Pane, link string, forceExternal bool) linkPlan {
	link = strings.TrimSpace(link)
	if link == "" {
		return linkPlan{}
	}
	remote := p != nil && p.host != nil

	// 1. Explicit URL with scheme (http, https, file, mailto, etc.).
	if u, err := url.Parse(link); err == nil && u.Scheme != "" {
		scheme := strings.ToLower(u.Scheme)
		// Guard against Windows drive letters like C:\dir\file being parsed as a 1-letter scheme.
		if len(scheme) > 1 {
			switch scheme {
			case "http", "https":
				return linkPlan{dest: linkDestBrowser, url: link, remote: remote}
			case "file":
				raw, line, _, ok := parseFileLink(link)
				if !ok {
					return linkPlan{}
				}
				return classifyFilePlan(raw, line, remote, true, forceExternal)
			default:
				if strings.Contains(link, "://") || scheme == "mailto" {
					return linkPlan{dest: linkDestExternal, url: link, remote: remote}
				}
			}
		}
	}

	// 2. Schemeless web address (e.g. docs.example.com/guide).
	// On a local pane, an existing local file at the same relative path wins.
	if web, isWeb := webURL(link); isWeb {
		if remote {
			return linkPlan{dest: linkDestBrowser, url: web, remote: true}
		}
		if _, exists := panePath(p, link); !exists {
			return linkPlan{dest: linkDestBrowser, url: web, remote: false}
		}
	}

	// 3. Plain file path.
	raw, line, isFileURL, ok := parseFileLink(link)
	if !ok {
		return linkPlan{}
	}
	return classifyFilePlan(raw, line, remote, isFileURL, forceExternal)
}

func classifyFilePlan(raw string, line int, remote, isFileURL, forceExternal bool) linkPlan {
	kind := previewKindForPath(raw)
	dest := linkDestExternal
	if kind != previewNone && !forceExternal {
		dest = linkDestPreview
	}
	return linkPlan{
		dest:        dest,
		previewKind: kind,
		rawPath:     raw,
		line:        line,
		remote:      remote,
		isFileURL:   isFileURL,
	}
}

func pathBaseAny(path string) string {
	trimmed := strings.TrimRight(path, `/\`)
	if trimmed == "" {
		return path
	}
	return trimmed[strings.LastIndexAny(trimmed, `/\`)+1:]
}

type mdDestKind int

const (
	mdDestIgnore mdDestKind = iota
	mdDestExternal
	mdDestUnsupported
	mdDestFile
)

// parseMarkdownAssetDest classifies a Markdown link or image destination.
// For mdDestFile, clean has any #fragment or ?query stripped and percent-
// encoded path segments unescaped.
func parseMarkdownAssetDest(dest string) (mdDestKind, string) {
	dest = strings.TrimSpace(dest)
	if dest == "" || strings.HasPrefix(dest, "#") {
		return mdDestIgnore, ""
	}
	if ui.SafeToOpen(dest) {
		return mdDestExternal, dest
	}
	// Reject non-HTTP(S)/mailto URI schemes (javascript:, data:, file:, etc.)
	// while preserving Windows drive letters like C:\dir\file.
	if u, err := url.Parse(dest); err == nil && len(u.Scheme) > 1 {
		return mdDestUnsupported, ""
	}
	p, _, _ := strings.Cut(dest, "#")
	p, _, _ = strings.Cut(p, "?")
	p = strings.TrimSpace(p)
	if p == "" {
		return mdDestIgnore, ""
	}
	if unescaped, err := url.PathUnescape(p); err == nil {
		p = unescaped
	}
	return mdDestFile, p
}

func (a *App) openPreviewMarkdownLink(pv *linkPreview, dest string) {
	kind, clean := parseMarkdownAssetDest(dest)
	switch kind {
	case mdDestExternal:
		a.openExternal(clean)
		return
	case mdDestIgnore, mdDestUnsupported:
		return
	}
	if pv == nil || clean == "" {
		return
	}
	if pv.isRemote() {
		if pv.originPane == nil || pv.originPane.host == nil {
			return
		}
		target := resolveRemoteRelative(pv.displayPath, clean)
		raw, line, isFileURL, ok := parseFileLink(target)
		if !ok {
			return
		}
		a.openRemoteFileLink(pv.originPane, classifyFilePlan(raw, line, true, isFileURL, false))
		return
	}
	if pv.localPath == "" {
		return
	}
	target := clean
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(pv.localPath), filepath.FromSlash(clean))
	}
	raw, line, isFileURL, ok := parseFileLink(target)
	if !ok {
		return
	}
	a.openLocalFileLink(pv.originPane, classifyFilePlan(raw, line, false, isFileURL, false))
}

func isWindowsRemotePath(p string) bool {
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return true
	}
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	return strings.Contains(p, `\`) && !strings.Contains(p, "/")
}

func cleanWindowsRemotePath(baseDir, rel string) string {
	prefix := ""
	rest := baseDir
	switch {
	case len(baseDir) >= 2 && baseDir[1] == ':':
		prefix = baseDir[:2]
		rest = baseDir[2:]
	case strings.HasPrefix(baseDir, `\\`):
		prefix = `\\`
		rest = baseDir[2:]
	}
	joined := strings.ReplaceAll(rest, `\`, "/") + "/" + strings.ReplaceAll(rel, `\`, "/")
	cleaned := path.Clean(joined)
	if prefix == `\\` {
		cleaned = strings.TrimPrefix(cleaned, "/")
	}
	return prefix + strings.ReplaceAll(cleaned, "/", `\`)
}

// resolveRemoteRelative resolves a relative Markdown link or image dest
// against the remote directory of displayPath without ever leaking a local
// Downloads path.
func resolveRemoteRelative(displayPath, dest string) string {
	if dest == "" {
		return ""
	}
	// Preserve absolute or home-relative remote links as-is.
	if strings.ContainsRune(`~/\`, rune(dest[0])) || (len(dest) > 1 && dest[1] == ':') {
		return dest
	}
	dir := remotePathDir(displayPath)
	if dir == "" {
		if isWindowsRemotePath(displayPath) {
			return strings.ReplaceAll(path.Clean(strings.ReplaceAll(dest, `\`, "/")), "/", `\`)
		}
		return path.Clean(strings.ReplaceAll(dest, `\`, "/"))
	}
	if isWindowsRemotePath(dir) {
		return cleanWindowsRemotePath(dir, dest)
	}
	normDest := strings.ReplaceAll(dest, `\`, "/")
	if dir == "~" {
		cleaned := path.Clean(normDest)
		if cleaned == "." {
			return "~"
		}
		return "~/" + cleaned
	}
	if rest, ok := strings.CutPrefix(dir, "~/"); ok {
		cleaned := path.Clean(rest + "/" + normDest)
		if cleaned == "." {
			return "~"
		}
		return "~/" + cleaned
	}
	return path.Clean(dir + "/" + normDest)
}

func remotePathDir(p string) string {
	trimmed := strings.TrimRight(p, `/\`)
	idx := strings.LastIndexAny(trimmed, `/\`)
	if idx < 0 {
		return ""
	}
	if idx == 0 {
		return trimmed[:1]
	}
	return trimmed[:idx]
}
