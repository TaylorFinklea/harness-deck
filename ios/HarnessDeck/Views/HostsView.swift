import HarnessDeckKit
import SwiftUI

struct HostsView: View {
    @Environment(AppModel.self) private var app
    @State private var adding = false
    @State private var removing: HostRecord?
    @State private var removalFailed = false
    @State private var stillNotifying: HostRecord?

    var body: some View {
        NavigationStack {
            List {
                if !app.hosts.isEmpty {
                    Section {
                        ForEach(app.hosts) { host in
                            NavigationLink(value: host.id) { HostRow(host: host, state: app.states[host.id]) }
                                .swipeActions {
                                    Button("Remove", systemImage: "trash", role: .destructive) { removing = host }
                                }
                        }
                    } footer: {
                        Text("Each host is synced on its own. Summaries are saved on this iPhone for offline viewing, excluded from backups, and deleted when you remove the host.")
                    }
                }
            }
            .overlay {
                if app.hosts.isEmpty {
                    ContentUnavailableView {
                        Label("No Hosts", systemImage: "desktopcomputer")
                    } description: {
                        Text("Connect this iPhone to your tailnet with the Tailscale app, then add a computer sharing its Harness Deck inbox.")
                    } actions: {
                        Button("Add Host") { adding = true }.buttonStyle(.borderedProminent)
                    }
                }
            }
            .refreshable { await app.refreshAll() }
            .navigationTitle("Hosts")
            .navigationDestination(for: UUID.self) { HostDetailView(hostID: $0) }
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button("Add Host", systemImage: "plus") { adding = true }
                }
            }
            .sheet(isPresented: $adding) { AddHostView() }
            .alert("Couldn’t remove host", isPresented: $removalFailed) {
                Button("OK", role: .cancel) {}
            } message: {
                Text("The host is still connected. Check available storage and try again.")
            }
            .confirmationDialog("Remove \(removing?.displayName ?? "host")?", isPresented: isRemoving,
                                titleVisibility: .visible, presenting: removing) { host in
                Button("Remove Host", role: .destructive) {
                    Task {
                        if await app.turnOffPushBeforeRemoval(host.id) { removalFailed = !app.removeHost(host.id) }
                        else { stillNotifying = host }
                    }
                }
            } message: { _ in
                Text(RemovalNote.text)
            }
            .alert("Notifications May Continue", isPresented: isStillNotifying, presenting: stillNotifying) { host in
                Button("Remove Anyway", role: .destructive) { removalFailed = !app.removeHost(host.id) }
                Button("Keep Host", role: .cancel) {}
            } message: { host in
                Text(StillNotifying.message(host.displayName))
            }
        }
    }

    private var isRemoving: Binding<Bool> {
        Binding(get: { removing != nil }, set: { if !$0 { removing = nil } })
    }

    private var isStillNotifying: Binding<Bool> {
        Binding(get: { stillNotifying != nil }, set: { if !$0 { stillNotifying = nil } })
    }
}

private struct HostRow: View {
    let host: HostRecord
    let state: HostState?

    var body: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(host.displayName).font(.body.weight(.medium))
            Text(host.address).font(.footnote).foregroundStyle(.secondary)
            HostStatusLine(host: host, state: state).font(.footnote)
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
    }
}

struct HostStatusLine: View {
    let host: HostRecord
    let state: HostState?

    var body: some View {
        if state?.syncing == true {
            Label("Syncing…", systemImage: "arrow.triangle.2.circlepath")
                .foregroundStyle(.secondary)
        } else if let error = state?.error {
            Label(error.localizedDescription, systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(.orange)
                .lineLimit(3)
            if state?.inbox?.isIncomplete == true {
                Text("Only partial results are available.").foregroundStyle(.secondary)
            }
        } else if state?.inbox?.isIncomplete == true {
            Label("Some items couldn’t be read. Try syncing again.", systemImage: "exclamationmark.triangle.fill")
                .foregroundStyle(.orange)
        } else if let last = host.lastSync {
            Label("Synced \(last.formatted(.relative(presentation: .named)))", systemImage: "checkmark.circle")
                .foregroundStyle(.secondary)
        } else {
            Label("Not synced yet", systemImage: "circle.dashed")
                .foregroundStyle(.secondary)
        }
    }
}

private struct HostDetailView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    let hostID: UUID
    @State private var confirmRemove = false
    @State private var removalFailed = false
    @State private var stillNotifying = false

    var body: some View {
        if let host = app.host(hostID) {
            List {
                Section {
                    LabeledContent("Name", value: host.displayName)
                    LabeledContent("Address") { Text(verbatim: host.baseURL.absoluteString).textSelection(.enabled) }
                    LabeledContent("Added", value: host.added.formatted(date: .abbreviated, time: .shortened))
                }
                Section {
                    HostStatusLine(host: host, state: app.states[hostID])
                    Button("Sync Now", systemImage: "arrow.clockwise") {
                        Task { await app.refresh(hostID) }
                    }
                    .disabled(app.states[hostID]?.syncing == true)
                } header: {
                    Text("Sync")
                }
                if app.pushSupported, host.pinnedHostID != nil {
                    PushSection(host: host)
                }
                Section {
                    LabeledContent("Host ID") {
                        Text(verbatim: host.pinnedHostID ?? "—")
                            .font(.footnote.monospaced())
                            .textSelection(.enabled)
                    }
                } header: {
                    Text("Identity")
                } footer: {
                    Text("Saved the first time this host connected. Responses from any other server at this address are refused. If you reinstall harness-deck on this computer, remove the host and add it again.")
                }
                Section {
                    Button("Remove Host", role: .destructive) { confirmRemove = true }
                }
            }
            .navigationTitle(host.displayName)
            .navigationBarTitleDisplayMode(.inline)
            .alert("Couldn’t remove host", isPresented: $removalFailed) {
                Button("OK", role: .cancel) {}
            } message: {
                Text("The host is still connected. Check available storage and try again.")
            }
            .confirmationDialog("Remove \(host.displayName)?", isPresented: $confirmRemove, titleVisibility: .visible) {
                Button("Remove Host", role: .destructive) {
                    Task {
                        if await app.turnOffPushBeforeRemoval(hostID) { remove() } else { stillNotifying = true }
                    }
                }
            } message: {
                Text(RemovalNote.text)
            }
            .alert("Notifications May Continue", isPresented: $stillNotifying) {
                Button("Remove Anyway", role: .destructive, action: remove)
                Button("Keep Host", role: .cancel) {}
            } message: {
                Text(StillNotifying.message(host.displayName))
            }
        } else {
            ContentUnavailableView("Host Removed", systemImage: "desktopcomputer")
        }
    }

    private func remove() {
        if app.removeHost(hostID) { dismiss() } else { removalFailed = true }
    }
}

private enum RemovalNote {
    static let text = "If this computer notifies this iPhone, it’s asked to stop first. Saved summaries are deleted from this iPhone. Reports and alerts stay on the computer."
}

private enum StillNotifying {
    static func message(_ name: String) -> String {
        "\(name) didn’t confirm that it stopped notifying this iPhone. If you remove it now, it may keep sending notifications until you turn them off on that computer."
    }
}

/// One host's opt-in and its delivery state. Each host is separate.
private struct PushSection: View {
    @Environment(AppModel.self) private var app
    let host: HostRecord

    private var wanted: Bool { host.push?.wanted ?? false }
    /// Only a live inbox from this launch says whether the host offers it.
    private var offered: Bool {
        guard let state = app.states[host.id] else { return false }
        return !state.fromCache && state.inbox?.pushVersion != nil
    }

    var body: some View {
        Section {
            Toggle("Notify This iPhone", isOn: Binding(
                get: { wanted },
                set: { on in Task { await app.setPush(on, for: host.id) } }))
                // Turning off is always possible; turning on needs a host that offers it.
                .disabled(!wanted && !offered)
            PushDeliveryRow(hostID: host.id)
        } header: {
            Text("Notifications")
        } footer: {
            Text(offered || wanted
                 ? "A generic alert when a decision, approval or critical alert needs you. Titles, projects and addresses aren’t sent through Apple. The item is read from this computer when you tap."
                 : "Available after this computer is set up for iPhone notifications and syncs.")
        }
    }
}

private struct PushDeliveryRow: View {
    @Environment(AppModel.self) private var app
    @Environment(\.openURL) private var openURL
    let hostID: UUID

    var body: some View {
        let delivery = app.pushDelivery(hostID)
        switch delivery {
        case .off:
            Label("Off", systemImage: "bell.slash").foregroundStyle(.secondary)
        case .updating:
            HStack(spacing: 8) {
                ProgressView()
                Text("Updating…").foregroundStyle(.secondary)
            }
        case .on:
            Label("On", systemImage: "bell.badge").foregroundStyle(.green)
        case .waitingForToken:
            Label("Waiting for this iPhone to register…", systemImage: "hourglass").foregroundStyle(.secondary)
        case .turningOff:
            VStack(alignment: .leading, spacing: 8) {
                Label("Not confirmed off. This computer may still send notifications until it’s reachable.",
                      systemImage: "exclamationmark.triangle.fill")
                    .foregroundStyle(.orange)
                Button("Try Again", systemImage: "arrow.clockwise") {
                    Task { await app.setPush(false, for: hostID) }
                }
                .buttonStyle(.borderless)
            }
        case .problem(let issue):
            VStack(alignment: .leading, spacing: 8) {
                Label(Self.text(issue), systemImage: "exclamationmark.triangle.fill").foregroundStyle(.orange)
                if issue == .refused, app.host(hostID)?.push?.wanted == true {
                    Button("Try Again", systemImage: "arrow.clockwise") {
                        Task { await app.setPush(true, for: hostID) }
                    }
                    .buttonStyle(.borderless)
                }
                if issue == .notAllowed, let url = URL(string: UIApplication.openNotificationSettingsURLString) {
                    Button("Open Settings") { openURL(url) }.buttonStyle(.borderless)
                }
            }
        }
    }

    static func text(_ issue: PushIssue) -> String {
        switch issue {
        case .unavailable: "This computer isn’t set up for iPhone notifications."
        case .notAllowed: "Notifications for Harness Deck are off in Settings."
        case .refused: "The computer declined the update. Check whether another iPhone gets its notifications before trying again."
        case .rejected: "The computer didn’t accept the request."
        case .unreachable: "Couldn’t confirm with the computer. The app tries again when it opens."
        case .noToken: "This iPhone couldn’t register for notifications. Try again later."
        case .saveFailed: "Couldn’t save this setting. Check available storage."
        }
    }
}

struct AddHostView: View {
    @Environment(AppModel.self) private var app
    @Environment(\.dismiss) private var dismiss
    @State private var address = ""
    @State private var connecting = false
    @State private var error: String?
    @FocusState private var focused: Bool

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("mac.your-tailnet.ts.net", text: $address)
                        .keyboardType(.URL)
                        .textContentType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .submitLabel(.go)
                        .focused($focused)
                        .onSubmit(connect)
                        .accessibilityLabel("Host address")
                } header: {
                    Text("Tailscale Address")
                } footer: {
                    Text("Open Hosts → Connection on the computer and turn on sharing. Copy its HTTPS address here. Built-in Tailscale uses port 443. For system Tailscale, include :7420.")
                }
                Section("Before connecting") {
                    Label("Use the same Tailscale account on both devices.", systemImage: "person.crop.circle")
                    Label("Keep the computer awake and connected during setup.", systemImage: "desktopcomputer")
                }
                if let error {
                    Section {
                        Label(error, systemImage: "exclamationmark.triangle.fill")
                            .foregroundStyle(.red)
                    }
                }
            }
            .navigationTitle("Add Host")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    if connecting {
                        ProgressView().accessibilityLabel("Connecting")
                    } else {
                        Button("Add", action: connect)
                            .disabled(address.trimmingCharacters(in: .whitespaces).isEmpty)
                    }
                }
            }
            .disabled(connecting)
            .onAppear { focused = true }
        }
        .interactiveDismissDisabled(connecting)
    }

    private func connect() {
        guard !connecting else { return }
        connecting = true
        error = nil
        Task {
            do {
                try await app.addHost(address)
                dismiss()
            } catch {
                self.error = error.localizedDescription
            }
            connecting = false
        }
    }
}
