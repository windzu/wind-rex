import ActivityKit
import Foundation
import Observation

/// One host's control connection and what it shows: its sessions, their
/// windows, and each window's title and program.
@Observable
final class Host: Identifiable {
    enum Status: Equatable {
        case connecting
        case online
        case offline(String)
    }

    struct Session: Identifiable {
        let id: String
        var label: String
        var view: SessionView?
        /// Its project, as the server reports it; nil for a session of no
        /// project, and on a host of before projects.
        var project: SessionView.Project?
    }

    /// A record a program in a terminal reported (OSC 7501), as
    /// program_status_changed and com.superlogical.terminal.program_status
    /// give it: its state is idle, working, blocked, done or error.
    struct ProgramStatus: Equatable {
        let id: String
        var state: String
        var kind: String?
        var progress: Int?
        var app: String?
        var title: String?
        var msg: String?
        /// The last message the record carried, kept when a later report
        /// carries none.
        var lastMsg: String?
        /// When it last changed; nil when the server doesn't say.
        var updated: Date?

        init?(json: Any) {
            guard let j = json as? [String: Any], let state = j["state"] as? String else { return nil }
            func text(_ k: String) -> String? { (j[k] as? String).flatMap { $0.isEmpty ? nil : $0 } }
            id = j["id"] as? String ?? ""
            self.state = state
            kind = text("kind")
            progress = j["progress"] as? Int
            app = text("effective_app") ?? text("app")
            title = text("title")
            msg = text("msg")
            lastMsg = text("last_msg")
            updated = Self.time(j["updated_at"])
        }

        /// A record Demo Mode shows; the server's arrive as JSON.
        init(id: String, state: String, kind: String? = nil, progress: Int? = nil, app: String? = nil,
             title: String? = nil, msg: String? = nil, lastMsg: String? = nil, updated: Date? = nil) {
            self.id = id
            self.state = state
            self.kind = kind
            self.progress = progress
            self.app = app
            self.title = title
            self.msg = msg
            self.lastMsg = lastMsg
            self.updated = updated
        }

        /// A time as the server writes updated_at and seen_at, in whole
        /// seconds; nil for none, and for Go's zero time.
        static func time(_ v: Any?) -> Date? {
            (v as? String).flatMap { try? Date($0, strategy: .iso8601) }.flatMap { $0.timeIntervalSince1970 > 0 ? $0 : nil }
        }

        /// How much the record needs the user, as the desktop orders them.
        var rank: Int { ["idle": 1, "working": 2, "done": 3, "error": 4, "blocked": 5][state] ?? 0 }
    }

    /// Called when a program turns blocked, as it waits for the user: the
    /// host, the session, the block and the record. A host that pushes
    /// (its gorex.push.register answered) alerts by push instead, while
    /// the phone has Live Activities on, so blocked is not called for it
    /// and the local notification does not post twice
    /// (docs/NET-003-push-relay.md).
    static var blocked: ((Host, String, String, ProgramStatus) -> Void)?
    /// Whether a block of the host is on screen, where the user sees its
    /// records as they come.
    static var shown: ((Host, String) -> Bool)?

    var config: HostConfig
    var id: UUID { config.id }
    /// Whether the host is Demo Mode's, which runs on the phone.
    var isDemo: Bool { config.demo == true }
    var status = Status.connecting
    /// The question an action of this host asks now, which the app shows
    /// and answers (docs/MOD-005-client-prompts.md); nil for none.
    var prompt: Prompt?
    var sessions: [Session] = []
    /// What each block shows, by block. The dictionary changes only as
    /// blocks come; a block's own changes redraw only the views that read
    /// that block, as titles spin many times a second.
    var blocks: [String: Block] = [:]

    @Observable
    final class Block {
        /// Its terminal's title and foreground program.
        var title: String?
        var program: String?
        /// What its programs reported.
        var statuses: [ProgramStatus]?
        /// When the latest done or error record a client showed the user
        /// was updated: those till then were seen. The server keeps
        /// it for every client (seen_at, gorex.see_block); against one
        /// without it, only this app knows, till it quits.
        var seen: Date?

        /// Takes the server's seen_at, which only moves forward.
        func raiseSeen(_ t: Date?) {
            if let t, t > seen ?? .distantPast { seen = t }
        }
    }

    /// The welcome's feature of a server that keeps when a block's status
    /// was seen (gorex.see_block, docs/REF-005-rex-api.md).
    static let seeFeature = "gorex.see_block"

    /// The welcome's feature of a server that keeps projects; at version
    /// 2, as folders on the host in spaces (docs/MOD-002-projects.md, Rex API).
    static let projectsFeature = "gorex.projects"

    /// The welcome's feature of a server that lists its directories
    /// (`gorex.dir.list`).
    static let dirListFeature = "gorex.dir_list"

    /// The welcome's feature of a server that detects installed agent CLIs
    /// (`gorex.agents.list`, docs/MOD-010-agent-launchers.md).
    static let agentsFeature = "gorex.agents"

    /// An installed agent CLI reported by the host (`gorex.agents.list`).
    struct Agent: Equatable, Identifiable {
        var id: String
        var name: String
        var command: [String]

        static func parse(_ payload: [String: Any]) -> [Agent] {
            let list = payload["agents"] as? [[String: Any]] ?? []
            return list.compactMap { item in
                guard let id = item["id"] as? String, !id.isEmpty,
                      let cmd = item["command"] as? [String], !cmd.isEmpty else { return nil }
                let name = item["name"] as? String ?? Program.of(id).name
                return Agent(id: id, name: name, command: cmd)
            }
        }
    }

    /// Installed known agent CLIs on this host, in display order; empty
    /// when none are installed or the server lacks `gorex.agents`.
    var agents: [Agent] = []

    /// The spaces the host offers though no project of it carries one, as
    /// those of a layout of before projects, for the picker to list too
    /// (gorex.space.list); none from a host of before projects.
    var offeredSpaces: [String] = []

    /// The most pinned agent CLIs a project's New Tab row shows as glyph
    /// buttons; its menu lists every installed one
    /// (docs/MOD-010-agent-launchers.md).
    static let launcherGlyphCap = 3

    /// The installed agent CLIs a project's pinned launchers keep, in
    /// display order; nil pins all of them, an empty list pins none.
    static func pinnedAgents(_ launchers: [String]?, of agents: [Agent]) -> [Agent] {
        guard let launchers else { return agents }
        let allowed = Set(launchers)
        return agents.filter { allowed.contains($0.id) }
    }

    /// The pinned agent CLIs a New Tab row shows as glyph buttons: the
    /// first launcherGlyphCap of them.
    static func launcherGlyphs(_ launchers: [String]?, of agents: [Agent]) -> [Agent] {
        Array(pinnedAgents(launchers, of: agents).prefix(launcherGlyphCap))
    }

    /// The welcome's feature of a connection that reached the host on its
    /// own network, so a browser on the phone reaches a relay it opens for
    /// a pane's loopback port (`gorex.port_relay`, docs/IOS-014).
    static let portRelayFeature = "gorex.port_relay"

    /// The welcome's feature of a server that pushes the Live Activity's
    /// updates through the push relay (`gorex.push.register`,
    /// docs/NET-003-push-relay.md).
    static let pushFeature = "gorex.push"

    var control: ControlConnection?

    /// Whether this connection reached the host on its own network, so a
    /// relay's address opens in the phone's browser; a connection through
    /// GoRex's relay gets no such address.
    var canRelayPorts: Bool {
        !isDemo && status == .online && (control?.features.contains(Self.portRelayFeature) ?? false)
    }

    /// Developer Mode telemetry: when the current connect/reconnect cycle began,
    /// how long the last successful connect took, the latest WebSocket ping RTT,
    /// and whether a retry loop is active.
    enum DevStatus: Equatable {
        case ready
        case reconnecting
        case connecting
        case offline
    }
    var reconnectSince: Date?
    var connectDurationMs: Int?
    var pingMs: Int?
    var isRetrying = false

    var devStatus: DevStatus {
        if status == .online { return .ready }
        if isRetrying { return .reconnecting }
        if status == .connecting { return .connecting }
        return .offline
    }

    @ObservationIgnored var gate = EventGate()
    @ObservationIgnored var token: String?
    @ObservationIgnored var retry: Task<Void, Never>?
    /// Connections that failed in a row, for the wait before the next.
    @ObservationIgnored var attempts = 0
    /// Those waiting for the host to be online.
    @ObservationIgnored var waiters: [(id: UUID, continuation: CheckedContinuation<ControlConnection, Error>)] = []
    /// Those waiting for the host to be online, for tests.
    var waitingCount: Int { waiters.count }
    /// The reads of blocks' titles, programs and statuses: a few at a time
    /// on the control connection, so that a reconnect's reads leave room
    /// for the calls of the moment, as opening a terminal.
    let describes = BoundedTasks(limit: 4)
    @ObservationIgnored var refreshing: Set<String> = []
    /// Sessions whose read titles, programs and records are being read
    /// again, as after a reconnect.
    @ObservationIgnored var reread: Set<String> = []
    @ObservationIgnored var wanted: [String: Int] = [:]
    @ObservationIgnored var stopped = false
    /// The coordinator of the activities' push tokens (PushTokens,
    /// docs/NET-003-push-relay.md); a test's stands in.
    static var pushTokens: () -> PushTokens = { PushTokens.shared }
    /// Whether the phone has Live Activities on, as gorex.push.register
    /// reports (registerPush); a test's stands in.
    static var liveActivitiesOn: () -> Bool = { ActivityAuthorizationInfo().areActivitiesEnabled }
    /// Re-checks what the Live Activity of a host shows, so a seen
    /// report that could not go while the host was offline goes now
    /// (gorex.push.seen, TerminalLive.reportSeen). The app sets it.
    static var activitySeen: @MainActor (UUID) -> Void = { _ in }
    /// The terminal on screen the host's pushes are for, registered with
    /// it (pushTarget); nil while no terminal shows.
    @ObservationIgnored var pushTarget: (session: String, block: String)?
    /// Active transport route of this host (in-memory, never persisted).
    enum ActiveRoute: Equatable {
        case direct
        case lanDirect(String)
        case relay
    }

    var activeRoute: ActiveRoute = .direct
    /// Bumped after HostStore.foreground finishes probing/resuming this host,
    /// so open terminals verify or resume after foreground recovery completes.
    var foregroundReady = 0
    @ObservationIgnored var pinnedSession: (pin: String, session: URLSession)?
    @ObservationIgnored var lanHintAddrs: [String] = []
    @ObservationIgnored var lanHintPin: String? = nil
    @ObservationIgnored var activeLANURL: URL? = nil
    @ObservationIgnored var activeLANPin: String? = nil
    @ObservationIgnored var lanDialTask: Task<Void, Never>? = nil
    @ObservationIgnored var lanPromoteTask: Task<Void, Never>? = nil
    @ObservationIgnored var probeLAN: (@Sendable (_ addrs: [String], _ pin: String, _ auth: String?) async -> URL?) = { addrs, pin, auth in
        await LANDirectProbe.probeFirstReachable(addrs: addrs, pin: pin, auth: auth)
    }
    @ObservationIgnored var fetchLANHint: (@Sendable (_ base: URL, _ auth: String?, _ pin: String?) async -> LANDirectHint?) = { base, auth, pin in
        await LANDirectProbe.fetchHint(baseURL: base, auth: auth, tlsPin: pin)
    }

    /// Whether `config.url` routes through a stateless relay (`/h/<host_id>`).
    var isRelayHost: Bool { config.url.path.hasPrefix("/h/") }

    /// The base URL active control, data, and file requests currently dial:
    /// the promoted local LAN Direct TLS endpoint when reachable, else `config.url`.
    var activeBaseURL: URL { activeLANURL ?? config.url }

    /// The leaf SHA-256 TLS pin matching `activeBaseURL`.
    var activeTLSPin: String? { activeLANURL != nil ? activeLANPin : config.tlsPin }

    /// The key this device's caches know the host by, as the pane last
    /// viewed of each tab: its ID.
    var cacheKey: String { "host:\(id.uuidString)" }

    init(_ config: HostConfig) {
        self.config = config
        self.activeRoute = config.url.path.hasPrefix("/h/") ? .relay : .direct
    }

    /// The control connection; offline, an error to tell.
    func live() throws -> ControlConnection {
        guard let control else { throw RexError(code: "offline", message: String(localized: "Offline")) }
        return control
    }

    /// A block's values, made as the block first comes.
    func block(_ id: String) -> Block {
        if let b = blocks[id] { return b }
        let b = Block()
        blocks[id] = b
        return b
    }

    /// A pane's name, as the desktop names it: the label the user gave it,
    /// else its terminal's title.
    func paneTitle(_ block: String, in w: SessionView.Window) -> String? {
        w.blockName(block)
            ?? blocks[block]?.title.flatMap { $0.isEmpty ? nil : $0 }
    }

    /// A window's title, as the desktop names a tab: its name when it has
    /// one, else its focused pane's name, else its terminal's title, else
    /// its project's name, or its folder's name when it has none, else its
    /// program; never the server's "Window <ID>".
    func title(_ w: SessionView.Window) -> String {
        if let t = w.name ?? w.block.flatMap({ paneTitle($0, in: w) }) { return t }
        let session = sessions.first { $0.view?.windows?.contains { $0.window_id == w.window_id } == true }
        if let dir = session?.project?.dir, !dir.isEmpty {
            let name = session?.label ?? ""
            return name.isEmpty ? ProjectFolder.name(of: dir) : name
        }
        if let p = w.block.flatMap({ blocks[$0]?.program }), !p.isEmpty { return p }
        return String(localized: "Shell")
    }

    /// A window's title for the pane shown, as its row names it: the name
    /// the user gave the window, else that pane's name or terminal title;
    /// nil when the pane has none, for `title(_:)`'s fallbacks to run.
    func title(_ w: SessionView.Window, pane block: String) -> String? {
        w.name ?? paneTitle(block, in: w)
    }

    /// The record of blocks that most needs the user, as the desktop's dot
    /// shows it: one blocked first; done and error records seen do not count.
    func status(_ blocks: [String]) -> ProgramStatus? {
        blocks.compactMap { self.blocks[$0].flatMap { ProgramStatus.mostUrgent($0.statuses ?? [], seen: $0.seen) } }.max { $0.rank < $1.rank }
    }

    /// The name of a foreground process, from process or process_changed.
    /// argv0 is a path by / or, from a Windows host, by \ with .exe.
    static func program(_ p: Any?) -> String? {
        guard let p = p as? [String: Any] else { return nil }
        let argv0 = (p["argv0"] as? String).map { a in
            var name = String(a[(a.lastIndex { $0 == "/" || $0 == "\\" }.map(a.index(after:)) ?? a.startIndex)...])
            if name.lowercased().hasSuffix(".exe") { name.removeLast(4) }
            return name
        }
        return [argv0, p["name"] as? String].compactMap { $0 }.first { !$0.isEmpty }
    }
}

extension String {
    /// The string as text to show, its symbols as text: a symbol that is
    /// text by default but may be an emoji, as the "✳" Claude Code puts
    /// in its title, gets U+FE0E unless it chose a presentation already;
    /// iOS would draw it as an emoji.
    nonisolated var asText: String {
        var out = String.UnicodeScalarView()
        let scalars = Array(unicodeScalars)
        for (i, c) in scalars.enumerated() {
            out.append(c)
            let next = i + 1 < scalars.count ? scalars[i + 1].value : 0
            if c.properties.isEmoji, !c.properties.isEmojiPresentation, c.value > 0x7F,
               next != 0xFE0E, next != 0xFE0F, next != 0x20E3 {
                out.append("\u{FE0E}")
            }
        }
        return String(out)
    }
}
