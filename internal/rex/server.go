//go:build darwin || linux || windows

package rex

import (
	"bufio"
	"bytes"
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Server owns the sessions.
type Server struct {
	// uses are the notes of input of the sessions (used).
	uses       uses
	mu         sync.Mutex
	sessions   map[string]*session
	order      []string
	layout     json.RawMessage
	layoutRev  uint64
	layoutFile sync.Mutex
	hostTheme  *Theme
	started    time.Time
	host       HostInfo
	// machine is MachineID, set before the server serves.
	machine  string
	hostDone chan struct{}
	ln       net.Listener
	lock     *os.File
	exe      string
	exeTime  time.Time
	controls int
	idleFrom time.Time
	quit     chan struct{}
	quitOnce sync.Once
	// stopReason is why the server stops, as the journal records it; "" is
	// a run that did not stop, a crash.
	stopReason string
	// stopping tells that the run is ending: a layout that comes then is
	// not kept, which would say the run did not stop.
	stopping bool
	// journal keeps the layouts of this run, and how it ends.
	journal *journal
	// ops is held by the ops that add or end sessions, and an upgrade
	// takes it alone; acceptMu holds Accept while an upgrade stops it.
	ops      sync.RWMutex
	acceptMu sync.Mutex
	// applyMu makes the changes of the layout the server makes itself
	// (apply) one at a time.
	applyMu sync.Mutex
	// kept are the control connections kept alive (Request.Keepalive), by
	// Hello.Conn, with the connections attached through them.
	kept map[string]*keptConn
	// cmds are the layout commands clients asked for (LayoutCommand), in
	// order, which the app has not taken; taken are those it took, by id.
	// cmdWake closes as one comes; takers counts the app's takes waiting,
	// and desks the connections open that took commands, the app's: while
	// one is, a command waits for its next take.
	cmdMu   sync.Mutex
	cmds    []*layoutCmd
	taken   map[int64]*layoutCmd
	cmdWake chan struct{}
	takers  int
	desks   int
	nextCmd int64
	// subs are the control connections that subscribed, told of each
	// change (notify).
	subMu sync.Mutex
	subs  map[*subscriber]struct{}
	// promptMu guards the questions a config action asks: prompts are the
	// open ones by their per-connection call ID, and promptSeq numbers
	// them (docs/MOD-009-client-prompts.md). It also guards each
	// subscriber's prompts and busy flags.
	promptMu  sync.Mutex
	prompts   map[string]*promptPlace
	promptSeq int64
	// portsClock, when a test sets it, replaces the scan's timings.
	portsClock *portsTiming
	// ports is the scan of each session's listening sockets, and the
	// changes the subscribers have not been told of yet.
	portsMu     sync.Mutex
	ports       map[string]*portsScan
	portsEvents map[string]PortsResult
	// puts are the partials the puts of this run opened, by path, and the
	// peer of each, until it is finished or aborted: an abort after the
	// session ended takes only these.
	puts sync.Map
	// finished are the puts of this run that finished lately, by the path
	// of their partial (finishedPut): a try again of the same drop, whose
	// answer was lost, learns where its file went.
	finished sync.Map
	// linksFile is teleports.json, in Dir when "", and home the home
	// directory, the user's when "": a test's servers, in one process,
	// keep one each. dir is the directory the server keeps its layout in,
	// Dir as it was when it started; Dir when "".
	linksFile, home, dir string
	// sessUser is the user the sessions run as, when they are not the
	// server's own (EnvSessionUser): nil runs them as the server does.
	sessUser *sessionUser
	// refreshDue tells that a refresh of the layout's facts is to come
	// (refresh); restoring are the sessions restoreLost is to start, each
	// closing once it tried.
	refreshDue atomic.Bool
	restoring  map[string]chan struct{}
	// voices are the sessions' voices (Voice), by session; voiceWake
	// closes as one begins, and voiceGets counts the gets of a session
	// that wait for one or send it.
	voiceMu   sync.Mutex
	voices    map[string]*voice
	voiceWake chan struct{}
	voiceGets map[string]int
}

// layoutCmd is a command waiting for the app's answer, done.
type layoutCmd struct {
	LayoutCommand
	done chan LayoutCommand
}

// commandWait is how long a layout command waits for the app to make it,
// and takeWait how long the app's take waits for one.
var (
	commandWait = newDuration(CommandTimeout)
	takeWait    = newDuration(10 * time.Second)
)

// command makes c: a change of the layout the server makes itself
// (apply); an action, config.reload or a teleport it asks the app for, and
// returns its answer: Code tells why it did not make it, when it did not
// answer in time; it may make it still.
func (s *Server) command(c LayoutCommand) LayoutCommand {
	if applies(c) {
		return s.apply(c)
	}
	s.cmdMu.Lock()
	if s.desks == 0 {
		s.cmdMu.Unlock()
		return LayoutCommand{ID: c.ID, Code: "desktop_unavailable", Error: "no GoRex window is open"}
	}
	s.nextCmd++
	c.ID = s.nextCmd
	lc := &layoutCmd{c, make(chan LayoutCommand, 1)}
	s.cmds = append(s.cmds, lc)
	if s.cmdWake != nil {
		close(s.cmdWake)
		s.cmdWake = nil
	}
	s.cmdMu.Unlock()
	select {
	case res := <-lc.done:
		return res
	case <-time.After(commandWait.get()):
	}
	s.cmdMu.Lock()
	s.cmds = slices.DeleteFunc(s.cmds, func(x *layoutCmd) bool { return x == lc })
	delete(s.taken, c.ID)
	s.cmdMu.Unlock()
	return LayoutCommand{Code: "layout_timeout", Error: "GoRex did not apply the change in time; it may still appear"}
}

// take returns the first layout command waiting, after waiting takeWait
// at most for one; nil when none came, or once gone closes, as the
// connection of the take does: a take of no one counts no more.
func (s *Server) take(gone <-chan struct{}) *LayoutCommand {
	timeout := time.After(takeWait.get())
	s.cmdMu.Lock()
	s.takers++
	defer func() {
		s.takers--
		s.cmdMu.Unlock()
	}()
	for {
		select {
		case <-gone:
			return nil
		default:
		}
		if len(s.cmds) > 0 {
			break
		}
		if s.cmdWake == nil {
			s.cmdWake = make(chan struct{})
		}
		wake := s.cmdWake
		s.cmdMu.Unlock()
		select {
		case <-wake:
		case <-gone:
		case <-timeout:
			s.cmdMu.Lock()
			return nil
		}
		s.cmdMu.Lock()
	}
	lc := s.cmds[0]
	s.cmds = s.cmds[1:]
	if s.taken == nil {
		s.taken = map[int64]*layoutCmd{}
	}
	s.taken[lc.ID] = lc
	return &lc.LayoutCommand
}

// commandDone gives the answer the app made to a command it took.
func (s *Server) commandDone(c LayoutCommand) {
	s.cmdMu.Lock()
	lc := s.taken[c.ID]
	delete(s.taken, c.ID)
	s.cmdMu.Unlock()
	if lc != nil {
		lc.done <- c
	}
}

// settled waits for the change of the layout the server makes, if any:
// a read after a command sees its change.
func (s *Server) settled() {
	s.applyMu.Lock()
	s.applyMu.Unlock()
}

// keptConn is a control connection kept alive, conn, of peer (remote
// client's key, "" for local), and the connections attached through it,
// which close with it: only the same peer's may.
type keptConn struct {
	id       string
	conn     net.Conn
	peer     string
	mu       sync.Mutex
	attached map[net.Conn]struct{}
	gone     bool
}

// keepaliveTimeout is how long a control connection kept alive may send
// nothing before the server drops it, and the sessions attached through
// it: a peer gone without closing them, over a network that dropped or
// a NAT that forgot it, leaves them open, and only silence tells.
var keepaliveTimeout = newDuration(30 * time.Second)

// writeTimeout is how long a remote connection may take to take any of
// what the server writes it before the server drops it: a peer gone
// takes nothing.
var writeTimeout = newDuration(30 * time.Second)

// keep keeps a control connection alive, of peer, under a new id.
func (s *Server) keep(conn net.Conn, peer string) *keptConn {
	k := &keptConn{id: newID(), conn: conn, peer: peer, attached: map[net.Conn]struct{}{}}
	s.mu.Lock()
	if s.kept == nil {
		s.kept = map[string]*keptConn{}
	}
	s.kept[k.id] = k
	s.mu.Unlock()
	return k
}

// unkeep forgets a control connection gone, closes the connections
// attached through it, and unlocks the sizes it locked.
func (s *Server) unkeep(k *keptConn) {
	s.mu.Lock()
	delete(s.kept, k.id)
	all := make([]*session, 0, len(s.sessions))
	for _, ss := range s.sessions {
		all = append(all, ss)
	}
	s.mu.Unlock()
	for _, ss := range all {
		ss.releaseSize(k.conn)
	}
	k.mu.Lock()
	k.gone = true
	conns := k.attached
	k.attached = nil
	k.mu.Unlock()
	for c := range conns {
		c.Close()
	}
}

// bind attaches conn through the control connection id; false when that
// is gone.
func (s *Server) bind(id string, conn net.Conn, peer string) (*keptConn, bool) {
	s.mu.Lock()
	k := s.kept[id]
	s.mu.Unlock()
	if k == nil || k.peer != peer {
		return nil, false // another's: its sessions answer queries
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.gone {
		return nil, false
	}
	k.attached[conn] = struct{}{}
	return k, true
}

func (k *keptConn) unbind(conn net.Conn) {
	k.mu.Lock()
	delete(k.attached, conn)
	k.mu.Unlock()
}

// OnServe, when set, runs beside each server once it listens, until stop
// closes, after an upgrade too: the Rex API gateway (internal/rexapi),
// which this package cannot import.
var OnServe func(stop <-chan struct{})

// idleTimeout is how long a server with no sessions and no app waits
// before it exits.
const idleTimeout = 10 * time.Minute

// Serve runs the server until it is shut down: it returns an error at
// once when another server already runs.
func Serve() error {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sessUser, err := sessionUserFromEnv()
	if err != nil {
		return err
	}
	if err := EnsureCLI(); err != nil {
		log.Printf("rex: the gorex command: %v", err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "server.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := lockFile(lock); err != nil {
		return errors.New("rex: a server already runs")
	}
	defer lock.Close()
	// The lock of a server that upgrades on Windows is free for a moment
	// once the server that handed over exits; the next one already
	// listens.
	if c, err := net.Dial("unix", SocketPath()); err == nil {
		c.Close()
		return errors.New("rex: a server already runs")
	}
	ln, err := listenSocket()
	if err != nil {
		return err
	}
	s := newServer(ln, lock)
	s.setSessionUser(sessUser)
	// The journal is read before this run records its start: what it kept
	// of the run before this one tells whether that one stopped, and which
	// layout it had last.
	entries := readJournal()
	s.journal = openJournal()
	defer s.journal.close()
	if b, err := os.ReadFile(filepath.Join(dir, "layout.json")); err == nil && json.Valid(b) {
		s.layout = b
	} else if b := lastLayout(entries); len(b) > 0 {
		s.layout = b
		log.Print("rex: the layout is the last the journal kept")
	}
	s.journal.started()
	s.migrateLayout()
	// The sessions of the layout's panes start again once it listens: an
	// attach to one waits for its own.
	go s.restoreLost(journalOwners(entries), s.lostPanes())
	return s.serve()
}

// listenSocket listens on SocketPath, in place of what is there.
func listenSocket() (net.Listener, error) {
	sock := SocketPath()
	os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	os.Chmod(sock, 0o600)
	return ln, nil
}

func newServer(ln net.Listener, lock *os.File) *Server {
	s := &Server{
		sessions: map[string]*session{}, started: time.Now(), ln: ln, lock: lock,
		layoutRev: 1, hostDone: make(chan struct{}), idleFrom: time.Now(), quit: make(chan struct{}), dir: Dir(),
	}
	s.exe, s.exeTime = Executable()
	// Before any connection, and never changed: every hello names the
	// machine. A hash of a small key file, made once.
	s.machine = MachineID()
	return s
}

// serve accepts connections until the server is shut down.
func (s *Server) serve() error {
	ln, sock := s.ln, SocketPath()
	go func() {
		s.host = hostInfo()
		// The sessions, and what the app opens on this machine, are the
		// session user's, not the server's, which may run as root.
		if u := s.sessUser; u != nil {
			s.host.User, s.host.Home = u.name, u.home
		}
		close(s.hostDone)
	}()
	go s.watchIdle()
	go s.portsLoop()
	go s.snapshotLoop()
	go func() {
		<-s.quit
		s.acceptMu.Lock()
		s.ln.Close()
		s.acceptMu.Unlock()
	}()
	if OnServe != nil {
		go OnServe(s.quit)
	}
	log.Printf("rex: serving on %s (pid %d)", sock, os.Getpid())
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.quit:
				s.mu.Lock()
				all := make([]*session, 0, len(s.sessions))
				for _, ss := range s.sessions {
					all = append(all, ss)
				}
				reason := s.stopReason
				s.mu.Unlock()
				// Flush dirty screen snapshots before recording the stop and
				// ending sessions so restarts preserve the latest screen.
				s.saveDirtySnapshots()
				// The stop is recorded before the sessions end: a run that
				// leaves no stop record is one that did not stop. No layout
				// comes after it.
				s.layoutFile.Lock()
				s.journal.stopped(reason, s.inventory())
				s.layoutFile.Unlock()
				for _, ss := range all {
					ss.kill()
				}
				os.Remove(sock)
				return nil
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				// An upgrade stopped it: wait for it to fail, which may
				// leave another listener (Windows).
				s.acceptMu.Lock()
				ln = s.ln
				s.acceptMu.Unlock()
				continue
			}
			return err
		}
		go s.handle(conn, "")
	}
}

func (s *Server) watchIdle() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
		}
		s.mu.Lock()
		idle := len(s.sessions) == 0 && s.controls == 0 && time.Since(s.idleFrom) > idleTimeout
		s.mu.Unlock()
		if idle {
			log.Print("rex: idle, exiting")
			s.shutdown("idle")
			return
		}
	}
}

func (s *Server) shutdown(reason string) {
	s.quitOnce.Do(func() {
		s.mu.Lock()
		s.stopReason, s.stopping = reason, true
		s.mu.Unlock()
		close(s.quit)
	})
}

// handle serves a connection: peer is the key of a remote client, "" for
// a local connection. A remote one may make the ops of remoteAllowed only.
func (s *Server) handle(conn net.Conn, peer string) {
	r := bufio.NewReaderSize(conn, 64<<10)
	first, err := readLine(r)
	if err != nil {
		refuseLine(conn, err)
		conn.Close()
		return
	}
	var a Attach
	if json.Unmarshal(first, &a) == nil && a.Op == "attach" {
		s.mu.Lock()
		ss := s.sessions[a.SID]
		s.mu.Unlock()
		if ss == nil {
			ss = s.awaitRestore(a.SID)
		}
		if ss == nil {
			conn.Write([]byte(`{"error":"no such session"}` + "\n"))
			conn.Close()
			return
		}
		var via net.Conn
		if a.Conn != "" {
			k, ok := s.bind(a.Conn, conn, peer)
			if !ok {
				conn.Write([]byte(`{"error":"` + errConnGone + `"}` + "\n"))
				conn.Close()
				return
			}
			defer k.unbind(conn)
			via = k.conn
		}
		// The session takes the window's size before the answer, after
		// which the client may resize it on its control connection: that
		// size must not be overwritten by this older one. At once, not
		// once it settled (resize): the screen is replayed at its size,
		// and not under a client that is typing.
		if a.Cols > 0 && a.Rows > 0 {
			ss.resizeForAttach(a.Cols, a.Rows)
		}
		// What the reader buffered past the first line is input.
		var typed []byte
		if n := r.Buffered(); n > 0 {
			typed, _ = r.Peek(n)
		}
		ss.attach(conn, peer, a, via, typed)
		return
	}
	if a.Op == "file.put" || a.Op == "file.get" {
		s.transfer(conn, r, first, a.Op, peer)
		return
	}
	// A teleport's package follows its request, as a put's file does.
	// Only this machine packs one.
	if a.Op == "teleport" || a.Op == "teleport.pack" && peer == "" {
		s.teleport(conn, r, first, a.Op, peer)
		return
	}
	if (a.Op == "voice.put" || a.Op == "voice.get") && peer == "" {
		s.voiceConn(conn, r, first, a.Op)
		return
	}
	s.control(conn, r, first, peer)
}

// control serves a control connection: a request per line.
func (s *Server) control(conn net.Conn, r *bufio.Reader, first []byte, peer string) {
	s.mu.Lock()
	s.controls++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.controls--
		s.idleFrom = time.Now()
		s.mu.Unlock()
		conn.Close()
	}()
	var kept *keptConn
	var sub *subscriber
	// promptCapable is what the connection's hello last said: whether it
	// shows the questions a config action asks.
	promptCapable := false
	defer func() {
		if kept != nil {
			s.unkeep(kept)
		}
		if sub != nil {
			s.unsubscribe(sub)
		}
	}()
	remote := peer != ""
	var wmu sync.Mutex
	write := func(b []byte) {
		wmu.Lock()
		if remote {
			conn.SetWriteDeadline(time.Now().Add(writeTimeout.get()))
		}
		if _, err := conn.Write(append(b, '\n')); err != nil && remote {
			conn.Close() // gone, or as good as
		}
		wmu.Unlock()
	}
	reply := func(res Response) {
		b, _ := json.Marshal(res)
		write(b)
	}
	aside := make(chan struct{}, maxAside)
	dirLists := make(chan struct{}, maxDirListsAside)
	// gone closes with the connection, ending its take; desk tells that it
	// took commands, the app's.
	gone := make(chan struct{})
	defer close(gone)
	desk := false
	defer func() {
		if desk {
			s.cmdMu.Lock()
			s.desks--
			s.cmdMu.Unlock()
		}
	}()
	line := first
	for {
		var req Request
		if err := json.Unmarshal(line, &req); err == nil {
			if req.Op == "hello" && req.Keepalive && kept == nil {
				kept = s.keep(conn, peer)
			}
			if req.Op == "hello" {
				promptCapable = slices.Contains(req.Capabilities, CapabilityPrompts)
				s.setPromptCapable(sub, promptCapable)
			}
			// Before the answer: no change after it goes untold.
			if req.Op == "subscribe" && sub == nil {
				sub = s.subscribe(write, remote, req.Transfers)
				s.setPromptCapable(sub, promptCapable)
			}
			// Kills wait for the session to end, layout commands for the
			// app, and an answer of no window for the server's change:
			// answer them aside, a few at a time; the others wait
			// their turn.
			if req.Op == "command.take" && !remote && !desk {
				desk = true
				s.cmdMu.Lock()
				s.desks++
				s.cmdMu.Unlock()
				// The app opens its windows: the sessions no pane has
				// show in them.
				go s.placeOrphans()
			}
			if req.Op == "prompt.open" {
				// The question waits for an answer from any client, or for
				// its time: the connection's other requests, the answer
				// among them, go on meanwhile.
				gone := gone
				go func() {
					ans, err := s.openPrompt(req.Prompt, req.PromptAction, time.Duration(req.PromptTimeout)*time.Millisecond, gone)
					res := Response{ID: req.ID}
					if err != nil {
						res.Error = err.Error()
					} else {
						res.Data, _ = json.Marshal(ans)
					}
					reply(res)
				}()
			} else if req.Op == "prompt.answer" {
				var res Response
				res.ID = req.ID
				if err := s.answerPrompt(sub, req.CallID, req.Answer); err != nil {
					res.Error = err.Error()
				}
				reply(res)
			} else if req.Op == "kill" || req.Op == "command" || req.Op == "command.take" || req.Op == "command.done" {
				aside <- struct{}{}
				kept := kept // a later hello sets it, as this runs
				go func() {
					defer func() { <-aside }()
					if killHook != nil && req.Op == "kill" {
						killHook()
					}
					if req.Op == "command.take" && !remote {
						res := Response{ID: req.ID}
						if c := s.take(gone); c != nil {
							res.Data, _ = json.Marshal(c)
						}
						reply(res)
						return
					}
					reply(s.request(req, peer, kept))
				}()
			} else if req.Op == "dir.list" {
				// A listing may hang on a mount gone dead: it runs aside,
				// in slots of its own, so that the connection's other
				// requests, pings among them, go on; with none free, it is
				// refused rather than waited for.
				select {
				case dirLists <- struct{}{}:
					kept := kept
					go func() {
						defer func() { <-dirLists }()
						reply(s.request(req, peer, kept))
					}()
				default:
					reply(Response{ID: req.ID, Error: errDirListsAside.Error()})
				}
			} else {
				reply(s.request(req, peer, kept))
			}
		}
		if kept != nil {
			conn.SetReadDeadline(time.Now().Add(keepaliveTimeout.get()))
		}
		var err error
		line, err = readLine(r)
		if err != nil {
			if errors.Is(err, errLineTooLong) {
				reply(Response{Error: err.Error()})
			}
			return
		}
	}
}

// maxLine is the longest line of control a connection may send, and
// maxAside how many of its requests answered aside (kills, layout
// commands) run at once.
const (
	maxLine  = 1 << 20
	maxAside = 8
)

var errLineTooLong = errors.New("rex: the request is too long")

// errConnGone answers an attach through a control connection that is
// gone: the client lost it too, or is about to.
const errConnGone = "rex: the connection attached through is gone"

// killHook, when set, runs in each kill before it starts: for tests.
var killHook func()

// readLine reads a line of at most maxLine bytes, the newline included.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > maxLine {
			return nil, errLineTooLong
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, err
		}
		return line, nil
	}
}

// refuseLine tells a connection its first line was too long.
func refuseLine(conn net.Conn, err error) {
	if errors.Is(err, errLineTooLong) {
		conn.Write([]byte(`{"error":"` + err.Error() + `"}` + "\n"))
	}
}

func (s *Server) request(req Request, peer string, kept *keptConn) Response {
	var data any
	var err error
	remote := peer != ""
	if remote && req.Op == "command" && req.Command != nil && req.Command.Op == "action" {
		err = errors.New("rex: remote control is off")
	} else if remote && req.Op == "command" && req.Command != nil && strings.HasPrefix(req.Command.Op, "pane.teleport") {
		err = errors.New("rex: a teleport is this machine's to show")
	} else if remote && req.Op == "command" && req.Command != nil && !remoteCommand(*req.Command) {
		err = fmt.Errorf("rex: %s is this machine's GoRex window's", req.Command.Op)
	} else if remote && !remoteAllowed(req.Op) {
		log.Printf("rex: denied %q to a remote connection", req.Op)
		err = fmt.Errorf("%s is not allowed remotely", req.Op)
	} else {
		data, err = s.do(req, peer, kept)
	}
	res := Response{ID: req.ID}
	if err != nil {
		res.Error = err.Error()
	} else if data != nil {
		res.Data, _ = json.Marshal(data)
	}
	// A client polling the list gets it only when it changed.
	if req.Op == "list" && err == nil {
		sum := sha256.Sum256(res.Data)
		res.ETag = hex.EncodeToString(sum[:12])
		if req.ETag == res.ETag {
			res.Data = nil
		}
	}
	return res
}

// info describes ss.
func (s *Server) info(ss *session) SessionInfo {
	return ss.info()
}

// all returns the sessions, in the order they were created.
func (s *Server) all() []*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]*session, 0, len(s.order))
	for _, id := range s.order {
		all = append(all, s.sessions[id])
	}
	return all
}

func (s *Server) session(id string) (*session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ss := s.sessions[id]; ss != nil {
		return ss, nil
	}
	return nil, fmt.Errorf("no session %q", id)
}

var errSizeUnlocked = errors.New("rex: the session's size is not locked by this owner")

// do serves a request of a control connection, kept alive when kept is
// not nil.
// (*Server).do and its operation handlers live in server_ops.go.

// commitLayout makes l the layout, when it is at revision at, or at any
// with 0, and returns the revision it is at then: a change bumps it, tells
// the subscribers, and goes to layout.json and the journal.
func (s *Server) commitLayout(l json.RawMessage, at uint64) (uint64, error) {
	s.mu.Lock()
	if at != 0 && at != s.layoutRev {
		rev := s.layoutRev
		s.mu.Unlock()
		return 0, fmt.Errorf("rex: layout is at revision %d", rev)
	}
	same := bytes.Equal(s.layout, l)
	s.layout = l
	if !same {
		s.layoutRev++
	}
	rev := s.layoutRev
	s.mu.Unlock()
	if !same {
		s.notify("layout")
	}
	s.writeLayout(rev, !same)
	return rev, nil
}

// writeLayout writes the layout the server has now to layout.json, and to
// the journal at revision rev when journal is set.
func (s *Server) writeLayout(rev uint64, journal bool) {
	// Write the layout the server has now, not the caller's: two writes
	// that cross must not leave the older one on disk.
	s.layoutFile.Lock()
	defer s.layoutFile.Unlock()
	s.mu.Lock()
	current := bytes.Clone(s.layout)
	stopping := s.stopping
	s.mu.Unlock()
	// A run that is ending keeps no layout: the last entry of the
	// journal says it stopped, and the run after it starts nothing.
	if stopping {
		return
	}
	path := filepath.Join(cmp.Or(s.dir, Dir()), "layout.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, current, 0o600); err == nil {
		os.Rename(tmp, path)
	}
	// The journal keeps every layout of the run, so that one pruned after
	// a session ends cannot take the record of another with it.
	if journal {
		s.journal.layout(rev, current)
	}
}

// create starts a session of o for peer, a remote client's key or "" for
// this machine.
func (s *Server) create(o CreateOptions, peer string) (*session, error) {
	s.ops.RLock()
	defer s.ops.RUnlock()
	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return nil, errors.New("rex: the server is stopping")
	}
	return s.createHeld(o, peer)
}

// spawner starts the server's sessions: as its own user, or as the one
// EnvSessionUser names, which the helper at the server's executable drops
// them to.
func (s *Server) spawner() spawner { return spawner{user: s.sessUser, exe: s.exe} }

// createHeld is create for a caller that holds ops already: a read lock
// taken again deadlocks while an upgrade waits for it.
func (s *Server) createHeld(o CreateOptions, peer string) (*session, error) {
	id := o.id
	if id == "" {
		id = newID()
	} else if _, err := s.session(id); err == nil {
		return nil, fmt.Errorf("rex: a session %s runs already", id)
	}
	ss, err := newSession(id, o, peer, s.sessionsChanged, s.spawner())
	if err != nil {
		return nil, err
	}
	ss.owner = peer
	ss.typed = func() { s.used(id) }
	s.mu.Lock()
	s.sessions[id] = ss
	s.order = append(s.order, id)
	th := toTerminalTheme(s.hostTheme)
	s.mu.Unlock()
	ss.setTheme(th)
	s.watchExit(ss)
	// The journal names the session's client, so that one started again
	// after a crash stays that client's.
	s.journal.session(id, peer, ss.shell, ss.dir)
	s.notify("sessions")
	return ss, nil
}

// end kills ss and forgets it.
func (s *Server) end(ss *session) {
	ss.kill()
	s.mu.Lock()
	delete(s.sessions, ss.id)
	s.order = slices.DeleteFunc(s.order, func(id string) bool { return id == ss.id })
	if len(s.sessions) == 0 {
		s.idleFrom = time.Now()
	}
	s.mu.Unlock()
	s.notify("sessions")
}

func newID() string {
	var b [6]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Spawn starts a server in the background, as a process of its own that
// outlives the app: the executable run with -server, as a job of launchd's
// on macOS (job_darwin.go), detached on Linux and Windows.
func Spawn() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return err
	}
	if err := spawnJob(exe); err == nil {
		return nil
	} else if !errors.Is(err, errNoJob) {
		log.Printf("%v; starting the server as this process's child instead", err)
	}
	logf, err := os.OpenFile(filepath.Join(Dir(), "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devnull.Close()
	cmd := exec.Command(exe, "-server")
	cmd.Env = serverEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, logf, logf
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	// Wait reaps the server when it exits: one that a restart stops would
	// stay a zombie, alive to kill, as long as the app runs.
	go cmd.Wait()
	return nil
}
