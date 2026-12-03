import Foundation

extension Host {
    /// session.bootstrap for every session, then session.attach for those
    /// it didn't attach, so that every window can be opened.
    func bootstrap(_ c: ControlConnection) async throws {
        let (seq, r, raw) = try await c.call("session.bootstrap", ["event_scope": "all"])
        let all = (r["attach_all"] as? [String: Any])?["sessions"] as? [[String: Any]] ?? []
        sessions = all.compactMap { s in
            (s["session_id"] as? String).map { Session(id: $0, label: s["label"] as? String ?? "", project: .of(s["project"])) }
        }
        // What was read before keeps showing, as after a reconnect from
        // the background; each session's view reads it again in place.
        reread = Set(sessions.map(\.id))
        if let view = try SessionView.selected(response: raw) {
            setView(view)
        }
        for e in gate.open(at: seq) { apply(e) }
        for s in sessions where s.view == nil { attach(s.id) }
        listSpaces()
        listAgents()
        registerPush()
    }

    /// Reads the spaces the host offers, on the connection of the moment.
    func listSpaces() {
        guard hasProjects, !isDemo, let c = control else { return }
        Task {
            guard let r = try? await c.call("gorex.space.list").payload, c === control else { return }
            let all = r["spaces"] as? [String] ?? []
            let carried = Set(sessions.compactMap(\.project?.space))
            let offered = all.filter { !carried.contains($0) }
            if offered != offeredSpaces { offeredSpaces = offered }
        }
    }

    /// Reads the installed agent CLIs the host offers (gorex.agents.list).
    private func listAgents() {
        guard !isDemo, let c = control, c.features.contains(Self.agentsFeature) else { return }
        Task {
            guard let r = try? await c.call("gorex.agents.list").payload, c === control else { return }
            let found = Agent.parse(r)
            if found != agents { agents = found }
        }
    }

    /// The terminal on screen, as the Live Activity's pushes are for it
    /// (docs/NET-003-push-relay.md): registered with the host on each
    /// change, and again on each connect (bootstrap). nil registers with
    /// no target, as the screen closing does.
    func setPushTarget(session: String? = nil, block: String? = nil) {
        let next = session.flatMap { s in block.map { (session: s, block: $0) } }
        guard next?.session != pushTarget?.session || next?.block != pushTarget?.block else { return }
        pushTarget = next
        registerPush()
    }

    /// Registers the device key and the terminal on screen with the host
    /// (gorex.push.register, docs/NET-003-push-relay.md): its answer — the
    /// host's push key and the relay's URL — goes to PushTokens for the
    /// activity's tokens to bind to. At feature version 2 it also sends
    /// the host's id and name as the phone knows them, so that an
    /// activity a start push begins shows and opens it right. Nothing on
    /// a demo host or a server without gorex.push, which keeps phase 1.
    private func registerPush() {
        guard !isDemo, let c = control, c.features.contains(Self.pushFeature) else { return }
        let tokens = Self.pushTokens()
        guard let relay = tokens.registrationRelay else { return }
        let device = tokens.deviceKey
        guard !device.isEmpty else { return }
        var args: [String: Any] = ["device": device,
                                   "live_activities": Self.liveActivitiesOn()]
        if let t = pushTarget {
            args["session_id"] = t.session
            args["block_id"] = t.block
        }
        if (c.featureVersions[Self.pushFeature] ?? 0) >= 2 {
            args["host"] = id.uuidString
            args["host_name"] = TerminalActivity.cut(config.name)
        }
        Task {
            guard let r = try? await c.call("gorex.push.register", args).payload, c === control else { return }
            guard let key = r["host"] as? String, !key.isEmpty else { return }
            guard let address = r["relay"] as? String, URL(string: address) == relay else { return }
            tokens.set(host: id, target: PushTarget(key: key, relay: relay))
            // Its pushes are live: a seen report that could not go
            // while the connection was down goes now (gorex.push.seen).
            Self.activitySeen(id)
        }
    }

    /// The host is removed: the device unregisters
    /// (gorex.push.unregister, docs/NET-003-push-relay.md), sent without
    /// its answer awaited as the connection closes right after.
    func unregisterPush() {
        guard !isDemo, let c = control, c.features.contains(Self.pushFeature) else { return }
        let tokens = Self.pushTokens()
        guard tokens.registrationRelay != nil else { return }
        let device = tokens.deviceKey
        guard !device.isEmpty else { return }
        c.tell("gorex.push.unregister", ["device": device])
    }

    /// The done or error records the Live Activity showed are seen
    /// (gorex.push.seen, docs/NET-003-push-relay.md): told of them as
    /// the app comes back to the foreground, the host stops counting
    /// them as new, on every client — as the screen's gorex.see_block
    /// does. Its answer is whether the report went: a server without
    /// gorex.push, or one not connected, is not told; one without the
    /// method answers an error nothing reads.
    @discardableResult
    func pushSeen(session: String, block: String, records: [String]) -> Bool {
        guard !isDemo, !records.isEmpty, let c = control, c.features.contains(Self.pushFeature) else { return false }
        c.tell("gorex.push.seen", ["session_id": session, "block_id": block, "record_ids": records])
        return true
    }

    private func attach(_ id: String) {
        Task {
            guard let raw = try? await control?.call("session.attach", ["session_id": id]).raw,
                  let view = try? SessionView.attached(response: raw) else { return }
            setView(view)
        }
    }

    func apply(_ e: RexEvent) {
        switch e.type {
        case "session_created":
            if let s = e.payload["session"] as? [String: Any], let id = s["session_id"] as? String,
               !sessions.contains(where: { $0.id == id }) {
                sessions.append(Session(id: id, label: s["label"] as? String ?? "", project: .of(s["project"])))
                attach(id)
            }
        case "session_destroyed":
            let id = e.payload["session_id"] as? String ?? e.sessionID
            sessions.removeAll { $0.id == id }
            if let id { reread.remove(id) }
            prune()
        case "session_label_changed":
            if let i = sessions.firstIndex(where: { $0.id == e.sessionID }) {
                sessions[i].label = e.payload["label"] as? String ?? sessions[i].label
            }
        case "session_view_changed":
            if let id = e.sessionID, let rev = e.payload["revision"] as? Int, rev > revision(id) {
                wanted[id] = max(wanted[id] ?? 0, rev)
                refresh(id)
            }
        case "client_prompt_requested":
            prompt = Prompt.from(e.payload)
        case "client_prompt_ended":
            if let id = e.payload["call_id"] as? String, prompt?.callID == id { prompt = nil }
        case "block_event":
            guard let block = e.payload["block_id"] as? String, let p = e.payload["payload"] as? [String: Any] else { return }
            // Observation skips a value set again unchanged.
            switch e.payload["name"] as? String {
            case "title_changed": self.block(block).title = p["title"] as? String
            case "process_changed": self.block(block).program = Self.program(p["foreground"])
            case "program_status_changed":
                let b = self.block(block)
                let was = b.statuses ?? []
                let now = (p["records"] as? [Any] ?? []).compactMap(ProgramStatus.init)
                b.statuses = now
                b.raiseSeen(ProgramStatus.time(p["seen_at"]))
                if let s = e.sessionID, Self.shown?(self, block) == true { see(session: s, block: block) }
                for r in now where r.state == "blocked" && !was.contains(where: { $0.id == r.id && $0.state == "blocked" }) {
                    // A host that pushes alerts by push, while the phone has Live Activities on.
                    if let s = e.sessionID, Self.pushTokens().targets[id] == nil || !Self.liveActivitiesOn() {
                        Self.blocked?(self, s, block, r)
                    }
                }
            case "program_status_removed":
                let ids = p["ids"] as? [String] ?? []
                if let b = blocks[block] { b.statuses = b.statuses?.filter { !ids.contains($0.id) } }
            default: break
            }
        default:
            break
        }
    }

    /// Marks a block's done and error records seen, as the desktop's pane
    /// does when it shows, and tells the server, which tells every client.
    /// A server that keeps it is told first, and its answer marks them, so
    /// that a call that failed is made again as the block is seen next;
    /// against one that doesn't, this app marks them itself.
    func see(session: String, block: String) {
        guard let b = blocks[block] else { return }
        let finished = (b.statuses ?? []).filter { $0.state == "done" || $0.state == "error" }
        guard !finished.isEmpty else { return }
        // A record without a time is seen as any time is.
        let latest = finished.compactMap(\.updated).max() ?? .distantPast
        if let seen = b.seen, latest <= seen { return }
        guard latest != .distantPast, let c = control, c.features.contains(Self.seeFeature) else {
            b.seen = latest
            return
        }
        Task {
            guard (try? await c.call("gorex.see_block", ["session_id": session, "block_id": block, "seen_at": latest.formatted(.iso8601)])) != nil else { return }
            b.raiseSeen(latest)
        }
    }

    private func revision(_ id: String) -> Int {
        sessions.first { $0.id == id }?.view?.revision ?? -1
    }

    /// Reads a session's view again; one read at a time, repeated while
    /// a newer revision was announced meanwhile. A view that changes
    /// nothing, as of a session the host doesn't have, ends it.
    private func refresh(_ id: String) {
        guard refreshing.insert(id).inserted else { return }
        Task {
            defer { refreshing.remove(id) }
            while let want = wanted[id], want > revision(id),
                  let raw = try? await control?.call("session.view", ["session_id": id]).raw,
                  let view = try? SessionView(response: raw) {
                let had = revision(id)
                setView(view)
                if revision(id) == had { break }
            }
        }
    }

    func setView(_ v: SessionView) {
        guard let i = sessions.firstIndex(where: { $0.id == v.session_id }) else { return }
        if let old = sessions[i].view, old.revision >= v.revision { return }
        sessions[i].view = v
        if let label = v.label { sessions[i].label = label }
        // Every view carries the home: one without has no folder.
        let project = v.project.flatMap { $0.dir.isEmpty ? nil : $0 }
        if sessions[i].project != project { sessions[i].project = project }
        let again = reread.remove(v.session_id) != nil
        for w in v.windows ?? [] {
            for b in w.blockIDs where blocks[b]?.title == nil || again { describe(session: v.session_id, block: b) }
        }
        prune()
    }

    /// Forgets the blocks no window holds, as after a tab closes or a
    /// session ends. Not while a session has no view, as after a
    /// reconnect: its blocks would look gone.
    private func prune() {
        guard sessions.allSatisfy({ $0.view != nil }) else { return }
        let held = Set(sessions.flatMap { $0.view?.windows ?? [] }.flatMap(\.blockIDs))
        for id in blocks.keys where !held.contains(id) { blocks[id] = nil }
    }

    /// Reads a block's title, program and status, which its events keep up
    /// to date. When the block's values were read before, as after a
    /// reconnect, they keep showing and this read refreshes them in place:
    /// an answer applies when nothing has changed what it read since, so
    /// an event that arrived while it was in flight wins.
    private func describe(session: String, block: String) {
        let b = self.block(block)
        let hadTitle = b.title
        let hadProgram = b.program
        let hadRecords = b.statuses
        if hadTitle == nil { b.title = "" }
        // A few at a time; a disconnect cancels them, and the reconnect
        // reads every block again.
        describes.add(block) { [weak self] in
            guard let self, let c = control else { return }
            if let t = try? await c.callBlock("title", session: session, block: block)["title"] as? String,
               b.title == "" || b.title == hadTitle {
                b.title = t
            }
            guard !Task.isCancelled else { return }
            if let p = try? await c.callBlock("process", session: session, block: block) {
                let program = Self.program(p["foreground"])
                if let program, b.program == nil || b.program == hadProgram {
                    b.program = program
                }
            }
            guard !Task.isCancelled else { return }
            if let p = try? await c.callBlock("program_status", session: session, block: block), let r = p["records"] as? [Any] {
                b.raiseSeen(ProgramStatus.time(p["seen_at"]))
                if b.statuses == nil || b.statuses == hadRecords {
                    b.statuses = r.compactMap(ProgramStatus.init)
                    if Self.shown?(self, block) == true { see(session: session, block: block) }
                }
            }
        }
    }

    /// Opens a relay from the host's own address to a pane's loopback
    /// port, for the phone's browser, and returns the address to open.
    func openPort(session: String, block: String, port: Int) async throws -> URL {
        let r = try await live().call("gorex.port.open",
                                      ["session_id": session, "block_id": block, "port": port]).payload
        guard let text = r["url"] as? String, let url = URL(string: text) else {
            throw RexError(code: "internal", message: String(localized: "The host answered no address."))
        }
        return url
    }

    /// Closes a relay that openPort opened.
    func closePort(session: String, block: String, port: Int) async {
        _ = try? await live().call("gorex.port.close",
                                   ["session_id": session, "block_id": block, "port": port])
    }

    /// Answers the host's question, which ends it on the other apps, and
    /// on this one.
    func answer(_ prompt: Prompt, _ answer: Prompt.Answer) {
        guard let c = control else { return }
        if self.prompt?.callID == prompt.callID { self.prompt = nil }
        let result = answer.result
        Task {
            do {
                _ = try await c.call("client.reply", ["call_id": prompt.callID, "result": result])
            } catch {
                ConnectionLog.note("\(self.config.name): prompt answer: \(error.localizedDescription)")
            }
        }
    }

    /// The TCP ports a block's programs listen on, with the processes
    /// that hold them.
    func ports(session: String, block: String) async throws -> Ports {
        let raw = try await live().call("com.superlogical.terminal.ports",
                                        ["session_id": session, "block_id": block, "args": [String: Any]()]).raw
        return try Ports(response: raw)
    }

    /// Whether the server supports rev 11+ file uploads.
    var canUpload: Bool {
        (control?.apiRevision ?? 0) >= RexProtocol.uploadRevision
    }

    /// Sends a file into the temporary folder of the host's machine, for
    /// block; the server types its path into the terminal once uploaded.
    func upload(_ file: URL, block: String, session: String? = nil) async throws {
        let c = try live()
        guard c.apiRevision >= RexProtocol.uploadRevision, let sid = session ?? sessionID(forBlock: block) else {
            throw RexError(code: "not_supported", message: String(localized: "Server does not accept uploads"))
        }
        try await Upload.send(file, name: file.lastPathComponent, session: sid, block: block,
                              control: c, to: activeBaseURL, auth: config.auth, urlSession: { self.session() })
    }

    /// Whether the server supports rev 13+ file downloads.
    var canDownload: Bool {
        (control?.apiRevision ?? 0) >= RexProtocol.downloadRevision
    }

    /// Downloads a file from the working directory of block over rev 13 download_begin.
    func download(_ path: String, block: String, session: String? = nil,
                  ifNoneMatch: String? = nil, maxBytes: Int? = nil) async throws -> DownloadResult {
        let c = try live()
        guard c.apiRevision >= RexProtocol.downloadRevision, let sid = session ?? sessionID(forBlock: block) else {
            throw RexError(code: "not_supported", message: String(localized: "Server does not accept downloads"))
        }
        return try await Download.fetch(path: path, session: sid, block: block,
                                        ifNoneMatch: ifNoneMatch, maxBytes: maxBytes,
                                        control: c, to: activeBaseURL, auth: config.auth, urlSession: { self.session() })
    }

    /// Whether the server supports rev 14+ com.superlogical.tunnel blocks.
    var canTunnel: Bool {
        (control?.apiRevision ?? 0) >= RexProtocol.tunnelRevision
    }

    /// Opens a dial tunnel block targeting host:port inside session.
    func openDialTunnel(host: String, port: Int, session: String,
                        clientAddress: String? = nil) async throws -> String {
        let c = try live()
        guard c.apiRevision >= RexProtocol.tunnelRevision else {
            throw RexError(code: "not_supported", message: String(localized: "Server does not support tunnels"))
        }
        return try await Tunnel.openDial(session: session, host: host, port: port,
                                         clientAddress: clientAddress, control: c)
    }

    /// Opens a listen tunnel block on address:port inside session.
    func openListenTunnel(address: String = "127.0.0.1", port: Int = 0, session: String,
                          clientTarget: String? = nil) async throws -> String {
        let c = try live()
        guard c.apiRevision >= RexProtocol.tunnelRevision else {
            throw RexError(code: "not_supported", message: String(localized: "Server does not support tunnels"))
        }
        return try await Tunnel.openListen(session: session, address: address, port: port,
                                           clientTarget: clientTarget, control: c)
    }

    /// Queries metadata for a tunnel block.
    func tunnelInfo(session: String, block: String) async throws -> Tunnel.Info {
        let c = try live()
        guard c.apiRevision >= RexProtocol.tunnelRevision else {
            throw RexError(code: "not_supported", message: String(localized: "Server does not support tunnels"))
        }
        return try await Tunnel.info(session: session, block: block, control: c)
    }

    /// Connects a `rex.data.bytes.v1` stream to a tunnel block.
    func connectTunnel(session: String, block: String, dataRefID: String? = nil) async throws -> BytesStream {
        let c = try live()
        guard c.apiRevision >= RexProtocol.tunnelRevision else {
            throw RexError(code: "not_supported", message: String(localized: "Server does not support tunnels"))
        }
        return try await Tunnel.connect(session: session, block: block, dataRefID: dataRefID,
                                        control: c, to: activeBaseURL, auth: config.auth, urlSession: { self.session() })
    }

    private func sessionID(forBlock block: String) -> String? {
        for s in sessions {
            for w in s.view?.windows ?? [] {
                if (w.layers ?? []).contains(where: { ($0.blocks ?? []).contains(where: { $0.block_id == block }) }) {
                    return s.id
                }
            }
        }
        return nil
    }
}
