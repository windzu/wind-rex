import Foundation
import Observation
import SwiftUI

/// The hosts the user added, kept in UserDefaults.
@Observable
final class HostStore {
    private(set) var hosts: [Host]
    /// The hosts' LAN tokens, kept apart from the list saved.
    @ObservationIgnored private let tokens: LANTokens
    /// Single choke point notified whenever a real host is explicitly removed
    /// (wired to `RelayStore.noteHostRemoved` so every delete path records
    /// `ignoredHostIDs`).
    @ObservationIgnored var onRemove: ((HostConfig) -> Void)?

    init(tokens: LANTokens = KeychainLANTokens()) {
        self.tokens = tokens
        // Tolerantly decode pre-#46 host lists: keep all Direct TLS, Relay,
        // and LAN hosts (with their Keychain tokens) while dropping legacy
        // tailcat, built-in tailnet, demo, and malformed records.
        let decoded = UserDefaults.standard.data(forKey: "hosts")
            .map(HostConfig.decodeSaved) ?? (hosts: [], dropped: 0)
        var saved = decoded.hosts
        for i in saved.indices {
            saved[i].lanToken = tokens.token(for: saved[i].id)
        }
        hosts = saved.map(Host.init)
        if decoded.dropped > 0 {
            ConnectionLog.note("hosts: dropped \(decoded.dropped) legacy or invalid record(s)")
            save()
        }
        hosts.forEach { $0.connect() }
        Self.current = self
    }

    /// The Demo Mode host, while the user explores one.
    var demo: Host? { hosts.first(where: \.isDemo) }

    /// Adds the demo host, once: the list shows its windows as a real
    /// host's, and nothing is saved.
    func enterDemo() {
        guard demo == nil else { return }
        let h = Host(Demo.config())
        hosts.append(h)
        h.connect()
    }

    /// Leaves Demo Mode, closing its windows and their terminals.
    func exitDemo() {
        guard let h = demo else { return }
        h.stop()
        hosts.removeAll { $0 === h }
    }

    /// Adds a host and starts connecting.
    func add(_ config: HostConfig) {
        let h = Host(config)
        hosts.append(h)
        tokens.set(config.auth, for: config.id)
        save()
        h.connect()
    }

    func remove(_ id: UUID) {
        let removed = hosts.first { $0.id == id }
        removed?.stop()
        hosts.removeAll { $0.id == id }
        tokens.set(nil, for: id)
        save()
        if let removed, !removed.isDemo {
            onRemove?(removed.config)
        }
    }

    /// Renames a host from any UI surface and marks `customName = true` when
    /// changed so Relay Fleet sync preserves the user's chosen display name.
    func rename(_ id: UUID, to newName: String) {
        let trimmed = newName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, var config = host(id)?.config else { return }
        guard trimmed != config.name else { return }
        config.name = trimmed
        config.customName = true
        update(config)
    }

    /// Changes a host; one with a new address, token, or certificate pin
    /// connects again. The host stays the same, for the terminals open on it.
    func update(_ config: HostConfig) {
        guard let h = host(config.id) else { return }
        let moved = h.config.url != config.url || h.config.auth != config.auth || h.config.tlsPin != config.tlsPin
        if h.config.auth != config.auth { tokens.set(config.auth, for: config.id) }
        h.config = config
        if moved { h.reconnect() }
        save()
    }

    /// Back in the foreground. Probes active host sockets when returning from
    /// background so live connections stay untouched and dead sockets recover
    /// within ~1.5 s instead of waiting for a keepalive timeout.
    func foreground(wasBackground: Bool = false) async {
        if wasBackground {
            await withTaskGroup(of: Void.self) { group in
                for h in hosts {
                    if h.control != nil {
                        group.addTask { await h.probeOrResume() }
                    } else {
                        h.reconnectIfNeeded()
                    }
                }
            }
        } else {
            hosts.forEach { $0.reconnectIfNeeded() }
        }
        hosts.forEach { $0.noteForegroundReady() }
    }

    /// The phone changed network (NetworkPath). Unless in the background
    /// (inactive counts as the foreground), each connected real host connects
    /// anew, as its connection can look open while its path died; so does one
    /// waiting in its retry backoff, which dials now rather than after up to
    /// ten seconds. In the background, nothing: coming back to the foreground
    /// sees to it.
    func networkChanged(inBackground: Bool) {
        for h in Self.resumedOnNetworkChange(hosts, inBackground: inBackground) {
            h.resume()
            ConnectionLog.note("\(h.config.name): resumed after network change")
        }
    }

    /// The hosts a change of network resumes: out of the background, the
    /// connected real hosts and those waiting to retry; in the background, none.
    static func resumedOnNetworkChange(_ hosts: [Host], inBackground: Bool) -> [Host] {
        inBackground ? [] : hosts.filter { !$0.isDemo && ($0.isRetrying || $0.control != nil) }
    }

    /// A pull to refresh in the host list (docs/IOS-016-pull-refresh.md):
    /// each real host that is not online connects anew at once — one
    /// waiting in its retry backoff dials now rather than after up to
    /// ten seconds, one refused dials again, one mid-dial starts over.
    func reconnectDown() {
        for h in Self.resumedOnRefresh(hosts) { h.resume() }
    }

    /// The hosts a pull to refresh resumes: the real ones not online.
    static func resumedOnRefresh(_ hosts: [Host]) -> [Host] {
        hosts.filter { !$0.isDemo && $0.status != .online }
    }

    /// Whether leaving the app asks iOS for a grace (BackgroundGrace): a
    /// real host has a control connection, or a terminal of one is open
    /// (terminal, its host). Demo Mode alone keeps nothing.
    static func needsGrace(_ hosts: [Host], terminal: UUID?) -> Bool {
        hosts.contains { !$0.isDemo && ($0.control != nil || $0.id == terminal) }
    }

    /// Whether the app, in the background since away, was likely
    /// suspended: more than 5 s ago.
    static func suspended(since away: Date?, now: Date = .now) -> Bool {
        away.map { now.timeIntervalSince($0) > 5 } ?? false
    }

    /// Reorders the real hosts, as Settings shows them: the demo host, not
    /// listed there, keeps its place.
    func move(from source: IndexSet, to destination: Int) {
        var real = hosts.filter { !$0.isDemo }
        real.move(fromOffsets: source, toOffset: destination)
        var next = real.makeIterator()
        hosts = hosts.map { $0.isDemo ? $0 : (next.next() ?? $0) }
        save()
    }

    /// Reorders the real hosts as the drag's order lists their ids, which
    /// the list's drop ends with (docs/IOS-022-host-drag.md): the demo host
    /// keeps its place, as in move(from:to:). An order whose real ids are
    /// not the store's — a host added or removed mid-drag — changes
    /// nothing.
    func move(toOrder order: [UUID]) {
        let real = hosts.filter { !$0.isDemo }
        let ids = order.filter { $0 != demo?.id }
        guard ids.count == real.count, Set(ids) == Set(real.map(\.id)) else { return }
        let byID = Dictionary(uniqueKeysWithValues: real.map { ($0.id, $0) })
        var next = ids.compactMap { byID[$0] }.makeIterator()
        hosts = hosts.map { $0.isDemo ? $0 : (next.next() ?? $0) }
        save()
    }

    func host(_ id: UUID) -> Host? { hosts.first { $0.id == id } }

    func host(at url: URL) -> Host? { hosts.first { $0.config.url == url } }

    private func save() {
        let saved = hosts.filter { !$0.isDemo }.map(\.config)
        UserDefaults.standard.set(try? JSONEncoder().encode(saved), forKey: "hosts")
    }
}
