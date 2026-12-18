import Foundation
import XCTest
@testable import HarnessDeckKit

final class NotificationAndTextTests: XCTestCase {
    let fields = ["host_id": "lab", "kind": "report", "project": "atlas", "id": "map", "block_id": "first"]

    func testOnlyItemIdentifiersAreAccepted() throws {
        let report = try XCTUnwrap(NotificationTarget(fields))
        XCTAssertEqual(report.key, ItemKey(hostID: "lab", kind: .report, project: "atlas", id: "map"))
        XCTAssertEqual(report.blockID, "first")
        for (key, value) in [("url", "https://elsewhere.test"), ("id", ".."), ("kind", "other"),
                             ("host_id", ""), ("block_id", ""), ("host_id", "a/b"), ("kind", "alert"),
                             ("id", "broken\nline"), ("action", "ack")] {
            var invalid = fields
            invalid[key] = value
            XCTAssertNil(NotificationTarget(invalid))
        }
        var escaped = fields
        escaped["project"] = "team/a"
        escaped["id"] = "q?x#%20"
        let key = try XCTUnwrap(NotificationTarget(escaped)?.key)
        let path = try APIPath.report(project: key.project, run: key.id).url(relativeTo: Fixtures.host("lab").baseURL)
        XCTAssertTrue(path.absoluteString.hasSuffix("/team%2Fa/q%3Fx%23%2520"))
        var alert = fields
        alert["kind"] = "alert"
        alert.removeValue(forKey: "block_id")
        XCTAssertEqual(NotificationTarget(alert)?.key.kind, .alert)
    }

    func testEquivalentUnicodeQuestionsKeepDifferentWireIdentities() throws {
        let questions = [Question(id: "é", prompt: "First", mode: .text),
                         Question(id: "e\u{301}", prompt: "Second", mode: .text)]
        var payload = fields
        payload["block_id"] = questions[1].id
        let key = Data(try XCTUnwrap(NotificationTarget(payload)?.blockID).utf8)
        XCTAssertEqual(questions.first { $0.blockKey == key }?.prompt, "Second")
        XCTAssertEqual(questions.filter { $0.blockKey != key }.map(\.prompt), ["First"])
    }

    func testReportFormattingKeepsMarkupInertAndCodeLiteral() throws {
        let parts = ReportText.parts("## Result\n- **Changed** `atlas`\n```sh\necho '**verbatim**'\n```")
        XCTAssertEqual(parts.map(\.style), [.heading, .bullet, .code])
        XCTAssertEqual(parts.map { String($0.formatted.characters) }, ["Result", "Changed atlas", "echo '**verbatim**'"])
        for text in ["[open](https://example.com)", "<img src='remote'>", "unclosed **span", "```\n**broken**"] {
            let value = try XCTUnwrap(ReportText.parts(text).first?.formatted)
            XCTAssertEqual(String(value.characters), text)
            XCTAssertNil(value.link)
        }
        XCTAssertEqual(ReportText.parts(String(repeating: "- row\n", count: 2000)).count, 1)
    }
}

@MainActor
final class NotificationRoutingTests: XCTestCase {
    func testColdTapUsesTheExactPinDespiteFilterAndNoSummary() async throws {
        let registry = StubProtocol.registry
        registry.reset()
        let root = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        defer { try? FileManager.default.removeItem(at: root) }
        let store = try PrivateStore(root: root)
        let mac = Fixtures.host("mac", pinned: "mac"), lab = Fixtures.host("lab", pinned: "lab")
        try store.saveHosts([mac, lab])
        let app = AppModel(client: APIClient(configuration: StubProtocol.configuration()), store: store)
        app.hostFilter = mac.id
        var fields = ["host_id": "lab", "kind": "alert", "project": "atlas", "id": "backup"]
        let target = try XCTUnwrap(NotificationTarget(fields))
        let item = try XCTUnwrap(target.item(in: app))
        XCTAssertEqual(item.hostRecordID, lab.id)
        let model = DetailModel(item: item, app: app)
        registry.on(host: Fixtures.hostName("lab"), reply: .json(Fixtures.alertDetail(hostID: "lab", state: "resolved")))
        await model.load()
        XCTAssertEqual(model.detail?.state, .resolved)
        XCTAssertEqual(app.hostFilter, mac.id)
        for reply in [StubProtocol.Reply.text("removed", status: 404), .fail(.notConnectedToInternet)] {
            registry.on(host: Fixtures.hostName("lab"), reply: reply)
            let unavailable = DetailModel(item: item, app: app)
            await unavailable.load()
            XCTAssertNil(unavailable.detail)
            XCTAssertFalse(unavailable.canWrite)
        }
        fields["host_id"] = "gone"
        XCTAssertNil(NotificationTarget(fields)?.item(in: app))
        registry.on(host: Fixtures.hostName("lab"), reply: .json(Fixtures.alertDetail(hostID: "mac")))
        let wrong = DetailModel(item: item, app: app)
        await wrong.load()
        XCTAssertNil(wrong.detail)
        XCTAssertFalse(wrong.canWrite)
        XCTAssertEqual(registry.requests.map(\.method), Array(repeating: "GET", count: 4))
        XCTAssertTrue(registry.requests.allSatisfy { $0.url.absoluteString == "https://lab.tail-1234.ts.net/api/v1/alerts/atlas/backup" })
    }
}
