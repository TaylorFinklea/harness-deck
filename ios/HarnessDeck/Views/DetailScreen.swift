import HarnessDeckKit
import SwiftUI

/// Report or alert detail. Content is fetched live from the item's host and
/// rendered as inert native text. Every write goes through a confirmation
/// that names the host and spells out exactly what will be sent.
struct DetailScreen: View {
    @Environment(AppModel.self) private var app
    let item: FeedItem
    var blockID: String? = nil
    @State private var model: DetailModel?

    var body: some View {
        Group {
            if let model {
                DetailContent(model: model, blockID: blockID)
            } else {
                ProgressView()
            }
        }
        .navigationTitle(item.id.kind == .alert ? "Alert" : "Report")
        .navigationBarTitleDisplayMode(.inline)
        .task {
            if model == nil {
                let m = DetailModel(item: item, app: app)
                model = m
                await m.load()
            }
        }
    }
}

private struct DetailContent: View {
    @Bindable var model: DetailModel
    let blockID: String?
    @Environment(AppModel.self) private var app
    @State private var pendingWrite: WriteRequest?
    @State private var problem: String?

    private var hostName: String { app.host(model.item.hostRecordID)?.displayName ?? model.item.hostName }

    var body: some View {
        List {
            header
            if let banner = model.banner {
                Section { BannerRow(banner: banner, reload: reload) }
            }
            switch model.phase {
            case .loading:
                Section {
                    HStack { Spacer(); ProgressView("Loading from \(hostName)…"); Spacer() }
                        .padding(.vertical)
                }
            case .failed(let error):
                Section {
                    if case .http(status: 404, message: _) = error {
                        ContentUnavailableView("Item Unavailable", systemImage: "doc.questionmark",
                            description: Text("This item is no longer available on \(hostName)."))
                    } else {
                        ContentUnavailableView {
                            Label("Couldn't Load", systemImage: "wifi.exclamationmark")
                        } description: {
                            Text(error.localizedDescription)
                        } actions: {
                            Button("Try Again", action: reload)
                        }
                    }
                }
            case .loaded(let detail):
                if model.isLocked {
                    Section {
                        Label("Reload the item to check its latest state before making another change.",
                              systemImage: "lock")
                            .font(.footnote)
                    }
                }
                let requested = blockID.map { Data($0.utf8) }
                if let requested, let question = detail.questions.first(where: { $0.blockKey == requested }) {
                    ReportQuestions(questions: [question], model: model, onReview: review)
                } else if blockID != nil, model.banner == nil {
                    Section { Text("This question is no longer open. Showing the current report.") }
                }
                if !detail.text.isEmpty {
                    Section(model.item.id.kind == .alert ? "What happened" : "Report") {
                        if model.item.id.kind == .report {
                            ReportBody(text: detail.text)
                        } else {
                            Text(verbatim: detail.text).lineSpacing(4).textSelection(.enabled)
                        }
                    }
                }
                switch model.item.content {
                case .report:
                    ReportQuestions(questions: detail.questions.filter { $0.blockKey != requested }, model: model, onReview: review)
                case .alert:
                    AlertActions(detail: detail, model: model, onReview: review)
                }
                if !detail.notes.isEmpty {
                    Section("Notes") {
                        ForEach(Array(detail.notes.enumerated()), id: \.offset) { _, note in
                            NoteRow(note: note)
                        }
                    }
                }
            }
        }
        .scrollDismissesKeyboard(.immediately)
        .refreshable { await refreshDetail() }
        .disabled(model.isSending)
        .overlay {
            if model.isSending {
                ProgressView("Sending to \(hostName)…")
                    .padding()
                    .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 12))
            }
        }
        .confirmationDialog("Send to \(hostName)?", isPresented: isConfirming, titleVisibility: .visible,
                            presenting: pendingWrite) { write in
            Button("Send") {
                Task { await model.submit(write) }
            }
            Button("Cancel", role: .cancel) {}
        } message: { write in
            Text(write.summary)
        }
        .alert("Can't Send", isPresented: hasProblem) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(problem ?? "")
        }
    }

    @ViewBuilder private var header: some View {
        Section {
            VStack(alignment: .leading, spacing: 6) {
                Text(model.detail?.title.isEmpty == false ? model.detail!.title : model.item.title)
                    .font(.title3.weight(.semibold))
                    .textSelection(.enabled)
                Text(metaLine)
                    .font(.subheadline)
                    .foregroundStyle(.secondary)
                if let state = model.detail?.state {
                    Text(state.label)
                        .font(.subheadline.weight(.medium))
                }
            }
            .accessibilityElement(children: .combine)
            .accessibilityAddTraits(.isHeader)
        }
    }

    private var metaLine: String {
        var parts = [hostName, model.item.id.project]
        if case .report(let r) = model.item.content {
            if !r.harness.isEmpty { parts.append(r.harness) }
            if !r.verdict.isEmpty { parts.append(r.verdict) } else if !r.status.isEmpty { parts.append(r.statusLabel) }
        }
        if let date = model.item.date { parts.append(date.formatted(date: .abbreviated, time: .shortened)) }
        return parts.filter { !$0.isEmpty }.joined(separator: " · ")
    }

    private var isConfirming: Binding<Bool> {
        Binding(get: { pendingWrite != nil }, set: { if !$0 { pendingWrite = nil } })
    }

    private var hasProblem: Binding<Bool> {
        Binding(get: { problem != nil }, set: { if !$0 { problem = nil } })
    }

    private func review(_ make: () throws(WriteRequest.Problem) -> WriteRequest?) {
        do {
            if let w = try make() { pendingWrite = w }
        } catch {
            problem = error.localizedDescription
        }
    }

    private func reload() {
        Task { await refreshDetail() }
    }

    private func refreshDetail() async {
        let id = model.item.hostRecordID
        if app.states[id]?.error != nil { await app.refresh(id) }
        await model.load()
    }
}

private struct ReportBody: View {
    let text: String

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            ForEach(Array(ReportText.parts(text).enumerated()), id: \.offset) { _, part in
                switch part.style {
                case .heading:
                    Text(part.formatted).font(.headline).accessibilityAddTraits(.isHeader)
                case .bullet:
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        Text("•").foregroundStyle(.secondary).accessibilityHidden(true)
                        Text(part.formatted)
                    }
                case .code:
                    Text(verbatim: part.text)
                        .font(.system(.callout, design: .monospaced))
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.quaternary, in: RoundedRectangle(cornerRadius: 8))
                case .body:
                    Text(part.formatted)
                }
            }
        }
        .lineSpacing(4)
        .textSelection(.enabled)
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

private struct BannerRow: View {
    let banner: DetailModel.Banner
    let reload: () -> Void

    var body: some View {
        switch banner {
        case .sent(let host):
            Label("Sent to \(host).", systemImage: "checkmark.circle.fill")
                .foregroundStyle(.green)
        case .conflict:
            Label {
                Text("This changed on the host since you opened it. The latest version is shown — review it and confirm again.")
            } icon: {
                Image(systemName: "arrow.triangle.2.circlepath").foregroundStyle(.orange)
            }
        case .uncertain(let detail):
            VStack(alignment: .leading, spacing: 8) {
                Label {
                    Text("Couldn't confirm whether the host received this. Nothing will be resent automatically.")
                } icon: {
                    Image(systemName: "questionmark.circle.fill").foregroundStyle(.orange)
                }
                if !detail.isEmpty {
                    Text(detail).font(.footnote).foregroundStyle(.secondary)
                }
                Button("Reload to Check", action: reload)
                    .buttonStyle(.bordered)
            }
        case .failed(let message):
            Label {
                Text(message.isEmpty ? "The host didn't accept this." : message)
            } icon: {
                Image(systemName: "xmark.octagon.fill").foregroundStyle(.red)
            }
        }
    }
}

private struct NoteRow: View {
    let note: AlertNote

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            Text(header)
                .font(.footnote)
                .foregroundStyle(.secondary)
            Text(verbatim: note.text)
                .textSelection(.enabled)
        }
        .accessibilityElement(children: .combine)
    }

    private var header: String {
        var parts: [String] = []
        if !note.by.isEmpty { parts.append(note.by) }
        if !note.kind.isEmpty { parts.append(note.kind) }
        if let d = note.atDate { parts.append(d.formatted(date: .abbreviated, time: .shortened)) }
        return parts.joined(separator: " · ")
    }
}

/// Multiline fields need an explicit way to reveal actions below the keyboard.
private struct ResponseField: View {
    let prompt: LocalizedStringKey
    @Binding var text: String
    @FocusState private var editing: Bool

    var body: some View {
        TextField(prompt, text: $text, axis: .vertical)
            .focused($editing)
            .toolbar {
                if editing {
                    ToolbarItemGroup(placement: .keyboard) {
                        Spacer()
                        Button("Done") { editing = false }
                    }
                }
            }
    }
}

// MARK: - Alert actions

private struct AlertActions: View {
    let detail: DetailResponse
    let model: DetailModel
    let onReview: ((() throws(WriteRequest.Problem) -> WriteRequest?)) -> Void
    @State private var note = ""

    private var actions: [AlertAction] { detail.state?.availableActions ?? [] }

    var body: some View {
        Section {
            ResponseField(prompt: "Note (optional)", text: $note)
                .lineLimit(1...6)
            ForEach(actions, id: \.self) { action in
                Button {
                    onReview { () throws(WriteRequest.Problem) in try model.makeAlertWrite(action: action, note: note) }
                } label: {
                    Label(note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? action.title : "\(action.title) with Note",
                          systemImage: action.systemImage)
                }
            }
            Button {
                onReview { () throws(WriteRequest.Problem) in try model.makeAlertWrite(action: nil, note: note) }
            } label: {
                Label("Add Note", systemImage: "text.bubble")
            }
            .disabled(note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
        } header: {
            Text("Respond")
        } footer: {
            Text("Notes add context to this alert. They don’t start an agent.")
            if actions.isEmpty, case .unknown = detail.state ?? .unknown("") {
                Text("This alert is in a state the app doesn't recognise, so only notes can be added here.")
            }
        }
        .disabled(!model.canWrite)
        .onChange(of: model.banner) { _, banner in
            if case .sent = banner { note = "" }
        }
    }
}

// MARK: - Report questions

private struct ReportQuestions: View {
    let questions: [Question]
    let model: DetailModel
    let onReview: ((() throws(WriteRequest.Problem) -> WriteRequest?)) -> Void

    var body: some View {
        ForEach(questions, id: \.blockKey) { question in
            QuestionSection(question: question, enabled: model.canWrite) { value, values, note in
                onReview { () throws(WriteRequest.Problem) in
                    try model.makeAnswer(question: question, value: value, values: values, note: note)
                }
            }
        }
    }
}

private struct QuestionSection: View {
    let question: Question
    let enabled: Bool
    let review: (_ value: String, _ values: [String], _ note: String) -> Void

    @State private var choice: String?
    @State private var picks: Set<String> = []
    @State private var text = ""
    @State private var note = ""

    var body: some View {
        Section {
            switch question.mode {
            case nil:
                Label("This question type can only be answered on the dashboard.", systemImage: "info.circle")
                    .font(.footnote)
            case .text:
                ResponseField(prompt: "Your answer", text: $text)
                    .lineLimit(2...10)
                reviewButton
            case .multi:
                ForEach(question.options, id: \.self) { option in
                    OptionRow(title: option, selected: picks.contains(option), multiple: true) {
                        if picks.contains(option) { picks.remove(option) } else { picks.insert(option) }
                    }
                }
                noteField
                reviewButton
            case .choice, .yesno, .decision, .approval:
                ForEach(question.effectiveOptions, id: \.self) { option in
                    OptionRow(title: OptionLabel.display(option, mode: question.mode), selected: choice == option,
                              multiple: false) {
                        choice = option
                    }
                }
                noteField
                reviewButton
            }
        } header: {
            Text(verbatim: question.prompt.isEmpty ? "Question" : question.prompt)
                .textCase(nil)
                .font(.headline)
                .foregroundStyle(.primary)
        } footer: {
            if question.mode == .multi { Text("Choose one or more.") }
        }
        .disabled(!enabled)
    }

    private var noteField: some View {
        ResponseField(prompt: "Note (optional)", text: $note)
            .lineLimit(1...4)
    }

    private var reviewButton: some View {
        Button {
            review(choice ?? text, Array(picks), note)
        } label: {
            Text("Review Answer…")
                .frame(maxWidth: .infinity)
        }
        .buttonStyle(.borderedProminent)
        .disabled(!hasAnswer)
        .listRowBackground(Color.clear)
        .listRowInsets(EdgeInsets())
    }

    private var hasAnswer: Bool {
        switch question.mode {
        case .text: !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        case .multi: !picks.isEmpty
        case nil: false
        default: choice != nil
        }
    }
}

private struct OptionRow: View {
    let title: String
    let selected: Bool
    let multiple: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack {
                Image(systemName: multiple
                      ? (selected ? "checkmark.square.fill" : "square")
                      : (selected ? "largecircle.fill.circle" : "circle"))
                    .foregroundStyle(selected ? Color.accentColor : Color.secondary)
                    .accessibilityHidden(true)
                Text(verbatim: title)
                    .foregroundStyle(.primary)
                Spacer()
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(selected ? .isSelected : [])
    }
}

enum OptionLabel {
    static func display(_ option: String, mode: Question.Mode?) -> String {
        switch (mode, option) {
        case (.yesno, "yes"): "Yes"
        case (.yesno, "no"): "No"
        case (.approval, "approved"): "Approve"
        case (.approval, "changes-requested"): "Request Changes"
        default: option
        }
    }
}
