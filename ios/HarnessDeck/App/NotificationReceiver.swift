import Combine
import HarnessDeckKit
import SwiftUI
import UIKit
import UserNotifications

/// Receive a user-initiated open. Receiving a banner alone never navigates.
/// There is no push registration, background refresh or action handler.
@MainActor
final class NotificationReceiver: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate, ObservableObject {
    @Published var target: NotificationTarget?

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
            ? fields.flatMap(NotificationTarget.init) : nil
        DispatchQueue.main.async {
            if let destination { self.target = destination }
            finish()
        }
    }
}

struct NotificationSheet: ViewModifier {
    let app: AppModel
    @ObservedObject var notifications: NotificationReceiver
    @Environment(\.scenePhase) private var scenePhase

    func body(content: Content) -> some View {
        content.sheet(item: $notifications.target) { target in
            NavigationStack {
                Group {
                    if let item = target.item(in: app) {
                        DetailScreen(item: item, blockID: target.blockID)
                    } else {
                        ContentUnavailableView("Host Unavailable", systemImage: "desktopcomputer",
                            description: Text("Check the original computer in Hosts before opening this item."))
                    }
                }
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button("Done") { notifications.target = nil }
                    }
                }
            }
            .id(target.id)
            .environment(app)
            .privacySensitive()
            .overlay { if scenePhase != .active { Color(uiColor: .systemBackground).ignoresSafeArea() } }
        }
    }
}
