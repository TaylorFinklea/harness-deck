import XCTest

/// Run only in the staged trial. The runner coordinates with the two host
/// processes through a fresh temporary directory, never through app controls.
@MainActor
final class DeckTrialUITests: XCTestCase {
    private let app = XCUIApplication(bundleIdentifier: "dev.finklea.harnessdeck.trial")
    private let board = XCUIApplication(bundleIdentifier: "com.apple.springboard")
    private var directory: URL!

    private func signal(_ name: String) throws {
        try Data().write(to: directory.appendingPathComponent(name))
        let result = directory.appendingPathComponent(name + ".done").path
        let deadline = Date.now.addingTimeInterval(12)
        while !FileManager.default.fileExists(atPath: result) {
            guard Date.now < deadline else {
                XCTFail("No response to " + name)
                return
            }
            Thread.sleep(forTimeInterval: 0.1)
        }
    }

    private func visible(_ element: XCUIElement, file: StaticString = #filePath, line: UInt = #line) {
        XCTAssertTrue(element.waitForExistence(timeout: 8), "Missing \(element)", file: file, line: line)
    }

    private func contains(_ query: XCUIElementQuery, _ substring: String) -> XCUIElement {
        query.matching(NSPredicate(format: "label CONTAINS %@", substring)).firstMatch
    }

    private func tapBanner(_ title: String) {
        let banner = contains(board.descendants(matching: .any), title)
        XCTAssertTrue(banner.waitForExistence(timeout: 15), "Missing notification banner for " + title)
        banner.tap()
        visible(app.buttons["Done"].firstMatch)
    }

    func testTrial() throws {
        continueAfterFailure = false
        guard let config = Bundle(for: Self.self).url(forResource: "Control", withExtension: "txt") else {
            throw XCTSkip("Start the disposable consoles with python3 ios/trial.py --test")
        }
        directory = URL(fileURLWithPath: try String(contentsOf: config, encoding: .utf8))
        app.launchArguments = ["-trialNotifications"]
        app.launch()
        let allow = board.alerts.buttons["Allow"].firstMatch
        if allow.waitForExistence(timeout: 3) { allow.tap() }
        visible(contains(app.buttons, "Nightly backup"))
        let maps = app.buttons.matching(NSPredicate(format: "label CONTAINS 'Choose the first offline map'"))
        let otherHost = maps.element(boundBy: 1)
        visible(otherHost)
        app.buttons["Filter by Host"].tap()
        app.buttons["Laptop"].firstMatch.tap()
        XCTAssertTrue(otherHost.waitForNonExistence(timeout: 5))
        visible(maps.firstMatch)
        try signal("warm")
        tapBanner("Review map")
        visible(contains(app.staticTexts, "Homelab"))
        visible(app.buttons["North loop"])
        XCTAssertTrue(app.buttons["North loop"].isHittable)
        app.buttons["Done"].firstMatch.tap()
        app.terminate()
        try signal("cold")
        tapBanner("Review backup")
        visible(contains(app.staticTexts, "Laptop"))
        visible(app.buttons["Acknowledge"])
        app.buttons["Done"].firstMatch.tap()
        try signal("unchanged")
        contains(app.buttons, "Nightly backup").tap()
        app.buttons["Acknowledge"].tap()
        visible(app.buttons["Send"])
        try signal("repeat")
        app.buttons["Send"].tap()
        visible(contains(app.staticTexts, "This changed on the host"))
        try signal("stale")
        app.buttons["Acknowledge"].tap()
        app.buttons["Send"].tap()
        visible(contains(app.staticTexts, "Sent to Laptop"))
        app.navigationBars.buttons.firstMatch.tap()
        let laptopMap = app.buttons.matching(NSPredicate(format:
            "label CONTAINS 'Laptop' AND label CONTAINS 'Choose the first offline map'")).firstMatch
        visible(laptopMap)
        laptopMap.tap()
        app.buttons["South ridge"].tap()
        contains(app.buttons, "Review Answer").tap()
        visible(app.buttons["Send"])
        if app.buttons["Cancel"].exists {
            app.buttons["Cancel"].tap()
        } else {
            // A compact popover uses a tap outside to cancel.
            app.coordinate(withNormalizedOffset: CGVector(dx: 0.9, dy: 0.84)).tap()
        }
        XCTAssertTrue(app.buttons["Send"].waitForNonExistence(timeout: 5))
        try signal("cancel")
        contains(app.buttons, "Review Answer").tap()
        app.buttons["Send"].tap()
        visible(contains(app.staticTexts, "Sent to Laptop"))
        app.terminate()
        try signal("sleep")
        app.launch()
        visible(app.buttons["Retry Laptop"])
        app.tabBars.buttons["Reports"].tap()
        visible(app.buttons.matching(NSPredicate(format:
            "label CONTAINS 'Laptop' AND label CONTAINS 'Map tiles verified'")).firstMatch)
        app.tabBars.buttons["Inbox"].tap()
        try signal("secondTap")
        tapBanner("Choose a trail")
        app.buttons["North loop"].tap()
        contains(app.buttons, "Review Answer").tap()
        app.buttons["Send"].tap()
        visible(contains(app.staticTexts, "Sent to Homelab"))
        app.buttons["Done"].firstMatch.tap()
        try signal("wake")
        app.buttons["Retry Laptop"].tap()
        XCTAssertTrue(app.buttons["Retry Laptop"].waitForNonExistence(timeout: 8))
        app.terminate()
        app.launchArguments = ["-UIPreferredContentSizeCategoryName", "UICTContentSizeCategoryAccessibilityL"]
        app.launch()
        app.tabBars.buttons["Reports"].tap()
        let tiles = contains(app.buttons, "Map tiles verified")
        visible(tiles)
        tiles.tap()
        visible(contains(app.staticTexts, "Coverage"))
        app.swipeUp()
        visible(contains(app.staticTexts, "verify --all"))
        app.tabBars.buttons["Hosts"].tap()
        app.buttons["Add Host"].firstMatch.tap()
        visible(app.textFields["Host address"])
        visible(contains(app.staticTexts, "7420"))
        try signal("finish")
    }
}
