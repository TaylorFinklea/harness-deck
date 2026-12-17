import HarnessDeckKit
import SwiftUI

struct InboxView: View {
    @Environment(AppModel.self) private var app
    let addHost: () -> Void
    @State private var path: [FeedItem] = []

    var body: some View {
        NavigationStack(path: $path) {
            Group {
                if app.hosts.isEmpty {
                    NoHostsView(addHost: addHost)
                } else {
                    list
                }
            }
            .navigationTitle("Inbox")
            .toolbar { ToolbarItem(placement: .topBarTrailing) { HostFilterMenu() } }
            .navigationDestination(for: FeedItem.self) { DetailScreen(item: $0) }
        }
        #if DEBUG
        // `-demoOpen alert|report` opens the first matching demo item, for UI checks.
        .onChange(of: app.inboxAlerts.count + app.inboxQuestions.count) {
            let args = ProcessInfo.processInfo.arguments
            guard path.isEmpty, let i = args.firstIndex(of: "-demoOpen"), i + 1 < args.count else { return }
            let pick = args[i + 1] == "alert" ? app.inboxAlerts.first : app.inboxQuestions.first
            if let pick { path = [pick] }
        }
        #endif
    }

    private var list: some View {
        List {
            HostSyncNotices()
            if !app.inboxAlerts.isEmpty {
                Section("Alerts") {
                    ForEach(app.inboxAlerts) { item in
                        NavigationLink(value: item) { FeedRow(item: item, showHost: showHostNames) }
                    }
                }
            }
            if !app.inboxQuestions.isEmpty {
                Section("Waiting for Your Answer") {
                    ForEach(app.inboxQuestions) { item in
                        NavigationLink(value: item) { FeedRow(item: item, showHost: showHostNames) }
                    }
                }
            }
        }
        .overlay {
            if app.inboxAlerts.isEmpty && app.inboxQuestions.isEmpty && app.hasFreshFeed {
                ContentUnavailableView("All Clear", systemImage: "checkmark.circle",
                                       description: Text(clearMessage))
            }
        }
        .refreshable { await app.refreshAll() }
    }

    private var clearMessage: String {
        if let id = app.hostFilter, let host = app.host(id) {
            return "No alerts or questions waiting on \(host.displayName)."
        }
        return "No open alerts or unanswered questions."
    }

    private var showHostNames: Bool { app.hosts.count > 1 && app.hostFilter == nil }
}

struct ReportsView: View {
    @Environment(AppModel.self) private var app
    let addHost: () -> Void
    @State private var query = ""

    private var filtered: [FeedItem] {
        let q = query.trimmingCharacters(in: .whitespaces)
        guard !q.isEmpty else { return app.reports }
        return app.reports.filter { item in
            guard case .report(let r) = item.content else { return false }
            return [item.title, r.project, r.harness, r.status, r.verdict, item.hostName]
                .contains { $0.localizedCaseInsensitiveContains(q) }
        }
    }

    var body: some View {
        NavigationStack {
            Group {
                if app.hosts.isEmpty {
                    NoHostsView(addHost: addHost)
                } else {
                    List {
                        HostSyncNotices()
                        Section {
                            ForEach(filtered) { item in
                                NavigationLink(value: item) {
                                    FeedRow(item: item, showHost: app.hosts.count > 1 && app.hostFilter == nil)
                                }
                            }
                        }
                    }
                    .overlay {
                        if filtered.isEmpty && app.hasFreshFeed {
                            if query.isEmpty {
                                ContentUnavailableView("No Reports", systemImage: "doc.text",
                                                       description: Text("Reports your agents publish appear here."))
                            } else {
                                ContentUnavailableView.search(text: query)
                            }
                        }
                    }
                    .searchable(text: $query, prompt: "Title, project, harness")
                    .refreshable { await app.refreshAll() }
                }
            }
            .navigationTitle("Reports")
            .toolbar { ToolbarItem(placement: .topBarTrailing) { HostFilterMenu() } }
            .navigationDestination(for: FeedItem.self) { DetailScreen(item: $0) }
        }
    }
}

/// One report or alert in a list. Meaning never rests on color alone: state,
/// severity and staleness are always spelled out in text or symbol shape too.
struct FeedRow: View {
    let item: FeedItem
    let showHost: Bool

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            icon
                .font(.body)
                .frame(width: 24)
                .accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 4) {
                Text(item.title)
                    .font(.body.weight(.medium))
                    .lineLimit(3)
                metaLine
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
        }
        .padding(.vertical, 2)
        .accessibilityElement(children: .combine)
        .accessibilityHint("Opens details")
    }

    @ViewBuilder private var icon: some View {
        switch item.content {
        case .alert(let a):
            Image(systemName: AlertStyle.symbol(severityRank: a.severityRank, state: a.state))
                .foregroundStyle(AlertStyle.color(severityRank: a.severityRank, state: a.state))
        case .report(let r):
            Image(systemName: r.openAsks > 0 ? "questionmark.bubble.fill" : "doc.text")
                .foregroundStyle(r.openAsks > 0 ? Color.accentColor : Color.secondary)
        }
    }

    private var metaLine: some View {
        var parts: [String] = []
        switch item.content {
        case .alert(let a):
            parts.append(a.state.label)
            if !a.severity.isEmpty { parts.append(a.severity.capitalized) }
            if a.count > 1 { parts.append("×\(a.count)") }
            if a.pending > 0 { parts.append("\(a.pending) pending") }
            parts.append(a.project)
        case .report(let r):
            if r.openAsks > 0 { parts.append(r.openAsks == 1 ? "1 question" : "\(r.openAsks) questions") }
            parts.append(r.project)
            if !r.verdict.isEmpty { parts.append(r.verdict) } else if !r.status.isEmpty { parts.append(r.statusLabel) }
        }
        if showHost { parts.append(item.hostName) }
        if let date = item.date { parts.append(date.formatted(.relative(presentation: .named))) }
        if item.isStale { parts.append("last known") }
        return Text(parts.joined(separator: " · "))
    }
}

extension ReportSummary {
    var statusLabel: String {
        switch status {
        case "awaiting-review": "Awaiting review"
        case "done": "Done"
        case "draft": "Draft"
        case "answered": "Answered"
        default: status
        }
    }
}

enum AlertStyle {
    static func symbol(severityRank: Int, state: AlertState) -> String {
        switch state {
        case .resolved: return "checkmark.circle"
        case .acked: return "hand.raised.fill"
        case .unknown: return "questionmark.diamond"
        case .open: return severityRank == 0 ? "exclamationmark.octagon.fill"
            : severityRank == 1 ? "exclamationmark.triangle.fill" : "info.circle.fill"
        }
    }

    static func color(severityRank: Int, state: AlertState) -> Color {
        guard state == .open else { return .secondary }
        return severityRank == 0 ? .red : severityRank == 1 ? .orange : .blue
    }
}

extension AlertState {
    var label: String {
        switch self {
        case .open: "Open"
        case .acked: "Acknowledged"
        case .resolved: "Resolved"
        case .unknown(let raw): raw.isEmpty ? "Unknown state" : "State \u{201C}\(raw)\u{201D}"
        }
    }
}
