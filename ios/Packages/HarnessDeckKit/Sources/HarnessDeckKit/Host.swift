import Foundation

/// A harness-deck host the user added by hand.
///
/// `id` is a local identifier for the record. `pinnedHostID` is the server's
/// stable `host_id`, captured on the first successful sync and required to
/// match on every response after that: if a different machine starts
/// answering at the same name, the app refuses its data instead of mixing it
/// into this host's inbox.
public struct HostRecord: Codable, Equatable, Hashable, Identifiable, Sendable {
    public var id: UUID
    public var baseURL: URL
    /// The server's self-reported name, refreshed on every sync. Display only.
    public var serverName: String
    public var pinnedHostID: String?
    public var lastSync: Date?
    public var added: Date
    /// iPhone notification opt-in for this host. nil until the user first
    /// turns notifications on. Private: never shown, logged or cached.
    public internal(set) var push: PushSettings?

    public init(id: UUID = UUID(), baseURL: URL, serverName: String = "", pinnedHostID: String? = nil,
                lastSync: Date? = nil, added: Date = Date()) {
        self.id = id
        self.baseURL = baseURL
        self.serverName = serverName
        self.pinnedHostID = pinnedHostID
        self.lastSync = lastSync
        self.added = added
    }

    /// What to call the host in the UI: the server's name once known, else
    /// the first label of its Tailscale name.
    public var displayName: String {
        let trimmed = serverName.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return String(trimmed.prefix(64)) }
        return baseURL.host()?.split(separator: ".").first.map(String.init) ?? baseURL.absoluteString
    }

    /// The host name and port as the user typed it, for secondary labels.
    public var address: String {
        var s = baseURL.host() ?? ""
        if let p = baseURL.port { s += ":\(p)" }
        return s
    }
}

/// Validation of a user-entered host address.
///
/// Only HTTPS Tailscale MagicDNS names (`<machine>.<tailnet>.ts.net`) are
/// accepted: the remote API is meant to be reached over the tailnet, whose
/// HTTPS certificates are publicly trusted, so the default system trust
/// evaluation authenticates the host with no custom certificate handling.
public enum HostAddress {
    public enum Problem: Error, Equatable, LocalizedError {
        case empty
        case notURL
        case notHTTPS
        case notTailnet
        case hasCredentials
        case hasPathOrQuery
        case badPort

        public var errorDescription: String? {
            switch self {
            case .empty: "Enter the host's address."
            case .notURL: "That isn't a valid address."
            case .notHTTPS: "Only https:// addresses are supported."
            case .notTailnet: "Use the host's Tailscale name, ending in .ts.net (for example mac.tailnet-name.ts.net)."
            case .hasCredentials: "Addresses can't include a user name or password."
            case .hasPathOrQuery: "Enter only the host and optional port, without a path or query."
            case .badPort: "Use port 443 for built-in Tailscale or 7420 for system Tailscale."
            }
        }
    }

    /// Normalises user input to `https://host[:port]` (lowercased, no
    /// trailing slash). A bare name without a scheme is treated as https.
    public static func normalize(_ input: String) throws(Problem) -> URL {
        var text = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { throw .empty }
        if !text.contains("://") { text = "https://" + text }
        guard let comps = URLComponents(string: text), let scheme = comps.scheme else { throw .notURL }
        guard scheme.lowercased() == "https" else { throw .notHTTPS }
        guard comps.user == nil, comps.password == nil else { throw .hasCredentials }
        guard comps.query == nil, comps.fragment == nil, comps.path.isEmpty || comps.path == "/" else {
            throw .hasPathOrQuery
        }
        guard var host = comps.host?.lowercased(), !host.isEmpty else { throw .notURL }
        if host.hasSuffix(".") { host.removeLast() }
        guard isTailnetName(host) else { throw .notTailnet }
        var out = URLComponents()
        out.scheme = "https"
        out.host = host
        if let port = comps.port {
            guard port == 443 || port == 7420 else { throw .badPort }
            if port != 443 { out.port = port }
        }
        guard let url = out.url else { throw .notURL }
        return url
    }

    /// `<machine>.<tailnet>.ts.net`, each label a valid DNS label.
    static func isTailnetName(_ host: String) -> Bool {
        guard host.count <= 253 else { return false }
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        guard labels.count >= 4, labels.suffix(2) == ["ts", "net"] else { return false }
        let allowed = Set("abcdefghijklmnopqrstuvwxyz0123456789-")
        return labels.allSatisfy { label in
            !label.isEmpty && label.count <= 63 && label.allSatisfy(allowed.contains)
                && label.first != "-" && label.last != "-"
        }
    }
}

/// Identity of one inbox item across every host:
/// `host_id + type + project + id` (a report's id is its run).
public struct ItemKey: Hashable, Codable, Sendable, CustomStringConvertible {
    public enum Kind: String, Codable, Sendable { case report, alert }

    public var hostID: String
    public var kind: Kind
    public var project: String
    public var id: String

    public init(hostID: String, kind: Kind, project: String, id: String) {
        self.hostID = hostID
        self.kind = kind
        self.project = project
        self.id = id
    }

    public var description: String { "\(hostID)/\(kind.rawValue)/\(project)/\(id)" }
}
