import Foundation
import Observation

/// State for one report or alert detail screen.
///
/// The detail is always read live from its host. Writes are explicit, one at
/// a time, and never retried or queued:
/// - 200: the change landed; the detail and the host's inbox are refetched.
/// - 409: the item changed on the host; the detail is reloaded and the user
///   must review and confirm again.
/// - any outcome that may or may not have been applied (connection lost,
///   5xx, unreadable response) locks every action until a fresh read
///   succeeds, so the user decides again from the host's real state.
@MainActor
@Observable
public final class DetailModel {
    public enum Phase: Equatable {
        case loading
        case loaded(DetailResponse)
        case failed(APIError)
    }

    public enum Banner: Equatable {
        case sent(String)
        case conflict
        case uncertain(String)
        case failed(String)
    }

    public let item: FeedItem
    public private(set) var phase: Phase = .loading
    public private(set) var isLoading = false
    public private(set) var isSending = false
    /// Set after a write whose outcome is unknown; cleared by a successful reload.
    public private(set) var isLocked = false
    public var banner: Banner?

    @ObservationIgnored private weak var app: AppModel?
    private var authority: UUID?

    public init(item: FeedItem, app: AppModel) {
        self.item = item
        self.app = app
    }

    public var detail: DetailResponse? {
        if case .loaded(let d) = phase { return d }
        return nil
    }

    /// Writes are offered only for a freshly loaded detail, with nothing in
    /// flight and no unresolved uncertain write.
    public var canWrite: Bool {
        guard let state = app?.states[item.hostRecordID], state.error == nil,
              authority == state.authority else { return false }
        return detail != nil && !isLoading && !isSending && !isLocked
    }

    public func load() async {
        guard let app, let host = app.host(item.hostRecordID), !isLoading, !isSending else { return }
        let initial = app.states[host.id]?.authority
        let refreshID = app.states[host.id]?.refreshID
        isLoading = true
        defer { isLoading = false }
        do {
            let d = try await app.client.detail(item.path, host: host)
            guard app.states[host.id]?.authority == initial else {
                isLocked = true
                phase = .failed(.transport("The host changed while refreshing. Reload the item."))
                return
            }
            authority = initial
            phase = .loaded(d)
            isLocked = false
        } catch {
            switch error {
            case .identityMismatch, .missingIdentity:
                app.identityFailed(host.id, error: error)
            default:
                app.detailFailed(host.id, error: error, refreshID: refreshID)
            }
            // Keep showing a previously loaded detail, but only as context:
            // a lock stays until a read succeeds.
            isLocked = true
            if detail == nil { phase = .failed(error) } else { banner = .failed(error.errorDescription ?? "") }
        }
    }

    /// Builds the write against the detail currently shown, so its `version`
    /// and `host_id` are the ones the user reviewed.
    public func makeAnswer(question: Question, value: String, values: [String], note: String) throws(WriteRequest.Problem) -> WriteRequest? {
        guard let d = detail, case .report(let r) = item.content else { return nil }
        return try WriteRequest.answer(project: r.project, run: r.run, hostID: d.hostID, version: d.version,
                                       question: question, value: value, values: values, note: note)
    }

    public func makeAlertWrite(action: AlertAction?, note: String) throws(WriteRequest.Problem) -> WriteRequest? {
        guard let d = detail, case .alert(let a) = item.content else { return nil }
        return try WriteRequest.alert(project: a.project, id: a.id, hostID: d.hostID, version: d.version,
                                      state: d.state, action: action, note: note)
    }

    /// Sends a confirmed write. Returns true when the host accepted it.
    @discardableResult
    public func submit(_ write: WriteRequest) async -> Bool {
        guard let app, let host = app.host(item.hostRecordID), canWrite,
              write.body["version"] == .string(detail?.version ?? "") else { return false }
        isSending = true
        let refreshID = app.states[host.id]?.refreshID
        banner = nil
        do {
            try await app.client.send(write, host: host)
            isSending = false
            await load()
            await app.refresh(host.id, afterWrite: true)
            banner = .sent(host.displayName)
            return true
        } catch {
            isSending = false
            switch error {
            case .conflict:
                banner = .conflict
                await load()
            case let e where e.outcomeUncertain:
                app.detailFailed(host.id, error: e, refreshID: refreshID)
                isLocked = true
                banner = .uncertain(e.errorDescription ?? "")
            default:
                banner = .failed(error.errorDescription ?? "")
            }
            return false
        }
    }
}
