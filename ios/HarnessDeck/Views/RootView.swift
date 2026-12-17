import HarnessDeckKit
import SwiftUI

enum AppTab: Hashable { case inbox, reports, hosts }

struct RootView: View {
    @Environment(AppModel.self) private var app
    @State private var tab: AppTab = .inbox
    @State private var adding = false

    var body: some View {
        TabView(selection: $tab) {
            InboxView(addHost: { adding = true })
                .tabItem { Label("Inbox", systemImage: "tray") }
                .badge(app.inboxAlerts.count + app.inboxQuestions.count)
                .tag(AppTab.inbox)
            ReportsView(addHost: { adding = true })
                .tabItem { Label("Reports", systemImage: "doc.text") }
                .tag(AppTab.reports)
            HostsView()
                .tabItem { Label("Hosts", systemImage: "desktopcomputer") }
                .tag(AppTab.hosts)
        }
        .sheet(isPresented: $adding) { AddHostView() }
    }
}

/// Toolbar menu that narrows the Inbox and Reports lists to one host.
struct HostFilterMenu: View {
    @Environment(AppModel.self) private var app

    var body: some View {
        if app.hosts.count > 1 || app.hostFilter != nil {
            menu
        }
    }

    private var menu: some View {
        @Bindable var app = app
        return Menu {
            Picker("Show", selection: $app.hostFilter) {
                Label("All Hosts", systemImage: "square.stack.3d.up").tag(UUID?.none)
                ForEach(app.hosts) { host in
                    Text(host.displayName).tag(UUID?.some(host.id))
                }
            }
        } label: {
            Label("Filter by Host",
                  systemImage: app.hostFilter == nil
                      ? "line.3.horizontal.decrease.circle"
                      : "line.3.horizontal.decrease.circle.fill")
        }
        .accessibilityValue(app.hostFilter.flatMap { app.host($0)?.displayName } ?? "All hosts")
    }
}

/// Explains which hosts have missing, incomplete or cached results.
struct HostSyncNotices: View {
    @Environment(AppModel.self) private var app

    private var notices: [(HostRecord, HostState)] {
        app.visibleHosts.compactMap { host in
            let state = app.states[host.id] ?? HostState()
            guard state.syncing || state.error != nil || state.fromCache || state.inbox?.isIncomplete != false
            else { return nil }
            return (host, state)
        }
    }

    var body: some View {
        if !notices.isEmpty {
            Section {
                ForEach(notices, id: \.0.id) { host, state in
                    if state.syncing || (state.error == nil && state.inbox == nil) {
                        HStack {
                            ProgressView()
                            Text("Checking \(host.displayName)…").foregroundStyle(.secondary)
                        }
                    } else {
                        VStack(alignment: .leading, spacing: 12) {
                            HostNoticeRow(host: host, state: state)
                            Button("Try Again", systemImage: "arrow.clockwise") {
                                Task { await app.refresh(host.id) }
                            }
                            .font(.subheadline)
                            .buttonStyle(.borderless)
                            .accessibilityLabel("Retry \(host.displayName)")
                        }
                    }
                }
            }
        }
    }
}

private struct HostNoticeRow: View {
    let host: HostRecord
    let state: HostState

    private var partial: Bool { state.inbox?.isIncomplete == true }
    private var warning: Bool { partial || state.error != nil }

    var body: some View {
        Label {
            VStack(alignment: .leading, spacing: 2) {
                Text(warning ? "\(host.displayName): couldn't sync" : "\(host.displayName): showing saved data")
                    .font(.subheadline.weight(.semibold))
                Group {
                    if let error = state.error {
                        if case .transport(let reason) = error {
                            Text(verbatim: reason)
                        } else {
                            Text(error.localizedDescription)
                        }
                    }
                    if partial {
                        Text("Showing partial results. Some items couldn’t be read.")
                    } else if let fetched = state.fetched {
                        Text("Showing saved results from \(fetched.formatted(.relative(presentation: .named))).")
                    } else {
                        Text("Never synced")
                    }
                }
                .font(.footnote)
                .foregroundStyle(.secondary)
            }
        } icon: {
            Image(systemName: warning ? "exclamationmark.triangle.fill" : "clock.arrow.circlepath")
                .foregroundStyle(warning ? Color.orange : Color.secondary)
        }
        .accessibilityElement(children: .combine)
    }
}

/// Shared empty state for when no host has been added yet.
struct NoHostsView: View {
    let addHost: () -> Void

    var body: some View {
        ContentUnavailableView {
            Label("Connect a Computer", systemImage: "desktopcomputer")
        } description: {
            Text("Read reports and answer your agents here. Add each computer separately so you can reach the others when one goes offline.")
        } actions: {
            Button("Add Host", action: addHost)
                .buttonStyle(.borderedProminent)
        }
    }
}

#if DEBUG
#Preview("Demo data") {
    RootView()
        .environment(Demo.model())
}
#endif
