import Foundation
import Observation

/// One row in the Inbox or Reports list, from any host.
public struct FeedItem: Identifiable, Hashable, Sendable {
    public enum Content: Hashable, Sendable {
        case report(ReportSummary)
        case alert(AlertSummary)
    }

    public var id: ItemKey
    public var hostRecordID: UUID
    public var hostName: String
    public var content: Content
    /// True when the row comes from the on-device cache rather than the
    /// latest successful sync of a reachable host.
    public var isStale: Bool

    public var title: String {
        let t: String
        switch content {
        case .report(let r): t = r.title
        case .alert(let a): t = a.title
        }
        let trimmed = t.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? id.id : trimmed
    }

    public var date: Date? {
        switch content {
        case .report(let r): r.createdDate
        case .alert(let a): a.updatedDate
        }
    }

    public var path: APIPath {
        switch content {
        case .report(let r): .report(project: r.project, run: r.run)
        case .alert(let a): .alert(project: a.project, id: a.id)
        }
    }
}

/// Live state of one host in this session.
public struct HostState: Equatable, Sendable {
    public var inbox: InboxResponse?
    public var fetched: Date?
    /// The inbox shown came from disk and no sync has succeeded since launch.
    public var fromCache = false
    public var syncing = false
    var refreshID = UUID()
    // Only a verified detail opened after the last failed inbox read can write.
    var authority = UUID()
    public var error: APIError?
    /// iPhone notification delivery for this host, this session only.
    public internal(set) var pushBusy = false
    public internal(set) var pushIssue: PushIssue?

    public init() {}
}

/// The app's root state: the host list, each host's latest inbox, and the
/// merged feeds the tabs display. Hosts are fully independent — each is
/// fetched concurrently and a slow or failing host never delays or hides
/// another's data.
@MainActor
@Observable
public final class AppModel {
    public internal(set) var hosts: [HostRecord] = []
    public internal(set) var states: [UUID: HostState] = [:]
    /// nil shows every host.
    public var hostFilter: UUID?

    public let client: APIClient
    @ObservationIgnored let store: PrivateStore?
    @ObservationIgnored private let now: @Sendable () -> Date
    /// Set only by the app build that may register with APNs. nil hides
    /// every notification control (Simulator trial, demo, tests).
    public internal(set) var pushPlatform: (any PushPlatform)?
    /// This launch's APNs token. Kept in memory only, never persisted.
    @ObservationIgnored var apnsToken: String?
    @ObservationIgnored var tokenFailed = false
    /// The token each host last verified as enabled during this launch.
    @ObservationIgnored var confirmedTokens: [UUID: String] = [:]
    @ObservationIgnored var pushInFlight: Set<UUID> = []
    @ObservationIgnored var pushRerun: Set<UUID> = []
    /// The latest explicit choice per host. A permission prompt that returns
    /// after a newer choice (or a removal) is ignored.
    @ObservationIgnored var pushChoice: [UUID: UUID] = [:]

    public init(client: APIClient = APIClient(), store: PrivateStore?, now: @escaping @Sendable () -> Date = Date.init) {
        self.client = client
        self.store = store
        self.now = now
        guard let store else { return }
        hosts = store.loadHosts()
        store.pruneCaches(keeping: Set(hosts.map(\.id)))
        for host in hosts {
            var s = HostState()
            if let cached = store.loadCache(for: host) {
                s.inbox = cached.inbox
                s.fetched = cached.fetched
                s.fromCache = true
            }
            states[host.id] = s
        }
    }

    public func host(_ id: UUID) -> HostRecord? { hosts.first { $0.id == id } }

    #if DEBUG
    /// Demo/preview only: installs already-pinned hosts without connecting.
    func seedForDemo(_ records: [HostRecord]) {
        hosts = records
        for r in records { states[r.id] = HostState() }
    }
    #endif

    // MARK: Host management

    public enum AddHostError: Error, LocalizedError, Equatable {
        case invalid(HostAddress.Problem)
        case duplicateAddress(String)
        case duplicateIdentity(String)
        case unreachable(APIError)
        case saveFailed

        public var errorDescription: String? {
            switch self {
            case .invalid(let p): p.errorDescription
            case .duplicateAddress(let name): "\(name) is already in your hosts."
            case .duplicateIdentity(let name): "This server is already in your hosts as \(name)."
            case .unreachable(let e): e.errorDescription
            case .saveFailed: "Could not save this host. Check available storage and try again."
            }
        }
    }

    /// Validates the address, connects once, and pins the server's `host_id`.
    /// Nothing is saved unless that first connection succeeds.
    @discardableResult
    public func addHost(_ input: String) async throws(AddHostError) -> HostRecord {
        let url: URL
        do { url = try HostAddress.normalize(input) } catch { throw .invalid(error) }
        if let existing = hosts.first(where: { $0.baseURL == url }) { throw .duplicateAddress(existing.displayName) }
        var record = HostRecord(baseURL: url, added: now())
        let inbox: InboxResponse
        do { inbox = try await client.inbox(host: record) } catch { throw .unreachable(error) }
        // Re-check after the await: the list may have changed meanwhile.
        if let existing = hosts.first(where: { $0.baseURL == url }) { throw .duplicateAddress(existing.displayName) }
        if let existing = hosts.first(where: { $0.pinnedHostID == inbox.hostID }) {
            throw .duplicateIdentity(existing.displayName)
        }
        record.pinnedHostID = inbox.hostID
        record.serverName = inbox.name
        let at = now()
        if !inbox.isIncomplete { record.lastSync = at }
        do { try store?.saveHosts(hosts + [record]) } catch { throw .saveFailed }
        hosts.append(record)
        apply(inbox, fetched: at, to: record.id)
        return record
    }

    /// Removes a host and deletes everything cached for it.
    @discardableResult
    public func removeHost(_ id: UUID) -> Bool {
        let remaining = hosts.filter { $0.id != id }
        do { try store?.saveHosts(remaining) } catch { return false }
        hosts = remaining
        states[id] = nil
        confirmedTokens[id] = nil
        pushChoice[id] = nil
        if hostFilter == id { hostFilter = nil }
        store?.clearCache(for: id)
        return true
    }

    // A mismatch from one detail invalidates every other open detail and any
    // older inbox request. Only a fresh, verified read can restore authority.
    func identityFailed(_ id: UUID, error: APIError) {
        states[id]?.refreshID = UUID()
        states[id]?.syncing = false
        states[id]?.authority = UUID()
        states[id]?.error = error
    }

    /// A connection loss on a detail screen also makes the inbox stale.
    /// Leave a newer inbox result and any existing identity warning alone.
    func detailFailed(_ id: UUID, error: APIError, refreshID: UUID?) {
        guard case .transport = error, !Task.isCancelled,
              let state = states[id], state.refreshID == refreshID, state.error == nil else { return }
        states[id]?.authority = UUID()
        states[id]?.error = error
    }

    // MARK: Sync

    /// Refreshes every host concurrently. Results are applied per host as
    /// each completes.
    public func refreshAll() async {
        let targets = hosts.filter { states[$0.id]?.syncing != true }
        await withTaskGroup(of: Void.self) { group in
            for host in targets {
                group.addTask { await self.refresh(host.id) }
            }
        }
    }

    public func refresh(_ id: UUID, afterWrite: Bool = false) async {
        guard let snapshot = host(id), afterWrite || states[id]?.syncing != true else { return }
        // A post-write fetch supersedes a pending pre-write inbox read.
        let generation = UUID()
        states[id, default: HostState()].refreshID = generation
        states[id, default: HostState()].syncing = true
        let result: Result<InboxResponse, APIError>
        do { result = .success(try await client.inbox(host: snapshot)) } catch { result = .failure(error) }
        // The host may have been removed or re-pinned while the request ran;
        // a result for a record that no longer exists as fetched is dropped.
        guard let current = host(id), states[id]?.refreshID == generation else { return }
        states[id]?.syncing = false
        guard current.pinnedHostID == snapshot.pinnedHostID else { return }
        switch result {
        case .success(let inbox):
            if current.pinnedHostID == nil, hosts.contains(where: { $0.id != id && $0.pinnedHostID == inbox.hostID }) {
                identityFailed(id, error: .identityMismatch(expected: "", got: inbox.hostID))
                return
            }
            let at = now()
            if let i = hosts.firstIndex(where: { $0.id == id }) {
                if !inbox.isIncomplete { hosts[i].lastSync = at }
                hosts[i].serverName = inbox.name
                if hosts[i].pinnedHostID == nil { hosts[i].pinnedHostID = inbox.hostID }
            }
            persistHosts()
            apply(inbox, fetched: at, to: id)
        case .failure(let error):
            states[id]?.authority = UUID()
            states[id]?.error = error
        }
    }

    private func apply(_ inbox: InboxResponse, fetched: Date, to id: UUID) {
        var s = states[id] ?? HostState()
        s.refreshID = UUID()
        s.inbox = inbox
        s.fetched = fetched
        s.fromCache = false
        s.error = nil
        s.syncing = false
        states[id] = s
        if !inbox.isIncomplete, let host = host(id) {
            try? store?.saveCache(.init(fetched: fetched, inbox: inbox), for: host)
        }
    }

    func persistHosts() {
        try? store?.saveHosts(hosts)
    }

    // MARK: Feeds

    public var visibleHosts: [HostRecord] {
        guard let hostFilter else { return hosts }
        return hosts.filter { $0.id == hostFilter }
    }

    private func items(for host: HostRecord) -> [FeedItem] {
        guard let state = states[host.id], let inbox = state.inbox,
              let pinned = host.pinnedHostID, inbox.hostID == pinned else { return [] }
        let stale = state.fromCache || state.error != nil
        let reports = inbox.reports.filter(\.isAddressable).map {
            FeedItem(id: ItemKey(hostID: pinned, kind: .report, project: $0.project, id: $0.run),
                     hostRecordID: host.id, hostName: host.displayName, content: .report($0), isStale: stale)
        }
        let alerts = inbox.alerts.filter(\.isAddressable).map {
            FeedItem(id: ItemKey(hostID: pinned, kind: .alert, project: $0.project, id: $0.id),
                     hostRecordID: host.id, hostName: host.displayName, content: .alert($0), isStale: stale)
        }
        return Self.dedupe(reports + alerts)
    }

    static func dedupe(_ items: [FeedItem]) -> [FeedItem] {
        var seen = Set<ItemKey>()
        return items.filter { seen.insert($0.id).inserted }
    }

    /// Alerts that still need attention (open, acked, or a state this app
    /// does not recognise), most urgent first.
    public var inboxAlerts: [FeedItem] {
        visibleHosts.flatMap(items(for:)).filter {
            if case .alert(let a) = $0.content { return a.state != .resolved }
            return false
        }.sorted { l, r in
            guard case .alert(let a) = l.content, case .alert(let b) = r.content else { return false }
            if (a.state == .open) != (b.state == .open) { return a.state == .open }
            if a.severityRank != b.severityRank { return a.severityRank < b.severityRank }
            return (l.date ?? .distantPast) > (r.date ?? .distantPast)
        }
    }

    /// Reports with unanswered questions, newest first.
    public var inboxQuestions: [FeedItem] {
        reports.filter {
            if case .report(let r) = $0.content { return r.openAsks > 0 }
            return false
        }
    }

    /// Every report, newest first.
    public var reports: [FeedItem] {
        visibleHosts.flatMap(items(for:)).filter {
            if case .report = $0.content { return true }
            return false
        }.sorted { ($0.date ?? .distantPast) > ($1.date ?? .distantPast) }
    }

    /// Only a verified inbox for every host in the current filter can
    /// support an empty-state claim. A cached empty inbox proves nothing.
    public var hasFreshFeed: Bool {
        let visible = visibleHosts
        return !visible.isEmpty && visible.allSatisfy { host in
            guard let state = states[host.id], let pin = host.pinnedHostID,
                  let inbox = state.inbox, inbox.hostID == pin, !inbox.isIncomplete else { return false }
            return !state.syncing && !state.fromCache && state.error == nil
        }
    }

    public var isAnySyncing: Bool { states.values.contains { $0.syncing } }
}
