import HarnessDeckKit
import SwiftUI

enum AppTab: Hashable { case inbox, reports, hosts }

struct RootView: View {
    @Environment(AppModel.self) private var app
    @State private var tab: AppTab = .inbox

    var body: some View {
        TabView(selection: $tab) {
            InboxView(showHosts: { tab = .hosts })
                .tabItem { Label("Inbox", systemImage: "tray") }
                .badge(app.inboxAlerts.count + app.inboxQuestions.count)
                .tag(AppTab.inbox)
            ReportsView(showHosts: { tab = .hosts })
                .tabItem { Label("Reports", systemImage: "doc.text") }
                .tag(AppTab.reports)
            HostsView()
                .tabItem { Label("Hosts", systemImage: "desktopcomputer") }
                .tag(AppTab.hosts)
        }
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

/// Explains, per host, when what's on screen is not fresh: a host that
/// failed its last sync or whose data so far comes only from the cache.
struct HostSyncNotices: View {
    @Environment(AppModel.self) private var app

    private var notices: [(HostRecord, HostState)] {
        app.hosts
            .filter { app.hostFilter == nil || app.hostFilter == $0.id }
            .compactMap { host in
                guard let s = app.states[host.id], !s.syncing, s.error != nil || s.fromCache else { return nil }
                return (host, s)
            }
    }

    var body: some View {
        if !notices.isEmpty {
            Section {
                ForEach(notices, id: \.0.id) { host, state in
                    HostNoticeRow(host: host, state: state)
                }
            }
        }
    }
}

private struct HostNoticeRow: View {
    let host: HostRecord
    let state: HostState

    var body: some View {
        Label {
            VStack(alignment: .leading, spacing: 2) {
                Text(state.error == nil ? "\(host.displayName): showing saved data" : "\(host.displayName): couldn't sync")
                    .font(.subheadline.weight(.semibold))
                Group {
                    if let error = state.error {
                        Text(error.localizedDescription)
                    }
                    if let fetched = state.fetched {
                        Text("Last synced \(fetched.formatted(.relative(presentation: .named)))")
                    } else {
                        Text("Never synced")
                    }
                }
                .font(.footnote)
                .foregroundStyle(.secondary)
            }
        } icon: {
            Image(systemName: state.error == nil ? "clock.arrow.circlepath" : "exclamationmark.triangle.fill")
                .foregroundStyle(state.error == nil ? Color.secondary : Color.orange)
        }
        .accessibilityElement(children: .combine)
    }
}

/// Shared empty state for when no host has been added yet.
struct NoHostsView: View {
    let showHosts: () -> Void

    var body: some View {
        ContentUnavailableView {
            Label("No Hosts", systemImage: "desktopcomputer")
        } description: {
            Text("Add a computer’s Tailscale address to see its Harness Deck reports and alerts.")
        } actions: {
            Button("Add a Host", action: showHosts)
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
