---
name: MOD-013
description: "WindRex preserves pre-reboot terminal screens, agent conversation metadata, and remote resume bars across host crashes and reboots by persisting throttled VT snapshots, guarding restored resume metadata from shell-init noise, restoring remote-host resume hints on desktop, and setting KillMode=process in Linux systemd units. Use when changing session crash recovery, layout stamping, resume hints, or Linux server systemd packaging."
metadata:
  created: "2026-12-07"
  updated: "2026-12-07"
---

# MOD-013: Reboot-resilient session recovery and conversation continuity

Status: Implemented.

This design extends [`REF-006`](REF-006-session-server.md) (Session Server), [`MOD-002`](MOD-002-projects.md) (Projects), and [`NET-006`](NET-006-headless-server.md) (Headless Server), and strengthens invariants 2 and 7 in [`invariants.md`](invariants.md).

## Problem

When a remote Linux host reboots or crashes (for example after an OOM freeze or power cycle), WindRex's journal (`internal/rex/journal.go`) already recreates every lost pane with the same session ID and working directory. In practice, however, users still lost their conversational context across reboots due to four gaps:

1. **Shell startup wiped saved `Prog`/`Args`/`AgentSession` before any client attached**: When `restorePane` spawns a fresh shell (`zsh`, `bash`, `fish`), shell initialization scripts (`.zshrc`, Oh My Zsh, Starship, `pyenv`, `direnv`) briefly run foreground child processes (`git`, `tput`, etc.). The 500 ms sampler saw `!now.Idle`, set `session.ran = true`, and 1 second later `Server.refresh()` saw `in.Idle && in.ran` and cleared `Prog`, `Args`, `AgentSession`, and `AgentConfigDir` on every restored pane in `layout.json`.
2. **Pre-reboot screen output vanished**: `restorePane` started every restored session with an empty terminal buffer, so users reconnecting from Desktop, iOS, or Web saw blank prompts with no record of what each pane had been doing before the reboot.
3. **Desktop never offered the Resume Bar for remote hosts**: `state.go` (`reconcile`) only populated `Pane.resume` for local panes (`s.Host == ""`). Remote panes (like a headless Linux server over Relay or Direct TLS) never showed the **Continue / Run** strip on startup or after reconnecting from a host reboot, and `resumeHintFor` only preserved an explicit conversation UUID for `claude` via `AgentSession` rather than also honoring explicit `--resume <uuid>` / `--conversation <uuid>` / `codex resume <uuid>` arguments.
4. **Linux systemd units lacked `KillMode=process`**: `packaging/linux/windrex-server.service` and `windrex-server.user.service` relied on systemd's default `KillMode=control-group`, risking child shells during `windrex-server server upgrade` in-place PID handoff.

## Goal

- Keep `Prog`, `Args`, `AgentSession`, and `AgentConfigDir` intact on restored panes until a client actually sends user input to the session.
- Persist bounded terminal screen snapshots on disk and replay them (with a clean normal-screen divider banner naming the last program/resume command) into restored panes on `restorePane`, so Desktop, iOS, Web, and CLI clients all recover pre-reboot output without any wire-protocol change.
- Offer the **Continue / Run** resume bar on Desktop for restored remote-host panes (both on initial load and when a running window reconnects after a remote host reboots), and honor explicit conversation UUIDs in saved agent arguments (`claude`, `agy`, `codex`).
- Add `KillMode=process` to the Linux systemd server service templates so automatic reboot recovery and in-place upgrades coexist safely.

## Non-goals

- Checkpointing and restoring live OS process memory (CRIU). Processes terminated by a host reboot cannot keep running across kernels.
- Auto-executing arbitrary commands or spawning all agents simultaneously on boot. Spawning many coding agents at boot risks repeating an OOM storm and violates invariant 7 (a restored pane starts at its shell prompt and offers the command/continue action).
- Changing `layout.jsonl`, `layout.json`, or wire-protocol schemas in any backward-incompatible way (`docs/irreversible.md`).

## Design

### 1. Guard restored session resume metadata against shell-init noise

In `internal/rex/session.go` and `internal/rex/journal.go`:

- Add in-memory flags `restored bool` and `userTyped bool` on `session` (and internal `CreateOptions.restored`).
- `restorePane` passes `restored: true` when recreating a lost session after a crash, stop, or reboot.
- `session.admit` (attached terminal stream) sets `userTyped = true` only when `a != nil && len(dropFocusReports(typed)) > 0` (excluding terminal query replies and focus-in/out reports). `session.inputProgram` (RPC `input`, `key`, `paste`, and Resume Bar clicks) sets `userTyped = true` when `len(dropFocusReports(p)) > 0`.
- `session.see(now)` only sets `s.ran = true` when `!s.restored || s.userTyped`.
- Consequently, shell startup subcommands in `.zshrc`/`.bashrc` never mark a restored pane as having run a user program, and `Server.stamp` preserves `n.Prog`, `n.Args`, `n.AgentSession`, and `n.AgentConfigDir` until the user actually types or clicks **Continue / Run**.

### 2. Bounded on-disk screen snapshots and reboot replay

In `internal/rex/snapshot_store.go`, `internal/rex/session.go`, `internal/rex/journal.go`, and `internal/rex/server.go`:

- Each live session sets `snapDirty = true` inside `session.emit` whenever PTY output is processed.
- A background loop on `Server` (`snapshotLoop`, default interval `15s`, stopped cleanly on `<-s.quit`) captures `vt.Snapshot()` for sessions with `snapDirty == true`, trims each snapshot to at most `128 KiB` via `trimSnapshot`, and writes it atomically (`*.tmp` + `os.Rename`, mode `0600`) to `<GOREX_DIR>/snapshots/<sid>.snap` (directory mode `0700`).
- On graceful server stop (`<-s.quit`), `Server` flushes any remaining dirty snapshots before exiting so clean reboots preserve the latest output as well.
- When a session ends normally and is pruned (`Server.ended`) or killed, its `.snap` file is removed. After `restoreLost` finishes on startup, orphan `.snap` files not belonging to any live or layout session are pruned.
- In `restorePane`, before spawning the restored shell, `Server` loads `<GOREX_DIR>/snapshots/<sid>.snap` (if present) and builds `CreateOptions.prelude`:
  - Normalizes alternate-screen transitions (`\x1b[?1049h`, `\x1b[?47h`, `\x1b[?1047h` → `\r\n`) so full-screen TUI conversations (e.g. Claude Code, Codex, agy) remain visible in normal scrollback instead of trapping the new shell inside the alternate screen.
  - Resets terminal attributes, mouse tracking, and bracketed paste, ensures cursor visibility, and appends a dim single-line divider:
    `── WindRex: restored after restart · previous output above ──` (with `· last: <summary>` when `n.Prog != ""`).
  - Feeds `o.prelude` into `ss.vt` via the existing `CreateOptions.prelude` mechanism, requiring zero wire-protocol or client changes for Desktop, iOS, and Web to display pre-reboot output.

### 3. Remote-host Resume Bar and exact UUID continuation on Desktop

In `state.go` and `resume.go`:

- Add `resumeNode *savedNode` on `Pane` to hold a remote pane's saved program metadata when the remote host's layout arrives before `SessionInfo.Shell` is populated (or while an existing open window reconciles a remote host that just rebooted).
- In `App.reconcile`:
  - For both newly created remote panes (`case s.Host != ""`) and existing kept remote panes whose remote layout carries `s.Prog != ""`: if the session is idle and `in.Shell != ""`, compute `p.resume = resumeHintFor(in.Shell, s)`; if idle without `in.Shell` yet, store `p.resumeNode = cloneSavedNode(s)`. If `s.Prog == ""`, clear `p.resumeNode`.
- In `App.take`:
  - When `!in.Idle`, clear both `p.resume` and `p.resumeNode`.
  - When `in.Idle && p.resume == nil && p.resumeNode != nil && in.Shell != ""`, populate `p.resume = resumeHintFor(in.Shell, p.resumeNode)` and clear `p.resumeNode`.
- In `resume.go`:
  - Extend `resumeHintFor` so explicit conversation UUIDs already present in `s.Args` (`--resume <uuid>`, `--conversation <uuid>`, or `codex resume <uuid>`) produce an exact-ID continue command for `claude`, `agy`, and `codex` instead of falling back to `--continue` / `--last`.

### 4. Linux systemd packaging

In `packaging/linux/windrex-server.user.service` and `packaging/linux/windrex-server.service`:

- Add `KillMode=process` under `[Service]` so `windrex-server server upgrade` (which forks a replacement `-server` process and exits the old PID) never causes systemd to kill active user shells or the newly handed-off server.

## Security

- Snapshot files are written under `<GOREX_DIR>/snapshots/` with `0700` directory permissions and `0600` file permissions, matching `layout.json` and `layout.jsonl`.
- Snapshot filenames validate `sid` against path separators and traversal (`!isSafeSessionID(sid)`) before touching disk.
- Saved snapshots are bounded to `128 KiB` per session to prevent unbounded disk growth.
- Resume commands continue to validate UUIDs (`rex.IsUUID`) and shell-quote all arguments (`rex.QuoterOf`) before offering any clickable command, and never auto-execute untrusted commands without user action.

## Tests

- `internal/rex/snapshot_store_test.go`:
  - Restored session survives shell-init child processes without clearing `Prog`/`Args`/`AgentSession`, then clears normally once real user input is sent.
  - Screen snapshot persistence, alternate-screen normalization, divider banner replay across crash/reboot (`restoreLost`), and cleanup on session exit + orphan pruning.
- `resume_test.go`:
  - Exact UUID continuation from explicit `--resume` / `--conversation` / `codex resume` arguments for `agy`, `codex`, and `claude`.
  - Remote-host pane receives `Pane.resume` both on initial layout load and on live reconnect after a remote host reboot, and clears it once a program runs.
- Existing invariants in `internal/rex/journal_test.go` (`TestCrashRestoresSessions`, `TestRestartRestoresSessions`, `TestJournalTornLine`) and `resume_test.go` (`TestRestoreOffersRun`, `TestRestoreOffersRunOfResumedSession`, `TestClaudeSessionRecorded`).
