import Foundation

/// Only item identifiers travel in the notification. The trusted address
/// comes from an existing host pin, even on cold launch with no cached rows.
public struct NotificationTarget: Identifiable, Sendable {
    public let id = UUID()
    public let key: ItemKey
    public let blockID: String?

    public init?(_ fields: [String: String]) {
        guard Set(fields.keys).isSubset(of: ["host_id", "kind", "project", "id", "block_id"]),
              let pin = fields["host_id"], let project = fields["project"], let item = fields["id"],
              let kind = ItemKey.Kind(rawValue: fields["kind"] ?? ""),
              fields.values.allSatisfy({ !$0.isEmpty && $0.utf8.count <= 1024 &&
                  $0.rangeOfCharacter(from: .controlCharacters) == nil }),
              [pin, project, item].allSatisfy({ $0 != "." && $0 != ".." && !$0.contains("\\") }),
              !pin.contains("/"),
              kind == .report || fields["block_id"] == nil else { return nil }
        key = ItemKey(hostID: pin, kind: kind, project: project, id: item)
        blockID = fields["block_id"]
    }

    /// Do not guess from names, filters, or the first matching report on another host.
    @MainActor public func item(in app: AppModel) -> FeedItem? {
        let matches = app.hosts.filter { $0.pinnedHostID == key.hostID }
        guard matches.count == 1, let host = matches.first else { return nil }
        let content: FeedItem.Content = switch key.kind {
        case .alert: .alert(AlertSummary(project: key.project, id: key.id, state: .unknown(""), title: "Alert"))
        case .report: .report(ReportSummary(project: key.project, run: key.id, title: "Report"))
        }
        return FeedItem(id: key, hostRecordID: host.id, hostName: host.displayName, content: content, isStale: false)
    }
}

extension Question {
    /// Go addresses questions by their original bytes. Swift String compares
    /// canonically equivalent spellings as equal, which can merge two choices.
    public var blockKey: Data { Data(id.utf8) }
}

/// An APNs tap: the original host pin and an opaque reference, nothing else.
/// It resolves only through a fresh inbox read from that one pinned host,
/// never through cached rows, and opening it never acts on the item.
public struct PushReference: Identifiable, Sendable {
    public let id = UUID()
    public let hostID: String
    public let ref: String

    public init?(_ fields: [String: String]) {
        guard Set(fields.keys) == ["host_id", "ref"], let pin = fields["host_id"], let ref = fields["ref"],
              !pin.isEmpty, pin.utf8.count <= 1024, pin.rangeOfCharacter(from: .controlCharacters) == nil,
              pin != ".", pin != "..", !pin.contains("/"), !pin.contains("\\"),
              NotificationRef.isRef(ref) else { return nil }
        hostID = pin
        self.ref = ref
    }

    public enum Resolution: Sendable {
        case found(NotificationTarget)
        /// No single saved host has this pin.
        case unknownHost
        /// The host couldn't be read or didn't verify; nothing was guessed.
        case unreachable(hostName: String)
        /// The item is no longer waiting on that host.
        case gone(hostName: String)
    }

    @MainActor public func resolve(in app: AppModel) async -> Resolution {
        let matches = app.hosts.filter { $0.pinnedHostID == hostID }
        guard matches.count == 1, let host = matches.first else { return .unknownHost }
        let inbox: InboxResponse
        do { inbox = try await app.client.inbox(host: host) } catch {
            switch error {
            case .identityMismatch, .missingIdentity: app.identityFailed(host.id, error: error)
            default: break
            }
            return .unreachable(hostName: host.displayName)
        }
        guard app.host(host.id)?.pinnedHostID == hostID else { return .unknownHost }
        let hits = inbox.notificationRefs.filter { $0.ref == ref }
        guard hits.count == 1, let hit = hits.first else { return .gone(hostName: host.displayName) }
        var fields = ["host_id": hostID, "kind": hit.kind.rawValue, "project": hit.project, "id": hit.id]
        if let block = hit.blockID { fields["block_id"] = block }
        guard let target = NotificationTarget(fields) else { return .gone(hostName: host.displayName) }
        return .found(target)
    }
}
