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
	// linkDestExternal opens files (local directly, remote after downloading
	// to Downloads with optional asset bundling) and non-HTTP schemes in an
	// external application.
	linkDestExternal
)

// linkPlan is the resolved routing decision for a single terminal link click.
type linkPlan struct {
	dest         linkDest
	url          string
	rawPath      string
	line         int
	remote       bool
	isFileURL    bool
	forceDefault bool
}

var markdownExts = map[string]bool{
	".md":       true,
	".markdown": true,
	".mdx":      true,
}

var htmlExts = map[string]bool{
	".html": true,
	".htm":  true,
}

// codeDocExts are Markdown, code, config, and plain-text extensions routed to
// the configured FileOpener (e.g. VS Code / Cursor / Zed) when set. HTML stays
// out of this set so rendered web pages open in the system default browser.
var codeDocExts = map[string]bool{
	".md":           true,
	".markdown":     true,
	".mdx":          true,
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
	".diff":         true,
	".patch":        true,
	".dockerfile":   true,
	".makefile":     true,
	".gitignore":    true,
	".editorconfig": true,
}

var codeDocNames = map[string]bool{
	"makefile":   true,
	"dockerfile": true,
	"readme":     true,
	"license":    true,
	"changelog":  true,
}

func isMarkdownPath(p string) bool {
	return markdownExts[strings.ToLower(filepath.Ext(p))]
}

func isHTMLPath(p string) bool {
	return htmlExts[strings.ToLower(filepath.Ext(p))]
}

// needsAssetBundle reports whether a remote file at p may reference relative
// local assets (images, stylesheets, scripts) that should be bundled alongside
// the downloaded document so external viewers render them intact.
func needsAssetBundle(p string) bool {
	return isMarkdownPath(p) || isHTMLPath(p)
}

// isCodeOrDocPath reports whether p should open in the user's configured
// FileOpener (code, Markdown, config, or plain text). Images, HTML, PDFs,
// folders, and binaries return false and always use the system default app.
func isCodeOrDocPath(p string) bool {
	if p == "" || strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(p))
	if codeDocExts[ext] {
		return true
	}
	if ext == "" {
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(p, `\`, "/")))
		return codeDocNames[base]
	}
	return false
}

// isUnsafeLocalPath reports whether path uses a Windows device, pipe, or
// redirector prefix that must never reach os.Stat or os.Open.
func isUnsafeLocalPath(p string) bool {
	if p == "" {
		return false
	}
	norm := strings.ReplaceAll(p, "/", `\`)
	for _, prefix := range []string{`\\.\`, `\\?\`, `\??\`, `\\;`} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	if _, ok := rex.VolumePath(p); !ok {
		return true
	}
	return false
}

// splitPathLine strips an optional :line or :line:col suffix from path and
// returns the cleaned path and 1-based line number (0 when absent).
func splitPathLine(p string) (string, int) {
	if m := linkLine.FindStringSubmatch(p); m != nil {
		line, _ := strconv.Atoi(strings.TrimPrefix(m[2], ":"))
		return m[1], line
	}
	return p, 0
}

// parseFileLink parses either a plain file path (with optional :line:col) or
// an OSC 8 file:// URI into a path, optional line number, and whether it came
// from a file:// URL.
func parseFileLink(link string) (p string, line int, isFileURL bool, ok bool) {
	if u, err := url.Parse(link); err == nil && strings.EqualFold(u.Scheme, "file") {
		fp := u.Path
		if len(fp) > 2 && fp[0] == '/' && fp[2] == ':' {
			fp = fp[1:]
		}
		if fp == "" {
			return "", 0, true, false
		}
		fp, line = splitPathLine(fp)
		return fp, line, true, fp != ""
	}
	if strings.Contains(link, "://") {
		return "", 0, false, false
	}
	fp, line := splitPathLine(link)
	return fp, line, false, fp != ""
}

// classifyLink decides where a clicked terminal link should go according to
// the DSK-011 rule matrix.
func classifyLink(p *Pane, link string, forceDefault bool) linkPlan {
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
				return linkPlan{
					dest:         linkDestExternal,
					rawPath:      raw,
					line:         line,
					remote:       remote,
					isFileURL:    true,
					forceDefault: forceDefault,
				}
			default:
				if strings.Contains(link, "://") || scheme == "mailto" {
					return linkPlan{dest: linkDestExternal, url: link, remote: remote, forceDefault: true}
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
	return linkPlan{
		dest:         linkDestExternal,
		rawPath:      raw,
		line:         line,
		remote:       remote,
		isFileURL:    isFileURL,
		forceDefault: forceDefault,
	}
}

func pathBaseAny(p string) string {
	trimmed := strings.TrimRight(p, `/\`)
	if trimmed == "" {
		return p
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

// parseMarkdownAssetDest classifies a Markdown or HTML asset destination.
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

// resolveRemoteRelative resolves a relative Markdown or HTML asset dest
// against the remote directory of displayPath without ever leaking a local
// Downloads path.
func resolveRemoteRelative(displayPath, dest string) string {
	if dest == "" {
		return ""
	}
	// Preserve absolute or home-relative remote paths as-is.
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
