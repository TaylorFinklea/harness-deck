import Combine
import HarnessDeckKit
import SwiftUI
import UIKit
import UserNotifications

/// What a notification tap asks to open.
struct NotificationOpening: Identifiable {
    enum Kind {
        /// Exact identifiers (Simulator trial banners).
        case exact(NotificationTarget)
        /// An APNs tap: a host pin and an opaque reference.
        case pushed(PushReference)
    }

    let id = UUID()
    let kind: Kind

    init?(_ fields: [String: String]) {
        if let reference = PushReference(fields) {
            kind = .pushed(reference)
            return
        }
        #if DEBUG && targetEnvironment(simulator)
        if Bundle.main.bundleIdentifier == "dev.finklea.harnessdeck.trial",
           let target = NotificationTarget(fields) {
            kind = .exact(target)
            return
        }
        #endif
        return nil
    }
}

/// Receive a user-initiated open. Receiving a banner alone never navigates,
/// and no notification action can answer or change anything.
///
/// It is also the system side of iPhone notifications: permission is asked
/// only when the user turns a host on, and the APNs token goes straight to
/// the model in memory. Nothing here logs.
@MainActor
final class NotificationReceiver: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate,
                                  ObservableObject, PushPlatform {
    @Published var opening: NotificationOpening?
    private weak var app: AppModel?
    private var pendingToken: Data?

    func application(_ application: UIApplication,
                     didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        #if DEBUG && targetEnvironment(simulator)
        if Bundle.main.bundleIdentifier == "dev.finklea.harnessdeck.trial",
           ProcessInfo.processInfo.arguments.contains("-trialNotifications") {
            center.requestAuthorization(options: [.alert]) { _, _ in }
        }
        #endif
        return true
    }

    /// Connects the model once. Only the build that may register calls this.
    func attach(_ model: AppModel) {
        guard app == nil else { return }
        app = model
        model.attachPush(self)
        let token = pendingToken
        pendingToken = nil
        Task {
            if let token { await model.pushTokenReceived(token) }
            await model.syncPush()
        }
    }

    // MARK: PushPlatform

    func authorization() async -> PushAuthorization {
        await withCheckedContinuation { done in
            UNUserNotificationCenter.current().getNotificationSettings { settings in
                let status: PushAuthorization = switch settings.authorizationStatus {
                case .notDetermined: .notDetermined
                case .denied: .denied
                default: .authorized
                }
                done.resume(returning: status)
            }
        }
    }

    func requestAuthorization() async -> PushAuthorization {
        _ = try? await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound])
        return await authorization()
    }

    func registerForPush() {
        UIApplication.shared.registerForRemoteNotifications()
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        guard let app else {
            pendingToken = deviceToken
            return
        }
        Task { await app.pushTokenReceived(deviceToken) }
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: any Error) {
        app?.pushTokenFailed()
    }

    // MARK: UNUserNotificationCenterDelegate

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter,
                                            willPresent notification: UNNotification) async -> UNNotificationPresentationOptions {
        [.banner, .list]
    }

    // UIKit finishes cold-launch state restoration in this completion.
    // The async protocol bridge can invoke it off the main thread.
    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter,
                                            didReceive response: UNNotificationResponse,
                                            withCompletionHandler finish: @escaping @Sendable () -> Void) {
        let fields = response.notification.request.content.userInfo["hdeck"] as? [String: String]
        let destination = response.actionIdentifier == UNNotificationDefaultActionIdentifier
            ? fields.flatMap(NotificationOpening.init) : nil
        DispatchQueue.main.async {
            if let destination { self.opening = destination }
            finish()
        }
    }
}

struct NotificationSheet: ViewModifier {
    let app: AppModel
    @ObservedObject var notifications: NotificationReceiver
    @Environment(\.scenePhase) private var scenePhase

    func body(content: Content) -> some View {
        content.sheet(item: $notifications.opening) { opening in
            NavigationStack {
                Group {
                    switch opening.kind {
                    case .exact(let target): TargetDetail(target: target)
                    case .pushed(let reference): PushedDetail(reference: reference)
                    }
                }
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { notifications.opening = nil }
                    }
                }
            }
            .id(opening.id)
            .environment(app)
            .privacySensitive()
            .overlay { if scenePhase != .active { Color(uiColor: .systemBackground).ignoresSafeArea() } }
        }
    }
}

private struct TargetDetail: View {
    @Environment(AppModel.self) private var app
    let target: NotificationTarget

    var body: some View {
        if let item = target.item(in: app) {
            DetailScreen(item: item, blockID: target.blockID)
        } else {
            ContentUnavailableView("Host Unavailable", systemImage: "desktopcomputer",
                description: Text("Check the original computer in Hosts before opening this item."))
        }
    }
}

/// Resolves an APNs reference with a live read from its one pinned host,
/// then opens the current item. Saved summaries are never used here.
private struct PushedDetail: View {
    @Environment(AppModel.self) private var app
    let reference: PushReference
    @State private var resolution: PushReference.Resolution?

    var body: some View {
        Group {
            switch resolution {
            case nil:
                ProgressView("Checking the computer…")
            case .found(let target):
                TargetDetail(target: target)
            case .unknownHost:
                ContentUnavailableView("Host Unavailable", systemImage: "desktopcomputer",
                    description: Text("This notification came from a computer that isn’t in Hosts."))
            case .unreachable(let name):
                ContentUnavailableView {
                    Label("Couldn’t Reach \(name)", systemImage: "wifi.exclamationmark")
                } description: {
                    Text("Nothing was opened from saved data. Try again when the computer is reachable.")
                } actions: {
                    Button("Try Again", systemImage: "arrow.clockwise") { Task { await resolve() } }
                }
            case .gone(let name):
                ContentUnavailableView("No Longer Waiting", systemImage: "checkmark.circle",
                    description: Text("This item isn’t waiting on \(name) anymore. Check Inbox for current items."))
            }
        }
        .task { await resolve() }
    }

    private func resolve() async {
        resolution = nil
        resolution = await reference.resolve(in: app)
    }
}
