import Foundation

extension Host {
    /// Records non-secret private LAN Direct TLS hints learned from `GET /api/hosts`
    /// or `GET /api/v1/lan-hint` in memory (docs/NET-011-lan-direct-upgrade.md).
    func updateLANHint(addrs: [String], pin: String?) {
        guard isRelayHost, let pin, PinnedTLSSession.validPin(pin) else { return }
        let clean = RelayFleet.sanitizeLANAddrs(addrs)
        guard !clean.isEmpty else { return }
        let changed = (lanHintAddrs != clean || lanHintPin != pin)
        lanHintAddrs = clean
        lanHintPin = pin
        if changed, status == .online, activeLANURL == nil {
            promoteToLANIfReachable()
        }
    }

    /// Probes the cached private-LAN candidates without disrupting an active relay
    /// connection, promoting to LAN direct only after an authenticated HTTP 200.
    func promoteToLANIfReachable() {
        guard !isDemo, !stopped, isRelayHost, activeLANURL == nil,
              !lanHintAddrs.isEmpty, let pin = lanHintPin else { return }
        lanPromoteTask?.cancel()
        let addrs = lanHintAddrs
        let auth = config.auth
        let probe = probeLAN
        lanPromoteTask = Task { [weak self] in
            guard let winner = await probe(addrs, pin, auth), !Task.isCancelled else { return }
            guard let self, !self.stopped, self.activeLANURL == nil else { return }
            self.activeLANURL = winner
            self.activeLANPin = pin
            self.activeRoute = .lanDirect(Self.hostPortLabel(winner))
            ConnectionLog.note("\(self.config.name): LAN direct reachable (\(Self.hostPortLabel(winner))), promoting")
            self.resume(keepLANRoute: true)
        }
    }

    private static func hostPortLabel(_ url: URL) -> String {
        guard let host = url.host() else { return url.absoluteString }
        if let port = url.port { return "\(host):\(port)" }
        return host
    }

    /// The session the host's connections go through: the system's shared
    /// session, or a leaf-certificate-pinned session when `activeTLSPin` is set.
    func session() -> URLSession {
        if let pin = activeTLSPin, !pin.isEmpty {
            if let s = pinnedSession, s.pin == pin { return s.session }
            pinnedSession?.session.invalidateAndCancel()
            let s = PinnedTLSSession.session(pin: pin)
            pinnedSession = (pin, s)
            return s
        }
        return .shared
    }

    /// Connects, unless connected or connecting. Tried again after a
    /// failure, the host stays offline until it is online.
    func connect(again: Bool = false) {
        guard control == nil, lanDialTask == nil, !stopped else { return }
        if isDemo {
            // Nothing to reach: the demo host's windows and statuses live
            // on the phone. Connecting again, as the app comes back to the
            // foreground, keeps what the user has done since.
            retry?.cancel()
            if sessions.isEmpty { becomeDemo() }
            if agents.isEmpty { agents = Demo.agents }
            status = .online
            reconnectSince = nil
            isRetrying = false
            return
        }
        retry?.cancel()
        if reconnectSince == nil {
            reconnectSince = .now
        }
        if !again {
            attempts = 0
            isRetrying = false
            status = .connecting
        } else {
            isRetrying = true
        }
        // When a relay host already has LAN hints and no pinned LAN route yet,
        // run a fast LAN-first probe (<= 400 ms) before opening the control socket.
        if isRelayHost, activeLANURL == nil, !lanHintAddrs.isEmpty, let pin = lanHintPin {
            let addrs = lanHintAddrs
            let auth = config.auth
            let probe = probeLAN
            lanDialTask = Task { [weak self] in
                let winner = await probe(addrs, pin, auth)
                guard let self else { return }
                self.lanDialTask = nil
                guard !Task.isCancelled, !self.stopped, self.control == nil else { return }
                if let winner {
                    self.activeLANURL = winner
                    self.activeLANPin = pin
                }
                self.openControl(again: again)
            }
            return
        }
        openControl(again: again)
    }

    private func openControl(again: Bool) {
        guard control == nil, !stopped else { return }
        let base = activeBaseURL
        let usedLAN = activeLANURL != nil
        if usedLAN {
            activeRoute = .lanDirect(Self.hostPortLabel(base))
        } else {
            activeRoute = isRelayHost ? .relay : .direct
        }
        let name = "control \(base.host() ?? "")\(usedLAN ? " (LAN)" : "")"
        let c = ControlConnection(base: base, auth: config.auth, session: self.session())
        control = c
        describes.cancelAll()
        gate = EventGate()
        c.onPing = { [weak self, weak c] rtt in
            guard let self, c === self.control else { return }
            self.pingMs = max(0, Int(rtt / .milliseconds(1)))
        }
        c.onEvent = { [weak self, weak c] e in
            guard let self, c === self.control else { return }
            for e in self.gate.receive(e) { self.apply(e) }
        }
        c.onClose = { [weak self, weak c] error in
            guard let self, c === self.control else { return }
            ConnectionLog.note("\(name): closed: \(error?.diagnosis ?? "by the app")\(c?.peerClose.map { ", \($0)" } ?? "")")
            self.control = nil
            self.describes.cancelAll()
            self.pingMs = nil
            self.prompt = nil
            if usedLAN {
                // LAN path dropped or refused (e.g. left office Wi-Fi): clear LAN route
                // so the immediate reconnect falls back cleanly to the relay URL.
                self.activeLANURL = nil
                self.activeLANPin = nil
                self.activeRoute = self.isRelayHost ? .relay : .direct
                if !self.stopped {
                    if self.reconnectSince == nil { self.reconnectSince = .now }
                    self.connect(again: true)
                    return
                }
            }
            let offline = Status.offline(error?.localizedDescription ?? "")
            if self.status != offline { self.status = offline }
            // Refused: waits for a user-triggered reconnect, updated credential,
            // or returning to the foreground.
            if let error, (error as? RexError)?.code == "refused" {
                self.isRetrying = false
                self.settle(.failure(error))
            } else {
                if self.reconnectSince == nil { self.reconnectSince = .now }
                self.scheduleRetry(reason: error?.localizedDescription)
            }
        }
        let began = ContinuousClock.now
        ConnectionLog.note("\(name): opening")
        Task {
            do {
                try await c.open(token: token)
                token = c.reconnectToken
                try await bootstrap(c)
                let elapsed = began.duration(to: .now)
                connectDurationMs = max(0, Int(elapsed / .milliseconds(1)))
                reconnectSince = nil
                isRetrying = false
                status = .online
                attempts = 0
                settle(.success(c))
                ConnectionLog.note("\(name): online, \(elapsed.ms)")
                // Single-host #k= relay connections learn LAN hints via /api/v1/lan-hint.
                if !usedLAN, isRelayHost, lanHintAddrs.isEmpty {
                    let relayURL = config.url
                    let auth = config.auth
                    let relayPin = config.tlsPin
                    let fetcher = fetchLANHint
                    Task { [weak host = self] in
                        if let hint = await fetcher(relayURL, auth, relayPin) {
                            host?.updateLANHint(addrs: hint.lanAddrs, pin: hint.directPin)
                        }
                    }
                }
            } catch {
                c.close(error)
            }
        }
    }

    /// Disconnects for good, as when the host is removed.
    func stop() {
        stopped = true
        isRetrying = false
        reconnectSince = nil
        pingMs = nil
        retry?.cancel()
        lanDialTask?.cancel()
        lanDialTask = nil
        lanPromoteTask?.cancel()
        lanPromoteTask = nil
        activeLANURL = nil
        activeLANPin = nil
        unregisterPush()
        Self.pushTokens().drop(host: id)
        control?.close()
        describes.cancelAll()
        pinnedSession?.session.invalidateAndCancel()
        pinnedSession = nil
        settle(.failure(CancellationError()))
    }

    /// Connects anew, as to a new address: the old connection and its
    /// client end.
    func reconnect() {
        token = nil
        lanDialTask?.cancel()
        lanDialTask = nil
        lanPromoteTask?.cancel()
        lanPromoteTask = nil
        activeLANURL = nil
        activeLANPin = nil
        control?.close()
        connect()
    }

    /// Connects anew, continuing the client, as after a suspension: the
    /// connection can look open while its path died. It goes away
    /// instead of closing, so the server keeps the client, its streams
    /// and its tickets for the reconnect; a normal close would end them
    /// at once.
    func resume(keepLANRoute: Bool = false) {
        lanDialTask?.cancel()
        lanDialTask = nil
        if !keepLANRoute {
            lanPromoteTask?.cancel()
            lanPromoteTask = nil
            activeLANURL = nil
            activeLANPin = nil
        }
        control?.drop()
        connect()
    }

    /// Reconnects now, as after the app returns to the foreground.
    func reconnectIfNeeded() {
        if control == nil && lanDialTask == nil { connect() }
    }

    /// Probes an active control connection with a short ping timeout; keeps it
    /// untouched when alive, or resumes with a goingAway close when dead.
    func probeOrResume(timeout: Duration = .milliseconds(1500)) async {
        guard !isDemo, !stopped else { return }
        guard let c = control else {
            connect()
            return
        }
        let alive = await c.probe(timeout: timeout)
        if alive {
            if isRelayHost, activeLANURL == nil {
                promoteToLANIfReachable()
            }
            return
        }
        guard control === c, !stopped else { return }
        ConnectionLog.note("\(config.name): foreground probe failed, resuming")
        resume()
    }

    /// Signals open terminals on this host that foreground recovery finished.
    func noteForegroundReady() {
        foregroundReady += 1
    }

    /// Connects again after a failure, waiting longer each time in a row,
    /// up to ten seconds, as long as it takes.
    private func scheduleRetry(reason: String? = nil) {
        retry?.cancel()
        attempts += 1
        isRetrying = true
        if reconnectSince == nil { reconnectSince = .now }
        if let reason, !reason.isEmpty {
            ConnectionLog.note("\(config.name) reconnecting \(attempts) (\(reason))")
        }
        let wait = Self.backoff(after: attempts)
        retry = Task {
            try? await Task.sleep(for: wait)
            if !Task.isCancelled { connect(again: true) }
        }
    }

    /// The wait before connecting again after failures in a row: a
    /// terminal's, which never gives up here.
    /// The wait before dialing a host again after failures in a row: half a
    /// second, doubling up to ten. A host is dialed again while the app runs.
    static func backoff(after failures: Int) -> Duration {
        let n = min(max(failures, 1), 6)
        return min(.milliseconds(500) * (1 << (n - 1)), .seconds(10))
    }

    /// The control connection, once the host is online: bootstrapped, so
    /// that its blocks can be opened. It waits while the host connects or
    /// is offline, and fails when the host is removed or refused.
    func online() async throws -> ControlConnection {
        // Demo Mode has no server: a caller that wants one fails rather
        // than waiting here for an answer that never comes.
        if isDemo { throw RexError(code: "offline", message: String(localized: "Demo Mode has no server.")) }
        if status == .online, let control { return control }
        if stopped { throw CancellationError() }
        // A waiter cancelled, as when its terminal closes, stops waiting
        // now rather than when the host is next online.
        let id = UUID()
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { c in
                if Task.isCancelled {
                    c.resume(throwing: CancellationError())
                } else {
                    waiters.append((id, c))
                }
            }
        } onCancel: {
            Task { @MainActor [weak self] in self?.cancelWaiter(id) }
        }
    }

    private func cancelWaiter(_ id: UUID) {
        guard let i = waiters.firstIndex(where: { $0.id == id }) else { return }
        waiters.remove(at: i).continuation.resume(throwing: CancellationError())
    }

    /// Resumes those waiting for the host to be online.
    private func settle(_ r: Result<ControlConnection, Error>) {
        let w = waiters
        waiters = []
        w.forEach { $0.continuation.resume(with: r) }
    }
}
