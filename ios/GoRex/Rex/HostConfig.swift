import Foundation
import Network
import SwiftUI

/// A server the app connects to, as the user added it.
struct HostConfig: Codable, Identifiable, Hashable {
    var id = UUID()
    var name: String
    var url: URL
    /// Set with the icon, for a list saved before the icon to read.
    var desktop = false
    /// The SF Symbol that stands for the host, one of Icon.all; nil is
    /// the laptop or desktop of a list saved before it.
    var icon: String?
    /// The program and arguments new windows run, as typed; nil or empty
    /// runs the host's login shell.
    var command: String?
    /// Whether the host is Demo Mode's: a Mac that answers on the phone,
    /// which the hosts saved never hold. Optional, as a list saved before
    /// Demo Mode must still decode.
    var demo: Bool?
    /// The LAN or direct/relay gateway's pairing token, from the code's #k=;
    /// nil for a code without one. It lives in the Keychain (LANTokens), never
    /// in the list saved, so CodingKeys leaves it out.
    var lanToken: String? = nil
    /// Optional base64url SHA-256 leaf certificate pin for direct TLS or a
    /// self-hosted stateless relay using a self-signed certificate
    /// (docs/NET-005-direct-relay.md).
    var tlsPin: String? = nil
    /// The saved `RelayConfig.id` that discovered and manages this host;
    /// nil for manually added or single-host QR paired hosts.
    var relayID: UUID? = nil
    /// The host's identifier on its relay (`/h/<relayHostID>`), used for
    /// deduplication, rename syncing, and respecting ignored hosts.
    var relayHostID: String? = nil
    /// Whether the user manually renamed this host on iOS; when true,
    /// relay fleet sync preserves the user's custom display name.
    var customName: Bool? = nil

    enum CodingKeys: String, CodingKey {
        case id, name, url, desktop, icon, command, demo, tlsPin, relayID, relayHostID, customName
    }

    /// The token the host's requests carry; none for Demo Mode.
    var auth: String? { demo != true ? lanToken : nil }
}

extension HostConfig {
    /// Tolerantly decodes a saved HostConfig, ignoring removed legacy fields
    /// (`transport`, `tailcat`) and defaulting `desktop` to false when omitted
    /// (docs/NET-009-remove-tailscale.md). Pre-#55 records without relay fleet
    /// fields decode with nil `relayID`, `relayHostID`, and `customName`.
    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(UUID.self, forKey: .id)
        name = try c.decode(String.self, forKey: .name)
        url = try c.decode(URL.self, forKey: .url)
        desktop = try c.decodeIfPresent(Bool.self, forKey: .desktop) ?? false
        icon = try c.decodeIfPresent(String.self, forKey: .icon)
        command = try c.decodeIfPresent(String.self, forKey: .command)
        demo = try c.decodeIfPresent(Bool.self, forKey: .demo)
        tlsPin = try c.decodeIfPresent(String.self, forKey: .tlsPin)
        relayID = try c.decodeIfPresent(UUID.self, forKey: .relayID)
        relayHostID = try c.decodeIfPresent(String.self, forKey: .relayHostID)
        customName = try c.decodeIfPresent(Bool.self, forKey: .customName)
    }

    private struct IgnoredJSON: Decodable {
        init(from decoder: Decoder) throws {}
    }

    private struct SavedHostRecord: Decodable {
        let config: HostConfig
        let isLegacyUnroutable: Bool

        private enum LegacyKeys: String, CodingKey {
            case transport, tailcat
        }

        init(from decoder: Decoder) throws {
            config = try HostConfig(from: decoder)
            let legacy = try decoder.container(keyedBy: LegacyKeys.self)
            let transport = (try? legacy.decodeIfPresent(String.self, forKey: .transport))?.lowercased()
            let hasTailcat = legacy.contains(.tailcat) && ((try? legacy.decodeNil(forKey: .tailcat)) == false)
            let host = config.url.host()?.lowercased().trimmingCharacters(in: ["."]) ?? ""
            let isTailcatHost = host == "tailcat.invalid" || host.hasSuffix(".tailcat.invalid")
            isLegacyUnroutable = hasTailcat || isTailcatHost || transport == "tailcat" || transport == "tailnet"
        }
    }

    private struct SavedHostList: Decodable {
        let hosts: [HostConfig]
        let dropped: Int

        init(from decoder: Decoder) throws {
            var container = try decoder.unkeyedContainer()
            var kept: [HostConfig] = []
            var droppedCount = 0
            while !container.isAtEnd {
                let before = container.currentIndex
                if let record = try? container.decode(SavedHostRecord.self) {
                    if record.config.demo == true || record.isLegacyUnroutable {
                        droppedCount += 1
                    } else {
                        kept.append(record.config)
                    }
                } else {
                    _ = try? container.decode(IgnoredJSON.self)
                    droppedCount += 1
                }
                if container.currentIndex == before { break }
            }
            hosts = kept
            dropped = droppedCount
        }
    }

    /// Decodes `UserDefaults["hosts"]` element by element so pre-#46 lists
    /// containing `.tailnet`, `.tailcat`, `*.tailcat.invalid`, `demo`, or
    /// malformed entries never discard surviving Direct TLS, Relay, or LAN
    /// hosts (docs/NET-009-remove-tailscale.md).
    static func decodeSaved(_ data: Data) -> (hosts: [HostConfig], dropped: Int) {
        guard let list = try? JSONDecoder().decode(SavedHostList.self, from: data) else {
            return ([], 0)
        }
        return (list.hosts, list.dropped)
    }
}

extension HostConfig {
    /// The icons a host can take, as Rex offers them.
    static let icons: [(name: LocalizedStringKey, symbol: String)] = [
        ("Globe", "globe"),
        ("Server", "server.rack"),
        ("Cloud", "cloud"),
        ("MacBook", "laptopcomputer"),
        ("Mac mini", "macmini"),
        ("Mac Studio", "macstudio"),
        ("Desktop", "desktopcomputer"),
    ]

    /// The SF Symbol of the host's icon.
    var symbol: String { icon ?? (desktop ? "desktopcomputer" : "laptopcomputer") }
}

extension HostConfig {
    /// The host of a pairing QR code. GoRex and Rex show a plain address,
    /// http(s)://host[:port], with no path, query or user; GoRex's LAN code
    /// adds its token, http://host:port/#k=<token>; direct TLS and stateless
    /// relay codes (docs/NET-005-direct-relay.md) may carry /h/<host_id> and
    /// fragment parameters #k=<token>[&p=<cert_pin>][&n=<name>]. nil for
    /// anything else. The address kept has no trailing slash and no token.
    init?(pairing code: String) {
        guard var c = URLComponents(string: code.trimmingCharacters(in: .whitespacesAndNewlines)),
              let scheme = c.scheme?.lowercased(), ["http", "https"].contains(scheme),
              let host = c.host, !host.isEmpty,
              c.user == nil, c.password == nil, c.query == nil
        else { return nil }
        var token: String?
        var pin: String?
        var displayName: String?
        let relayPath = Self.normalizedRelayPath(c.path)
        if let f = c.fragment {
            guard c.path.isEmpty || c.path == "/" || relayPath != nil else { return nil }
            var fc = URLComponents()
            fc.percentEncodedQuery = f
            guard let items = fc.queryItems, !items.isEmpty else { return nil }
            for item in items {
                guard let value = item.value, !value.isEmpty else { return nil }
                switch item.name {
                case "k":
                    guard token == nil, Self.validToken(value) else { return nil }
                    token = value
                case "p":
                    guard pin == nil, PinnedTLSSession.validPin(value) else { return nil }
                    pin = value
                case "n":
                    let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
                    if !trimmed.isEmpty { displayName = trimmed }
                default:
                    return nil
                }
            }
            guard token != nil else { return nil }
        } else if !c.path.isEmpty && relayPath == nil {
            return nil
        }
        c.scheme = scheme
        c.path = relayPath ?? ""
        c.fragment = nil
        guard let url = c.url else { return nil }
        self.init(name: displayName ?? Self.name(host), url: url, lanToken: token, tlsPin: pin)
    }

    /// Normalizes a stateless relay path prefix (/h/<host_id>[/]) to /h/<host_id>;
    /// returns nil for any other path.
    private static func normalizedRelayPath(_ path: String) -> String? {
        let trimmed = path.hasSuffix("/") ? String(path.dropLast()) : path
        guard trimmed.hasPrefix("/h/") else { return nil }
        let id = String(trimmed.dropFirst(3))
        guard id.count >= 8, id.count <= 64, id.wholeMatch(of: /[A-Za-z0-9_-]+/) != nil else { return nil }
        return "/h/" + id
    }

    /// Whether a LAN token reads as the gateway's: base64url, no padding.
    static func validToken(_ t: String) -> Bool {
        t.count <= 256 && t.wholeMatch(of: /[A-Za-z0-9_-]+/) != nil
    }

    /// Why a typed address is refused, when it names a scheme other than
    /// http(s); nil for a bare host[:port], which reads as http, and for
    /// any other fault.
    static func refusal(of address: String) -> String? {
        guard let r = address.range(of: "://") else { return nil }
        let scheme = address[..<r.lowerBound].trimmingCharacters(in: .whitespaces).lowercased()
        if ["", "http", "https"].contains(scheme) { return nil }
        if scheme == "ssh" {
            return String(localized: "SSH hosts aren't supported in WindRex. Enter the address of a Rex server, like http://192.168.1.2:7297.")
        }
        return String(localized: "Unsupported address. Enter an http:// or https:// address, like http://192.168.1.2:7297.")
    }

    /// A host's name by its address, as Rex's API tells no machine name: an
    /// IP address as is, else the first label of the DNS name, less any
    /// legacy "-gorex" suffix.
    static func name(_ host: String) -> String {
        let h = host.trimmingCharacters(in: ["[", "]"])
        if IPv4Address(h) != nil || IPv6Address(h) != nil { return h }
        let label = h.split(separator: ".").first.map(String.init) ?? h
        return label.hasSuffix("-gorex") && label.count > 6 ? String(label.dropLast(6)) : label
    }

    /// Splits a command shell-style: white space separates words, quotes
    /// group them, and a backslash outside single quotes takes the next
    /// character as is.
    static func argv(_ command: String) -> [String] {
        var words: [String] = [], word = "", inWord = false, quote: Character?, escaped = false
        for ch in command {
            if escaped {
                word.append(ch); escaped = false
            } else if ch == "\\" && quote != "'" {
                escaped = true; inWord = true
            } else if let q = quote {
                if ch == q { quote = nil } else { word.append(ch) }
            } else if ch == "\"" || ch == "'" {
                quote = ch; inWord = true
            } else if ch.isWhitespace {
                if inWord { words.append(word); word = ""; inWord = false }
            } else {
                word.append(ch); inWord = true
            }
        }
        if inWord { words.append(word) }
        return words
    }
}
