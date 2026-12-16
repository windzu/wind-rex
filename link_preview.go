package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"gorex/locales"
)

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

// openLocalFile opens a local file on disk using the user's configured
// FileOpener (for code/Markdown/text when forceDefault is false) or the system
// default application. If launching the configured opener fails, it falls back
// to the system default application.
func (a *App) openLocalFile(localPath string, line int, forceDefault bool) {
	if localPath == "" {
		return
	}
	opener := strings.TrimSpace(prefs.FileOpener)
	if forceDefault || opener == "" || !isCodeOrDocPath(localPath) {
		a.openExternal(fileURL(localPath))
		return
	}
	name, args, useURL := externalOpenCmd(runtime.GOOS, exec.LookPath, os.Stat, opener, localPath, line)
	if useURL {
		a.openExternal(fileURL(localPath))
		return
	}
	if err := a.runExternalCmd(name, args); err != nil {
		log.Printf("gorex: open %q with %q failed (%v); falling back to system default", localPath, opener, err)
		a.openExternal(fileURL(localPath))
	}
}

func (a *App) runExternalCmd(name string, args []string) error {
	if a.openCmdHook != nil {
		return a.openCmdHook(name, args)
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// externalOpenCmd builds the argv to open localPath (optionally at 1-based
// line) in opener without invoking a shell. It returns useURL=true when the
// system default handler should be used instead.
func externalOpenCmd(
	goos string,
	lookPath func(string) (string, error),
	stat func(string) (os.FileInfo, error),
	opener, localPath string,
	line int,
) (name string, args []string, useURL bool) {
	opener = strings.TrimSpace(opener)
	if opener == "" {
		return "", nil, true
	}
	findCLI := func(bin string, darwinBundle string) string {
		if p, err := lookPath(bin); err == nil && p != "" {
			return p
		}
		if goos == "darwin" && darwinBundle != "" {
			if fi, err := stat(darwinBundle); err == nil && !fi.IsDir() {
				return darwinBundle
			}
		}
		return ""
	}
	target := localPath
	if line > 0 {
		target = fmt.Sprintf("%s:%d", localPath, line)
	}
	switch strings.ToLower(opener) {
	case "vscode", "code", "visual studio code":
		if bin := findCLI("code", "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"); bin != "" {
			if line > 0 {
				return bin, []string{"-g", target}, false
			}
			return bin, []string{localPath}, false
		}
		if goos == "darwin" {
			return "open", []string{"-a", "Visual Studio Code", localPath}, false
		}
		return "", nil, true
	case "cursor":
		if bin := findCLI("cursor", "/Applications/Cursor.app/Contents/Resources/app/bin/cursor"); bin != "" {
			if line > 0 {
				return bin, []string{"-g", target}, false
			}
			return bin, []string{localPath}, false
		}
		if goos == "darwin" {
			return "open", []string{"-a", "Cursor", localPath}, false
		}
		return "", nil, true
	case "zed":
		if bin := findCLI("zed", "/Applications/Zed.app/Contents/MacOS/cli"); bin != "" {
			return bin, []string{target}, false
		}
		if goos == "darwin" {
			return "open", []string{"-a", "Zed", localPath}, false
		}
		return "", nil, true
	}
	// Custom application name or executable path.
	if goos == "darwin" {
		if strings.HasSuffix(strings.ToLower(opener), ".app") {
			return "open", []string{"-a", opener, localPath}, false
		}
		if !strings.ContainsRune(opener, '/') {
			if bin, err := lookPath(opener); err == nil && bin != "" {
				return bin, []string{localPath}, false
			}
			return "open", []string{"-a", opener, localPath}, false
		}
	}
	return opener, []string{localPath}, false
}

// openLinkWith executes the DSK-011 rule matrix for link clicked in pane p.
// When forceDefault is true (Option+Cmd click), any custom FileOpener is
// bypassed and the system default application is used.
func (a *App) openLinkWith(p *Pane, link string, forceDefault bool) bool {
	plan := classifyLink(p, link, forceDefault)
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

	if plan.remote {
		return a.openRemoteFileLink(p, plan)
	}
	return a.openLocalFileLink(p, plan)
}

func (a *App) openLocalFileLink(p *Pane, plan linkPlan) bool {
	if isUnsafeLocalPath(plan.rawPath) {
		a.showLinkError(locales.PreviewUnsafePathTitle(), locales.PreviewUnsafePathDetail())
		return true
	}
	resolved, ok := resolvePath(p, plan.rawPath)
	if !ok {
		return false
	}
	if isUnsafeLocalPath(resolved) {
		a.showLinkError(locales.PreviewUnsafePathTitle(), locales.PreviewUnsafePathDetail())
		return true
	}

	fi, err := os.Stat(resolved)
	if err != nil {
		title := locales.PreviewUnreadableTitle()
		if errors.Is(err, fs.ErrNotExist) {
			title = locales.PreviewNotFoundTitle()
		}
		a.showLinkError(title, shortFSError(err))
		return true
	}

	if fi.IsDir() {
		a.openExternal(fileURL(resolved))
		return true
	}
	a.openLocalFile(resolved, plan.line, plan.forceDefault)
	return true
}

func (a *App) openRemoteFileLink(p *Pane, plan linkPlan) bool {
	hostLabel := p.host.label()
	if !transfersFiles(p) {
		a.showLinkError(locales.PreviewRemoteFailedTitle(), locales.PreviewRemoteUnsupported(hostLabel))
		return true
	}
	if p.host.current() == nil {
		a.showLinkError(locales.PreviewRemoteFailedTitle(), locales.PreviewRemoteOffline(hostLabel))
		return true
	}
	return a.downloadWith(p, plan)
}

func (a *App) showLinkError(title, detail string) {
	msg := title
	if detail != "" {
		msg = title + ": " + detail
	}
	a.err, a.errMsg, a.errNote = msg, nil, nil
	a.changed()
}

func shortFSError(err error) string {
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) && pe.Err != nil {
		return pe.Err.Error()
	}
	return err.Error()
}
