//go:build darwin || linux

package rex

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"gorex/internal/layout"
)

func TestSafeSessionID(t *testing.T) {
	for _, ok := range []string{"a1b2c3d4e5f6", "sess-1_2", "ABCDEF01"} {
		if !isSafeSessionID(ok) {
			t.Errorf("isSafeSessionID(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", ".", "..", "../etc/passwd", "a/b", `a\b`, "a.b", "a b"} {
		if isSafeSessionID(bad) {
			t.Errorf("isSafeSessionID(%q) = true, want false", bad)
		}
	}
}

func TestNormalizeAltScreenAndBuildRestoredPrelude(t *testing.T) {
	raw := []byte("line-before\r\n\x1b[?1049hTUI conversation line\x1b[?1049l")
	prelude := buildRestoredPrelude(raw, &layout.Node{
		Prog: "agy",
		Args: []string{"agy", "--resume", "83224b08-b9c3-4041-aa78-b72822b946d8"},
	})
	if bytes.Contains(prelude, []byte("\x1b[?1049h")) || bytes.Contains(prelude, []byte("\x1b[?1049l")) {
		t.Fatalf("prelude still contains alt-screen escape: %q", prelude)
	}
	s := string(prelude)
	if !strings.Contains(s, "line-before") || !strings.Contains(s, "TUI conversation line") {
		t.Errorf("prelude lost pre-reboot lines: %q", s)
	}
	if !strings.Contains(s, "WindRex: restored after restart") || !strings.Contains(s, "agy --resume 83224b08-b9c3-4041-aa78-b72822b946d8") {
		t.Errorf("prelude missing restore banner / last command: %q", s)
	}
	if !strings.Contains(s, "\x1b[?25h") || !strings.Contains(s, "\x1b[?1000l") {
		t.Errorf("prelude missing cursor/mouse reset: %q", s)
	}
}

func TestRestoredSessionIgnoresShellInitNoiseUntilUserTypes(t *testing.T) {
	ss := &session{id: "restored1", restored: true, changed: func() {}}
	// Simulate shell startup child process (.zshrc running git/tput), then back to idle.
	ss.mu.Lock()
	ss.see(SessionInfo{PID: 100, Foreground: 200, Idle: false, Program: "git"})
	ss.see(SessionInfo{PID: 100, Foreground: 100, Idle: true, Program: "zsh"})
	ss.mu.Unlock()

	in, sampled := ss.facts()
	if !sampled {
		t.Fatal("expected sampled=true")
	}
	if in.ran {
		t.Fatalf("restored session marked ran=true from shell-init noise before user input")
	}

	// Simulate stamping layout.Node: saved Prog/Args/AgentSession must survive.
	srv := &Server{sessions: map[string]*session{"restored1": ss}}
	node := &layout.Node{
		SID:          "restored1",
		Dir:          "/tmp",
		Prog:         "claude",
		Args:         []string{"claude"},
		AgentSession: "83224b08-b9c3-4041-aa78-b72822b946d8",
	}
	srv.stamp(node, nil)
	if node.Prog != "claude" || node.AgentSession != "83224b08-b9c3-4041-aa78-b72822b946d8" {
		t.Fatalf("stamp wiped saved resume metadata on shell-init noise: %+v", node)
	}

	// Once real user input arrives, running a program and returning idle clears old metadata.
	ss.mu.Lock()
	ss.userTyped = true
	ss.see(SessionInfo{PID: 100, Foreground: 300, Idle: false, Program: "ls"})
	ss.see(SessionInfo{PID: 100, Foreground: 100, Idle: true, Program: "zsh"})
	ss.mu.Unlock()

	in, _ = ss.facts()
	if !in.ran {
		t.Fatal("expected ran=true after user input and foreground command")
	}
	srv.stamp(node, nil)
	if node.Prog != "" || node.AgentSession != "" {
		t.Fatalf("expected stamp to clear old Prog after user ran a command: %+v", node)
	}
}

func TestCrashRestoresScreenSnapshotAndPrunesOrphans(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOREX_DIR", dir)
	t.Setenv("GOREX_SNAPSHOT_INTERVAL_MS", "50")

	c, h := connectTest(t)
	one, err := c.Create(CreateOptions{Command: []string{"/bin/sh"}, Dir: dir, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	l := testLayout(&layout.Node{
		SID:  one.ID,
		Dir:  dir,
		Cols: 80,
		Rows: 24,
	})
	if err := c.SetLayout(l); err != nil {
		t.Fatal(err)
	}

	marker := "PRE_REBOOT_CONVERSATION_MARKER_42"
	if err := c.Input(one.ID, []byte("echo "+marker+"\r")); err != nil {
		t.Fatal(err)
	}
	// Wait until the marker is persisted to the session's snapshot file.
	snapPath := filepath.Join(dir, snapshotsSubdir, one.ID+".snap")
	deadline := time.Now().Add(4 * time.Second)
	for {
		if b, err := os.ReadFile(snapPath); err == nil && bytes.Contains(b, []byte(marker)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snapshot %s never captured marker %q", snapPath, marker)
		}
		time.Sleep(30 * time.Millisecond)
	}

	// Plant an orphan snapshot file to verify startup pruning.
	orphanPath := filepath.Join(dir, snapshotsSubdir, "deadbeef0000.snap")
	if err := os.WriteFile(orphanPath, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate crash (SIGKILL server without stop record) and stamp saved Prog
	// onto layout.json as a running agent would have before the crash.
	c.Close()
	if err := syscall.Kill(h.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitStopped(t)

	if b, err := os.ReadFile(filepath.Join(dir, "layout.json")); err == nil && json.Valid(b) {
		var st layout.Store
		if json.Unmarshal(b, &st) == nil {
			for i := range st.Sessions {
				for j := range st.Sessions[i].Tabs {
					for _, r := range st.Sessions[i].Tabs[j].Roots() {
						for _, leaf := range layout.Leaves(r) {
							if leaf.SID == one.ID {
								leaf.Prog = "agy"
								leaf.Args = []string{"agy", "--resume", "83224b08-b9c3-4041-aa78-b72822b946d8"}
							}
						}
					}
				}
			}
			if nb, err := json.Marshal(&st); err == nil {
				_ = os.WriteFile(filepath.Join(dir, "layout.json"), nb, 0o600)
			}
		}
	}

	next, _ := connectTest(t)
	var screen string
	deadline = time.Now().Add(5 * time.Second)
	for {
		capRes, err := next.Capture(one.ID, 64<<10)
		screen = string(capRes.Screen)
		if err == nil && strings.Contains(screen, marker) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("restored session capture missing pre-reboot marker %q; got err=%v screen=%q", marker, err, screen)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(screen, "WindRex: restored after restart") {
		t.Errorf("restored capture missing divider banner: %q", screen)
	}
	if !strings.Contains(screen, "agy --resume 83224b08-b9c3-4041-aa78") || !strings.Contains(screen, "b72822b946d8") {
		t.Errorf("restored capture missing last command in banner: %q", screen)
	}

	// Orphan snapshot should be pruned once restoreLost completes.
	deadline = time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(orphanPath); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("orphan snapshot %s was not pruned on startup", orphanPath)
		}
		time.Sleep(30 * time.Millisecond)
	}
}
