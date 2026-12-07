//go:build darwin || linux || windows

package rex

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gorex/internal/layout"
)

const (
	// maxPersistedSnapshot bounds one session's on-disk crash-recovery screen
	// snapshot (128 KiB), matching trimSnapshot's byte budget model.
	maxPersistedSnapshot = 128 << 10
	// snapshotsSubdir holds per-session ANSI screen snapshots under GOREX_DIR.
	snapshotsSubdir = "snapshots"
)

// snapshotSaveInterval controls how often Server flushes dirty session screen
// snapshots to disk. Overridden in tests for fast deterministic runs.
var snapshotSaveInterval = newDuration(15 * time.Second)

// isSafeSessionID reports whether sid is a safe single-segment filename stem
// for snapshot storage (hex or alphanumeric/hyphen/underscore, no separators).
func isSafeSessionID(sid string) bool {
	if sid == "" || len(sid) > 128 || sid == "." || sid == ".." {
		return false
	}
	for i := 0; i < len(sid); i++ {
		c := sid[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func (s *Server) snapshotsDir() string {
	return filepath.Join(cmp.Or(s.dir, Dir()), snapshotsSubdir)
}

func (s *Server) snapshotPath(sid string) (string, bool) {
	if !isSafeSessionID(sid) {
		return "", false
	}
	return filepath.Join(s.snapshotsDir(), sid+".snap"), true
}

// snapshotLoop periodically persists dirty session screens until s.quit closes.
func (s *Server) snapshotLoop() {
	interval := snapshotSaveInterval.get()
	if raw := os.Getenv("GOREX_SNAPSHOT_INTERVAL_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			interval = time.Duration(ms) * time.Millisecond
		}
	}
	if interval <= 0 {
		interval = 15 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			s.saveDirtySnapshots()
		}
	}
}

// saveDirtySnapshots flushes every live session whose terminal output changed
// since its last persisted snapshot.
func (s *Server) saveDirtySnapshots() {
	s.mu.Lock()
	live := make([]*session, 0, len(s.sessions))
	for _, ss := range s.sessions {
		live = append(live, ss)
	}
	s.mu.Unlock()
	for _, ss := range live {
		s.saveSessionSnapshot(ss)
	}
}

func (s *Server) saveSessionSnapshot(ss *session) {
	path, ok := s.snapshotPath(ss.id)
	if !ok {
		return
	}
	ss.mu.Lock()
	if !ss.snapDirty || ss.vt == nil {
		ss.mu.Unlock()
		return
	}
	var snap []byte
	rows := ss.rows
	if ss.exited {
		snap = bytes.Clone(ss.screen)
	} else {
		snap = ss.vt.Snapshot()
	}
	ss.snapDirty = false
	ss.mu.Unlock()

	if len(snap) == 0 {
		return
	}
	snap, _ = trimSnapshot(snap, rows, maxPersistedSnapshot)
	if len(snap) == 0 {
		return
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, snap, 0o600); err != nil {
		_ = os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
}

func (s *Server) removeSessionSnapshot(sid string) {
	if path, ok := s.snapshotPath(sid); ok {
		_ = os.Remove(path)
	}
}

// pruneOrphanSnapshots removes persisted snapshots that belong to neither a
// live session nor a pane in the server's current layout.
func (s *Server) pruneOrphanSnapshots() {
	dir := s.snapshotsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keep := map[string]bool{}
	s.mu.Lock()
	for id := range s.sessions {
		keep[id] = true
	}
	raw := bytes.Clone(s.layout)
	s.mu.Unlock()
	st := layout.Parse(raw)
	for i := range st.Sessions {
		for _, tab := range st.Sessions[i].Tabs {
			for _, r := range tab.Roots() {
				for _, leaf := range layout.Leaves(r) {
					if leaf.Host == "" && leaf.SID != "" {
						keep[leaf.SID] = true
					}
				}
			}
		}
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".snap") {
			continue
		}
		sid := strings.TrimSuffix(name, ".snap")
		if !keep[sid] {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// restoredPrelude loads any persisted pre-reboot screen snapshot for node n and
// returns bytes ready to feed into the restored session's VT before the fresh
// shell starts: normalized out of alternate-screen mode, terminal modes reset,
// and followed by a subtle divider banner. Returns nil when no snapshot exists.
func (s *Server) restoredPrelude(n *layout.Node) []byte {
	path, ok := s.snapshotPath(n.SID)
	if !ok {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if len(raw) > maxPersistedSnapshot {
		raw, _ = trimSnapshot(raw, max(n.Rows, 24), maxPersistedSnapshot)
	}
	return buildRestoredPrelude(raw, n)
}

// buildRestoredPrelude normalizes a saved ANSI screen snapshot so full-screen
// TUI content remains visible in normal scrollback and the restored shell
// begins cleanly in normal screen mode with cursor visible and modes reset.
func buildRestoredPrelude(snap []byte, n *layout.Node) []byte {
	body := normalizeAltScreenForReplay(snap)
	// Reset SGR, ensure normal screen + cursor visible, disable mouse tracking
	// and bracketed paste before printing the divider line.
	const resetModes = "\x1b[0m\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l"
	label := restoreBannerLabel(n)
	var divider string
	if label != "" {
		divider = fmt.Sprintf("\r\n%s\x1b[2m── WindRex: restored after restart · last: %s ──\x1b[0m\r\n", resetModes, label)
	} else {
		divider = fmt.Sprintf("\r\n%s\x1b[2m── WindRex: restored after restart · previous screen above ──\x1b[0m\r\n", resetModes)
	}
	out := make([]byte, 0, len(body)+len(divider))
	out = append(out, body...)
	out = append(out, divider...)
	return out
}

// normalizeAltScreenForReplay converts alternate-screen entry sequences into
// line breaks and drops alternate-screen exit sequences so both scrollback and
// the final TUI frame remain visible above the fresh prompt in normal mode.
func normalizeAltScreenForReplay(snap []byte) []byte {
	out := bytes.Clone(snap)
	for _, enter := range [][]byte{
		[]byte("\x1b[?1049h"),
		[]byte("\x1b[?1047h"),
		[]byte("\x1b[?47h"),
	} {
		out = bytes.ReplaceAll(out, enter, []byte("\r\n"))
	}
	for _, leave := range [][]byte{
		[]byte("\x1b[?1049l"),
		[]byte("\x1b[?1047l"),
		[]byte("\x1b[?47l"),
	} {
		out = bytes.ReplaceAll(out, leave, nil)
	}
	return out
}

func restoreBannerLabel(n *layout.Node) string {
	if n == nil || n.Prog == "" {
		return ""
	}
	if len(n.Args) > 0 {
		s := strings.Join(n.Args, " ")
		if len(s) > 72 {
			s = s[:69] + "..."
		}
		return sanitizeBanner(s)
	}
	return sanitizeBanner(n.Prog)
}

func sanitizeBanner(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	return b.String()
}
