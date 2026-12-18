import HarnessDeckKit
import SwiftUI

@main
struct HarnessDeckApp: App {
    @UIApplicationDelegateAdaptor(NotificationReceiver.self) private var notifications
    @State private var app: AppModel
    @Environment(\.scenePhase) private var scenePhase

    init() {
        #if DEBUG && targetEnvironment(simulator)
        if Bundle.main.bundleIdentifier == "dev.finklea.harnessdeck.trial" {
            guard let url = Bundle.main.url(forResource: "Trial", withExtension: "json"),
                  let data = try? Data(contentsOf: url),
                  let trial = try? JSONDecoder().decode(SimulatorTrial.self, from: data),
                  let model = try? trial.model() else {
                fatalError("Invalid trial setup. Run ios/trial.py again.")
            }
            _app = State(initialValue: model)
            return
        }
        #endif
        #if DEBUG
        // Synthetic, in-process data for screenshots and UI checks.
        if ProcessInfo.processInfo.arguments.contains("-demo") {
            _app = State(initialValue: Demo.model())
            return
        }
        #endif
        let store = try? PrivateStore(root: PrivateStore.defaultRoot())
        _app = State(initialValue: AppModel(store: store))
    }

    var body: some Scene {
        WindowGroup {
            RootView()
                .environment(app)
                .modifier(NotificationSheet(app: app, notifications: notifications))
                // Hide report and alert content from the app switcher snapshot.
                .overlay {
                    if scenePhase != .active {
                        PrivacyCover()
                    }
                }
        }
        .onChange(of: scenePhase) { _, phase in
            if phase == .active {
                Task { await app.refreshAll() }
            }
        }
    }
}

private struct PrivacyCover: View {
    var body: some View {
        ZStack {
            Rectangle().fill(.background)
            Label("Harness Deck", systemImage: "rectangle.stack")
                .font(.title2.weight(.semibold))
                .foregroundStyle(.secondary)
        }
        .ignoresSafeArea()
        .accessibilityHidden(true)
    }
}
