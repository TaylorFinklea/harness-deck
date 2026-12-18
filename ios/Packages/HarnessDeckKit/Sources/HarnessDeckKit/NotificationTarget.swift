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
