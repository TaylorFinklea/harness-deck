import HarnessDeckKit
import SwiftUI

struct HostsView: View {
    @Environment(AppModel.self) private var app
    @State private var adding = false
    @State private var removing: HostRecord?
    @State private var removalFailed = false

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
                Button("Remove Host", role: .destructive) { removalFailed = !app.removeHost(host.id) }
            } message: { _ in
                Text("Its saved summaries are deleted from this iPhone. Nothing changes on the host.")
            }
        }
    }

    private var isRemoving: Binding<Bool> {
        Binding(get: { removing != nil }, set: { if !$0 { removing = nil } })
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
                    if app.removeHost(hostID) { dismiss() } else { removalFailed = true }
                }
            } message: {
                Text("Its saved summaries are deleted from this iPhone. Nothing changes on the host.")
            }
        } else {
            ContentUnavailableView("Host Removed", systemImage: "desktopcomputer")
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
