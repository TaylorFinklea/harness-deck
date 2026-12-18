import Foundation

// Wire models for harness-deck remote API v1.
//
// Decoding is deliberately lenient, matching the server's own "graceful
// degradation" rule: unknown fields are ignored, a missing or null string is
// "", a missing or null list is [], a missing number is 0, and a malformed
// element inside a list is dropped rather than failing the whole response. A
// host running a newer server therefore still renders on an older app.

// MARK: - Inbox

/// `GET /api/v1/inbox`.
public struct InboxResponse: Codable, Equatable, Sendable {
    public var hostID: String
    public var name: String
    public var reports: [ReportSummary]
    public var alerts: [AlertSummary]
    /// Keep readable rows, but never infer an empty inbox from a partial response.
    public private(set) var isIncomplete = false
    /// Present only when the host can send iPhone notifications. Live data:
    /// it is never written to the summary cache.
    public var pushVersion: String?
    /// References for open items that may have notified this iPhone. Live
    /// data, never cached; only used to resolve a notification tap.
    public var notificationRefs: [NotificationRef] = []

    public init(hostID: String, name: String, reports: [ReportSummary] = [], alerts: [AlertSummary] = []) {
        self.hostID = hostID
        self.name = name
        self.reports = reports
        self.alerts = alerts
    }

    // The encoder only writes these keys, so push fields never reach disk.
    enum CodingKeys: String, CodingKey {
        case hostID = "host_id", name, reports, alerts
    }

    enum PushKeys: String, CodingKey {
        case pushVersion = "push_version", notificationRefs = "notification_refs"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        hostID = c.lenientString(.hostID)
        name = c.lenientString(.name)
        var dropped = false
        reports = c.inboxRows(.reports, dropped: &dropped)
        alerts = c.inboxRows(.alerts, dropped: &dropped)
        isIncomplete = dropped || reports.contains { !$0.isAddressable || !$0.hasAskCount }
            || alerts.contains { !$0.isAddressable }
        let push = try decoder.container(keyedBy: PushKeys.self)
        let version = (try? push.decodeIfPresent(String.self, forKey: .pushVersion)) ?? nil
        pushVersion = version.flatMap { $0.isEmpty ? nil : $0 }
        // Absent, null and malformed all mean "no references".
        notificationRefs = push.lenientArray(.notificationRefs).filter(\.isValid)
    }
}

/// One `notification_refs` entry: an opaque host-made reference to an open
/// item, with the identifiers needed to open it.
public struct NotificationRef: Decodable, Equatable, Hashable, Sendable {
    public var ref: String
    public var kind: ItemKey.Kind
    public var project: String
    public var id: String
    public var blockID: String?

    public init(ref: String, kind: ItemKey.Kind, project: String, id: String, blockID: String? = nil) {
        self.ref = ref
        self.kind = kind
        self.project = project
        self.id = id
        self.blockID = blockID
    }

    enum CodingKeys: String, CodingKey { case ref, kind, project, id, blockID = "block_id" }

    /// 64 lowercase hex characters, the only reference form the app accepts.
    public static func isRef(_ s: String) -> Bool {
        s.utf8.count == 64 && s.utf8.allSatisfy { (0x30...0x39).contains($0) || (0x61...0x66).contains($0) }
    }

    /// Report refs name their block; alert refs never do.
    var isValid: Bool {
        Self.isRef(ref) && !project.isEmpty && !id.isEmpty
            && (kind == .report ? blockID?.isEmpty == false : blockID == nil)
    }
}

public struct ReportSummary: Codable, Equatable, Hashable, Sendable {
    public var project: String
    public var run: String
    public var title: String
    public var created: String
    public var harness: String
    public var status: String
    public var verdict: String
    public var openAsks: Int
    fileprivate var hasAskCount = true

    public init(project: String, run: String, title: String = "", created: String = "",
                harness: String = "", status: String = "", verdict: String = "", openAsks: Int = 0) {
        self.project = project
        self.run = run
        self.title = title
        self.created = created
        self.harness = harness
        self.status = status
        self.verdict = verdict
        self.openAsks = openAsks
    }

    enum CodingKeys: String, CodingKey {
        case project, run, title, created, harness, status, verdict
        case openAsks = "open_asks"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        project = c.lenientString(.project)
        run = c.lenientString(.run)
        title = c.lenientString(.title)
        created = c.lenientString(.created)
        harness = c.lenientString(.harness)
        status = c.lenientString(.status)
        verdict = c.lenientString(.verdict)
        let count = Int(c.lenientString(.openAsks))
        hasAskCount = (count ?? -1) >= 0
        openAsks = max(0, count ?? 0)
    }

    public var createdDate: Date? { RFC3339.parse(created) }
    /// A summary without both path components cannot be opened; it is hidden.
    public var isAddressable: Bool { !project.isEmpty && !run.isEmpty }
}

public struct AlertSummary: Codable, Equatable, Hashable, Sendable {
    public var project: String
    public var id: String
    public var state: AlertState
    public var severity: String
    public var title: String
    public var count: Int
    public var updated: String
    public var pending: Int

    public init(project: String, id: String, state: AlertState = .open, severity: String = "",
                title: String = "", count: Int = 1, updated: String = "", pending: Int = 0) {
        self.project = project
        self.id = id
        self.state = state
        self.severity = severity
        self.title = title
        self.count = count
        self.updated = updated
        self.pending = pending
    }

    enum CodingKeys: String, CodingKey {
        case project, id, state, severity, title, count, updated, pending
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        project = c.lenientString(.project)
        id = c.lenientString(.id)
        state = AlertState(rawValue: c.lenientString(.state))
        severity = c.lenientString(.severity)
        title = c.lenientString(.title)
        count = max(0, c.lenientInt(.count))
        updated = c.lenientString(.updated)
        pending = max(0, c.lenientInt(.pending))
    }

    public var updatedDate: Date? { RFC3339.parse(updated) }
    public var isAddressable: Bool { !project.isEmpty && !id.isEmpty }

    /// Sort rank: lower is more urgent. Unknown severities sort with "info".
    public var severityRank: Int {
        switch severity.lowercased() {
        case "critical", "error": return 0
        case "warning", "warn": return 1
        default: return 2
        }
    }
}

/// An alert's lifecycle state. Anything the app does not recognise is kept
/// verbatim as `.unknown` so it is shown, never coerced into a state that
/// would offer the wrong actions.
public enum AlertState: Codable, Equatable, Hashable, Sendable {
    case open, acked, resolved
    case unknown(String)

    public init(rawValue: String) {
        switch rawValue.lowercased() {
        case "open": self = .open
        case "acked": self = .acked
        case "resolved": self = .resolved
        default: self = .unknown(rawValue)
        }
    }

    public var rawValue: String {
        switch self {
        case .open: "open"
        case .acked: "acked"
        case .resolved: "resolved"
        case .unknown(let s): s
        }
    }

    public var isActive: Bool { self == .open || self == .acked }

    /// The state-changing actions that make sense from this state. An unknown
    /// state offers none: the app cannot reason about it, so it does not guess.
    public var availableActions: [AlertAction] {
        switch self {
        case .open: [.ack, .resolve]
        case .acked: [.resolve]
        case .resolved: [.reopen]
        case .unknown: []
        }
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        self.init(rawValue: (try? c.decode(String.self)) ?? "")
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        try c.encode(rawValue)
    }
}

// MARK: - Detail

/// `GET /api/v1/reports/{project}/{run}` and `GET /api/v1/alerts/{project}/{id}`.
public struct DetailResponse: Codable, Equatable, Sendable {
    public var hostID: String
    public var version: String
    public var title: String
    public var text: String
    /// Alerts only; nil for reports or when absent.
    public var state: AlertState?
    public var notes: [AlertNote]
    public var questions: [Question]

    public init(hostID: String, version: String, title: String = "", text: String = "",
                state: AlertState? = nil, notes: [AlertNote] = [], questions: [Question] = []) {
        self.hostID = hostID
        self.version = version
        self.title = title
        self.text = text
        self.state = state
        self.notes = notes
        self.questions = questions
    }

    enum CodingKeys: String, CodingKey {
        case hostID = "host_id", version, title, text, state, notes, questions
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        hostID = c.lenientString(.hostID)
        version = c.lenientString(.version)
        title = c.lenientString(.title)
        text = c.lenientString(.text)
        let rawState = c.lenientString(.state)
        state = rawState.isEmpty ? nil : AlertState(rawValue: rawState)
        notes = c.lenientArray(.notes)
        questions = c.lenientArray(.questions).filter { !$0.id.isEmpty }
    }
}

public struct AlertNote: Codable, Equatable, Hashable, Sendable {
    public var by: String
    public var kind: String
    public var text: String
    public var at: String

    public init(by: String = "", kind: String = "", text: String = "", at: String = "") {
        self.by = by
        self.kind = kind
        self.text = text
        self.at = at
    }

    enum CodingKeys: String, CodingKey { case by, kind, text, at }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        by = c.lenientString(.by)
        kind = c.lenientString(.kind)
        text = c.lenientString(.text)
        at = c.lenientString(.at)
    }

    public var atDate: Date? { RFC3339.parse(at) }
}

public struct Question: Codable, Equatable, Hashable, Identifiable, Sendable {
    public enum Mode: String, Codable, Sendable, CaseIterable {
        case choice, multi, text, yesno, decision, approval
    }

    public var id: String
    public var prompt: String
    /// nil when the server sent a mode this app does not know; such a
    /// question is shown read-only with a pointer to the dashboard.
    public var mode: Mode?
    public var rawMode: String
    public var options: [String]

    public init(id: String, prompt: String = "", mode: Mode, options: [String] = []) {
        self.id = id
        self.prompt = prompt
        self.mode = mode
        self.rawMode = mode.rawValue
        self.options = options
    }

    enum CodingKeys: String, CodingKey { case id, prompt, mode, options }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = c.lenientString(.id)
        prompt = c.lenientString(.prompt)
        rawMode = c.lenientString(.mode)
        mode = Mode(rawValue: rawMode.isEmpty ? "text" : rawMode)
        let opts: [String] = c.lenientArray(.options)
        // Duplicate or empty options cannot be told apart in the UI.
        var seen = Set<String>()
        options = opts.filter { !$0.isEmpty && seen.insert($0).inserted }
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(id, forKey: .id)
        try c.encode(prompt, forKey: .prompt)
        try c.encode(rawMode, forKey: .mode)
        try c.encode(options, forKey: .options)
    }

    /// The answers the host will accept for single-value modes. yesno and
    /// approval fall back to the server's fixed vocabulary when the host
    /// sends no options.
    public var effectiveOptions: [String] {
        switch mode {
        case .yesno: options.isEmpty ? ["yes", "no"] : options
        case .approval: options.isEmpty ? ["approved", "changes-requested"] : options
        default: options
        }
    }
}

// MARK: - Lenient decoding helpers

extension KeyedDecodingContainer {
    func lenientString(_ key: Key) -> String {
        if let s = try? decodeIfPresent(String.self, forKey: key) { return s }
        if let i = try? decodeIfPresent(Int.self, forKey: key) { return String(i) }
        return ""
    }

    func lenientInt(_ key: Key) -> Int {
        if let i = try? decodeIfPresent(Int.self, forKey: key) { return i }
        if let d = try? decodeIfPresent(Double.self, forKey: key), d.isFinite,
           d > Double(Int.min), d < Double(Int.max) { return Int(d) }
        if let s = try? decodeIfPresent(String.self, forKey: key), let i = Int(s) { return i }
        return 0
    }

    func lenientArray<T: Decodable>(_ key: Key) -> [T] {
        guard let lossy = try? decodeIfPresent(LossyArray<T>.self, forKey: key) else { return [] }
        return lossy.elements
    }

    func inboxRows<T: Decodable>(_ key: Key, dropped: inout Bool) -> [T] {
        // Go encodes a nil slice as null. A missing or unreadable field is different.
        if (try? decodeNil(forKey: key)) == true { return [] }
        guard let rows = try? decode(LossyArray<T>.self, forKey: key) else {
            dropped = true
            return []
        }
        if rows.dropped { dropped = true }
        return rows.elements
    }
}

/// Decodes an array while tracking whether any element failed to decode.
struct LossyArray<T: Decodable>: Decodable {
    var elements: [T]
    var dropped = false

    /// Accepts any JSON value without reading it, so decoding it always
    /// succeeds and advances the container past a bad element.
    private struct Skip: Decodable {
        init(from decoder: Decoder) throws {}
    }

    init(from decoder: Decoder) throws {
        var c = try decoder.unkeyedContainer()
        var out: [T] = []
        while !c.isAtEnd {
            if let v = try? c.decode(T.self) {
                out.append(v)
            } else {
                dropped = true
                if (try? c.decode(Skip.self)) == nil { break }
            }
        }
        elements = out
    }
}

// MARK: - Dates

public enum RFC3339 {
    public static func parse(_ s: String) -> Date? {
        guard !s.isEmpty else { return nil }
        if let d = try? Date(s, strategy: Date.ISO8601FormatStyle(includingFractionalSeconds: true)) { return d }
        return try? Date(s, strategy: Date.ISO8601FormatStyle())
    }
}
