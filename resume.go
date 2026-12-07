package main

import (
	"log"
	"strings"

	"github.com/egoist/mygo/ui"

	"gorex/internal/rex"
	"gorex/locales"
)

// resumeHint is what a pane's session ran when the layout was saved, for a
// pane whose session is lost: the command, as the pane's shell reads it,
// which one click types again, and for a coding agent, the command that
// continues its last conversation there.
type resumeHint struct {
	// cmd is the command line, quoted for the shell.
	cmd string
	// cont continues the agent's last conversation, "" for a program that
	// is no agent GoRex knows: the agent finds the conversation itself, or
	// for Claude Code, resumes the one the layout kept.
	cont string
}

// resumeHintFor is the hint for the program the layout saved of pane s,
// nil when no shell can run it again as it was: an unknown shell, or
// arguments one cannot take unquoted. shell is the pane's shell, its path.
func resumeHintFor(shell string, s *savedNode) *resumeHint {
	cmd, ok := resumeCommand(shell, s.Prog, s.Args)
	if !ok {
		return nil
	}
	cont := continueCommand(s.Prog)
	// Prefer an explicit conversation UUID: Claude Code's recorded
	// AgentSession, or an explicit UUID passed via --resume / --conversation /
	// "codex resume <uuid>" in the saved arguments, so multiple panes in the
	// same directory each resume their own conversation.
	// The layout is a file: an id that is no UUID is not typed.
	agent := rex.ShellName(s.Prog)
	var exe string
	if len(s.Args) > 0 {
		exe = s.Args[0]
	}
	switch agent {
	case "claude":
		id := s.AgentSession
		if !rex.IsUUID(id) {
			id, _ = explicitResumeUUID(s.Args, "--resume")
		}
		if rex.IsUUID(id) {
			if c, ok := rex.ClaudeResumeExe(shell, exe, id, s.AgentConfigDir); ok {
				cont = c
			}
		}
	case "agy":
		if id, flag := explicitResumeUUID(s.Args, "--conversation", "--resume"); rex.IsUUID(id) {
			if c, ok := resumeCommand(shell, "agy", []string{exeOrDefault(exe, "agy"), flag, id}); ok {
				cont = c
			}
		}
	case "codex":
		if id, ok := explicitCodexResumeUUID(s.Args); ok {
			if c, ok := resumeCommand(shell, "codex", []string{exeOrDefault(exe, "codex"), "resume", id}); ok {
				cont = c
			}
		}
	}
	return &resumeHint{cmd: cmd, cont: cont}
}

func exeOrDefault(exe, fallback string) string {
	if exe != "" {
		return exe
	}
	return fallback
}

// explicitResumeUUID finds a validated UUID passed after any of flags (either
// as "--flag <uuid>" or "--flag=<uuid>") in argv.
func explicitResumeUUID(args []string, flags ...string) (id, flag string) {
	for i := 1; i < len(args); i++ {
		a := args[i]
		for _, f := range flags {
			if a == f && i+1 < len(args) && rex.IsUUID(args[i+1]) {
				return args[i+1], f
			}
			if strings.HasPrefix(a, f+"=") {
				v := strings.TrimPrefix(a, f+"=")
				if rex.IsUUID(v) {
					return v, f
				}
			}
		}
	}
	return "", ""
}

// explicitCodexResumeUUID finds "codex resume <uuid>" in argv.
func explicitCodexResumeUUID(args []string) (string, bool) {
	for i := 1; i+1 < len(args); i++ {
		if args[i] == "resume" && rex.IsUUID(args[i+1]) {
			return args[i+1], true
		}
	}
	return "", false
}

// cloneSavedResume copies only the fields resumeHintFor reads from a savedNode.
func cloneSavedResume(s *savedNode) *savedNode {
	if s == nil || s.Prog == "" {
		return nil
	}
	return &savedNode{
		Prog:           s.Prog,
		Args:           append([]string(nil), s.Args...),
		AgentSession:   s.AgentSession,
		AgentConfigDir: s.AgentConfigDir,
	}
}

// applySavedResume updates p's resume bar state from a layout node s and the
// latest session info in (when hasInfo is true). Used for both local and
// remote-host panes across startup and live reconnects.
func applySavedResume(p *Pane, s *savedNode, in rex.SessionInfo, hasInfo bool) {
	if p == nil {
		return
	}
	if s == nil || s.Prog == "" {
		p.resumeNode = nil
		p.resumeDismissed = false
		return
	}
	if hasInfo && !in.Idle {
		p.resume = nil
		p.resumeNode = nil
		p.resumeDismissed = false
		return
	}
	if p.resumeDismissed {
		return
	}
	if hasInfo && in.Idle && in.Shell != "" {
		if p.resume == nil {
			p.resume = resumeHintFor(in.Shell, s)
		}
		p.resumeNode = nil
		return
	}
	// Remote layout arrived before session info/shell was polled; hold the
	// saved command so take() surfaces the resume strip on the first idle poll.
	p.resumeNode = cloneSavedResume(s)
}

// agentContinue is the command that continues a coding agent's last
// conversation, by the name of its program: the agent itself resolves which
// one that was, in the directory the pane starts in, so nothing has to know
// a conversation id.
var agentContinue = map[string]string{
	"claude": "claude --continue",
	"codex":  "codex resume --last",
	"omp":    "omp --continue",
	"pi":     "pi --continue",
	"agy":    "agy --continue",
}

// continueCommand is the continue command of the agent named name, "" for a
// program that is no agent here.
func continueCommand(name string) string {
	return agentContinue[rex.ShellName(name)]
}

// resumeCommand is argv as the shell at path reads it, "" for a shell the
// quoting does not know. prog names the program when the layout kept no
// arguments, as an inspection that found none.
func resumeCommand(shell, prog string, args []string) (string, bool) {
	if len(args) == 0 {
		if prog == "" {
			return "", false
		}
		args = []string{prog}
	}
	q := rex.QuoterOf(shell)
	if q == nil {
		return "", false
	}
	words := make([]string, 0, len(args))
	for _, a := range args {
		w, ok := q(a)
		if !ok {
			return "", false
		}
		words = append(words, w)
	}
	// PowerShell reads a quoted first word as a string, not a command: the
	// call operator runs it.
	if name := rex.ShellName(shell); (name == "pwsh" || name == "powershell") && words[0] != args[0] {
		words[0] = "& " + words[0]
	}
	return strings.Join(words, " "), true
}

// runResume types the pane's command into its shell, as the user asked by
// the click: the strip goes, and the command runs where the pane's session
// started.
func (a *App) runResume(p *Pane, cmd string) {
	if p.resume == nil || p.SID == "" || cmd == "" {
		return
	}
	p.resume = nil
	p.resumeNode = nil
	p.resumeDismissed = true
	if c := a.clientOf(p.host); c != nil {
		if err := c.Input(p.SID, []byte(cmd+"\r")); err != nil {
			log.Printf("running %q again: %v", cmd, err)
		}
	}
	a.focusReq = p
	a.changed()
}

// resumeBar is the strip over a restored pane's terminal: what the pane ran
// before its session was lost, and the button that runs it again.
func (a *App) resumeBar(c *ui.Context, k *colors, p *Pane) ui.Element {
	h := p.resume
	row := ui.Row(c.Key("resume")).Height(30).Shrink(0).Padding(0, 8).Gap(8).AlignItems(ui.Center).
		Background(k.hover).Radius(radiusS)
	row.Children(func() {
		ui.Text(c.Key("what"), locales.ResumeLastRun()).FontSize(fontSubhead).TextColor(k.textMuted).
			Shrink(0).SingleLine()
		ui.Text(c.Key("cmd"), h.cmd).Font(monoFamily()).FontSize(fontFootnote).TextColor(k.text.Alpha(0.8)).
			Grow(1).Shrink(1).MinWidth(0).SingleLine().Ellipsis("…").Tooltip(h.cmd)
		if h.cont != "" {
			if ui.Button(c.Key("continue"), locales.ResumeContinue()).Tooltip(locales.ResumeContinueTip()).Clicked() {
				a.runResume(p, h.cont)
			}
		}
		if ui.Button(c.Key("run"), locales.ResumeRun()).Tooltip(locales.ResumeRunTip()).Clicked() {
			a.runResume(p, h.cmd)
		}
		if ui.Button(c.Key("close"), "×").Tooltip(locales.ResumeDismiss()).Clicked() {
			p.resume = nil
			p.resumeNode = nil
			p.resumeDismissed = true
			a.changed()
		}
	})
	return row
}
