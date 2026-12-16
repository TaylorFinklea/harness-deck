import Foundation

/// A state change the phone may make to an alert. Notes are sent with an
/// empty action. Nothing else — instructions to agents, fixers, deletion,
/// terminal access — is reachable from the app.
public enum AlertAction: String, Codable, Sendable, CaseIterable {
    case ack, resolve, reopen

    public var title: String {
        switch self {
        case .ack: "Acknowledge"
        case .resolve: "Resolve"
        case .reopen: "Reopen"
        }
    }

    public var systemImage: String {
        switch self {
        case .ack: "hand.raised"
        case .resolve: "checkmark.circle"
        case .reopen: "arrow.uturn.backward.circle"
        }
    }
}

/// Upper bound on any free-text answer or note, matching the server's limit
/// on answers routed to agents.
public let maxFreeTextBytes = 4096

/// A validated write, ready to send. Construct through the `make` functions so
/// an invalid answer never reaches the network.
public struct WriteRequest: Equatable, Sendable {
    public let path: APIPath
    public let body: [String: JSONValue]
    /// Human-readable summary for the confirmation sheet.
    public let summary: String

    public enum Problem: Error, Equatable, LocalizedError {
        case unknownMode
        case notAnOption(String)
        case noSelection
        case emptyText
        case tooLong
        case controlCharacters
        case actionNotAvailable
        case emptyNote

        public var errorDescription: String? {
            switch self {
            case .unknownMode: "This question type can only be answered on the dashboard."
            case .notAnOption(let v): "\u{201C}\(v)\u{201D} isn't one of the offered answers."
            case .noSelection: "Choose at least one option."
            case .emptyText: "Enter an answer."
            case .tooLong: "That's too long — keep it under 4 KB."
            case .controlCharacters: "Remove control characters from the text."
            case .actionNotAvailable: "That action isn't available for this alert's current state."
            case .emptyNote: "Enter a note."
            }
        }
    }

    /// An answer to one report question.
    public static func answer(project: String, run: String, hostID: String, version: String,
                              question: Question, value: String, values: [String] = [], note: String = "",
                              requestID: UUID = UUID()) throws(Problem) -> WriteRequest {
        guard let mode = question.mode else { throw .unknownMode }
        let note = note.trimmingCharacters(in: .whitespacesAndNewlines)
        try checkText(note, required: false)
        var body: [String: JSONValue] = [
            "host_id": .string(hostID), "version": .string(version),
            "request_id": .string(requestID.uuidString.lowercased()),
            "block": .string(question.id),
        ]
        let shown: String
        switch mode {
        case .multi:
            // Preserve the host's option order, drop duplicates.
            let picked = question.options.filter(values.contains)
            guard !picked.isEmpty else { throw .noSelection }
            if let bad = values.first(where: { !question.options.contains($0) }) { throw .notAnOption(bad) }
            let joined = picked.joined(separator: ", ")
            body["value"] = .string(joined)
            body["values"] = .array(picked.map(JSONValue.string))
            shown = joined
        case .text:
            let text = value.trimmingCharacters(in: .whitespacesAndNewlines)
            try checkText(text, required: true)
            body["value"] = .string(text)
            shown = text
        case .choice, .yesno, .decision, .approval:
            guard question.effectiveOptions.contains(value) else { throw .notAnOption(value) }
            body["value"] = .string(value)
            shown = value
        }
        if !note.isEmpty { body["note"] = .string(note) }
        var summary = "Answer \u{201C}\(question.prompt.isEmpty ? question.id : question.prompt)\u{201D} with \u{201C}\(shown)\u{201D}"
        if !note.isEmpty { summary += " and a note" }
        return WriteRequest(path: .report(project: project, run: run), body: body, summary: summary + ".")
    }

    /// An alert state change (optionally with a note) or, with `action ==
    /// nil`, a plain note. `state` is the state the user is looking at; an
    /// action that does not apply to it is refused locally.
    public static func alert(project: String, id: String, hostID: String, version: String,
                             state: AlertState?, action: AlertAction?, note: String = "",
                             requestID: UUID = UUID()) throws(Problem) -> WriteRequest {
        let note = note.trimmingCharacters(in: .whitespacesAndNewlines)
        try checkText(note, required: action == nil)
        if let action, !(state?.availableActions.contains(action) ?? false) { throw .actionNotAvailable }
        var body: [String: JSONValue] = [
            "host_id": .string(hostID), "version": .string(version),
            "request_id": .string(requestID.uuidString.lowercased()),
            "action": .string(action?.rawValue ?? ""),
            "kind": .string("comment"),
        ]
        if !note.isEmpty { body["text"] = .string(note) }
        let summary: String
        switch (action, note.isEmpty) {
        case (nil, _): summary = "Add a note to this alert."
        case (let a?, true): summary = "\(a.title) this alert."
        case (let a?, false): summary = "\(a.title) this alert and add a note."
        }
        return WriteRequest(path: .alert(project: project, id: id), body: body, summary: summary)
    }

    private static func checkText(_ s: String, required: Bool) throws(Problem) {
        if s.isEmpty {
            if required { throw .emptyText }
            return
        }
        guard s.utf8.count <= maxFreeTextBytes else { throw .tooLong }
        let allowedControls: Set<Unicode.Scalar> = ["\n", "\t"]
        if s.unicodeScalars.contains(where: { $0.properties.generalCategory == .control && !allowedControls.contains($0) }) {
            throw .controlCharacters
        }
    }
}

/// Minimal JSON value for request bodies, so encoding is explicit and
/// `Sendable` without `Any`.
public enum JSONValue: Codable, Equatable, Sendable {
    case string(String)
    case array([JSONValue])

    public func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .string(let s): try c.encode(s)
        case .array(let a): try c.encode(a)
        }
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if let s = try? c.decode(String.self) { self = .string(s) } else { self = .array(try c.decode([JSONValue].self)) }
    }
}
