package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/egoist/mygo/ui/markdown/parser"

	"gorex/internal/rex"
)

const (
	// bundleMaxDocBytes caps Markdown/HTML document inspection for asset bundling (4 MB).
	bundleMaxDocBytes = 4 << 20
	// bundleMaxAssets caps the number of unique relative assets fetched per document.
	bundleMaxAssets = 32
	// bundleMaxAssetBytes caps each downloaded relative asset (20 MB).
	bundleMaxAssetBytes = 20 << 20
	// bundleMaxTotalBytes caps total bundled asset bytes per document (64 MB).
	bundleMaxTotalBytes = 64 << 20
	// bundleMaxFetches bounds concurrent GetFile calls while bundling.
	bundleMaxFetches = 4
)

var (
	htmlImgSrcRe = regexp.MustCompile(`(?is)<img\b[^>]*?\bsrc\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	htmlAssetRe  = regexp.MustCompile(`(?is)<(?:img|script|source)\b[^>]*?\bsrc\s*=\s*(?:"([^"]+)"|'([^']+)')|<link\b[^>]*?\bhref\s*=\s*(?:"([^"]+)"|'([^']+)')|<object\b[^>]*?\bdata\s*=\s*(?:"([^"]+)"|'([^']+)')`)
)

// bundleRemoteDocument inspects a downloaded remote Markdown or HTML file for
// relative asset references (images, stylesheets, scripts). When valid remote
// assets exist, it moves the document into a dedicated subfolder under
// downloadsDir, fetches and quarantines the assets alongside it (rewriting any
// parent-traversing or remote-absolute paths into _assets/), and returns the
// final document path. Plain documents with no fetched assets remain at
// downloadedPath.
func bundleRemoteDocument(
	ctx context.Context,
	c *rex.Client,
	sid, remotePath, downloadedPath, downloadsDir string,
) string {
	if !needsAssetBundle(remotePath) || c == nil {
		return downloadedPath
	}
	fi, err := os.Stat(downloadedPath)
	if err != nil || fi.IsDir() || fi.Size() == 0 || fi.Size() > bundleMaxDocBytes {
		return downloadedPath
	}
	data, err := os.ReadFile(downloadedPath)
	if err != nil || looksBinary(data) {
		return downloadedPath
	}
	docText := string(data)

	var rawDests []string
	if isMarkdownPath(remotePath) {
		rawDests = extractMarkdownAssets(docText)
	} else {
		rawDests = extractHTMLAssets(docText)
	}
	if len(rawDests) == 0 {
		return downloadedPath
	}

	type assetJob struct {
		raw        string
		clean      string
		remotePath string
	}
	var jobs []assetJob
	seenRaw := map[string]bool{}
	for _, raw := range rawDests {
		if seenRaw[raw] {
			continue
		}
		seenRaw[raw] = true
		kind, clean := parseMarkdownAssetDest(raw)
		if kind != mdDestFile || clean == "" {
			continue
		}
		rem := resolveRemoteRelative(remotePath, clean)
		if rem == "" || isUnsafeLocalPath(rem) {
			continue
		}
		jobs = append(jobs, assetJob{raw: raw, clean: clean, remotePath: rem})
		if len(jobs) >= bundleMaxAssets {
			break
		}
	}
	if len(jobs) == 0 {
		return downloadedPath
	}

	docName := filepath.Base(downloadedPath)
	stem := strings.TrimSuffix(docName, filepath.Ext(docName))
	if stem == "" {
		stem = "document"
	}
	bundleDir, err := uniqueBundleDir(downloadsDir, stem)
	if err != nil {
		return downloadedPath
	}
	targetDoc := filepath.Join(bundleDir, docName)
	if err := os.Rename(downloadedPath, targetDoc); err != nil {
		_ = os.Remove(bundleDir)
		return downloadedPath
	}

	var (
		wg        sync.WaitGroup
		sem       = make(chan struct{}, bundleMaxFetches)
		mu        sync.Mutex
		rewrites  = map[string]string{}
		fetched   int
		totalUsed atomic.Int64
	)

	for _, job := range jobs {
		wg.Add(1)
		go func(j assetJob) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			rc, ans, err := c.GetFile(ctx, sid, j.remotePath)
			if err != nil {
				return
			}
			defer rc.Close()
			if ans.Size > bundleMaxAssetBytes {
				return
			}
			buf, err := io.ReadAll(io.LimitReader(rc, bundleMaxAssetBytes+1))
			if err != nil || int64(len(buf)) > bundleMaxAssetBytes {
				return
			}
			if totalUsed.Add(int64(len(buf))) > bundleMaxTotalBytes {
				return
			}

			rel, inTree := safeBundleRelPath(j.clean, docName)
			var localDest, rewriteTo string
			if inTree {
				localDest = filepath.Join(bundleDir, filepath.FromSlash(rel))
				if !isInsideDir(bundleDir, localDest) {
					inTree = false
				}
			}
			if !inTree {
				sum := sha256.Sum256([]byte(j.remotePath))
				base := sanitizeAssetBase(pathBaseAny(j.remotePath))
				rewriteTo = "_assets/" + hex.EncodeToString(sum[:4]) + "-" + base
				localDest = filepath.Join(bundleDir, filepath.FromSlash(rewriteTo))
				if !isInsideDir(bundleDir, localDest) {
					return
				}
			}
			if err := os.MkdirAll(filepath.Dir(localDest), 0o700); err != nil {
				return
			}
			if err := os.WriteFile(localDest, buf, 0o600); err != nil {
				return
			}
			_ = quarantine(localDest)

			mu.Lock()
			fetched++
			if rewriteTo != "" {
				rewrites[j.raw] = rewriteTo
			}
			mu.Unlock()
		}(job)
	}
	wg.Wait()

	if fetched == 0 {
		// Nothing bundled: restore original flat Downloads path and remove empty folder.
		if err := os.Rename(targetDoc, downloadedPath); err == nil {
			_ = os.RemoveAll(bundleDir)
			return downloadedPath
		}
		return targetDoc
	}

	if len(rewrites) > 0 {
		updated := rewriteAssetRefs(docText, rewrites)
		if updated != docText {
			if err := os.WriteFile(targetDoc, []byte(updated), 0o600); err == nil {
				_ = quarantine(targetDoc)
			}
		}
	}
	return targetDoc
}

// extractMarkdownAssets collects every image destination in a Markdown document
// (both Markdown AST images and embedded HTML <img> tags).
func extractMarkdownAssets(text string) []string {
	var out []string
	doc := parser.Parse(text)
	for i := range doc.Len() {
		for _, in := range doc.Inlines(i) {
			if in.Kind == parser.Image && in.Dest != "" {
				out = append(out, in.Dest)
			}
		}
	}
	for _, m := range htmlImgSrcRe.FindAllStringSubmatch(text, -1) {
		if s := firstNonEmpty(m[1], m[2]); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// extractHTMLAssets collects relative src/href/data asset references in HTML.
func extractHTMLAssets(text string) []string {
	var out []string
	for _, m := range htmlAssetRe.FindAllStringSubmatch(text, -1) {
		if s := firstNonEmpty(m[1:]...); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// safeBundleRelPath returns a cleaned relative slash path when clean stays
// strictly inside the bundle root without escaping via ".." or colliding with
// docName.
func safeBundleRelPath(clean, docName string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(clean), `\`, "/")
	if norm == "" || strings.HasPrefix(norm, "/") || strings.HasPrefix(norm, "~") || (len(norm) >= 2 && norm[1] == ':') {
		return "", false
	}
	c := path.Clean(norm)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, "/") || c == docName {
		return "", false
	}
	return c, true
}

// isInsideDir reports whether target lies strictly inside root.
func isInsideDir(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func sanitizeAssetBase(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "asset"
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		return "asset"
	}
	return s
}

func uniqueBundleDir(parent, stem string) (string, error) {
	stem = sanitizeAssetBase(stem)
	for i := 0; i < 1000; i++ {
		name := stem
		if i > 0 {
			name = fmt.Sprintf("%s (%d)", stem, i)
		}
		dir := filepath.Join(parent, name)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return dir, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("could not create bundle directory in %s", parent)
}

// rewriteAssetRefs updates Markdown link targets and HTML attribute values for
// assets that were relocated into _assets/.
func rewriteAssetRefs(doc string, rewrites map[string]string) string {
	out := doc
	for raw, dst := range rewrites {
		// Markdown image/link syntax: (raw), (<raw>), (raw "title")
		out = strings.ReplaceAll(out, "("+raw+")", "("+dst+")")
		out = strings.ReplaceAll(out, "(<"+raw+">)", "("+dst+")")
		out = strings.ReplaceAll(out, "("+raw+" ", "("+dst+" ")
		// HTML attributes: ="raw", ='raw'
		out = strings.ReplaceAll(out, `="`+raw+`"`, `="`+dst+`"`)
		out = strings.ReplaceAll(out, `='`+raw+`'`, `='`+dst+`'`)
	}
	return out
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
