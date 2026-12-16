import XCTest
@testable import HarnessDeckKit

final class ModelDecodingTests: XCTestCase {
    func testFullInbox() throws {
        let json = Fixtures.inbox(hostID: "h1", reports: "[\(Fixtures.report)]", alerts: "[\(Fixtures.alert)]")
        let inbox = try JSONDecoder().decode(InboxResponse.self, from: Data(json.utf8))
        XCTAssertEqual(inbox.hostID, "h1")
        XCTAssertEqual(inbox.reports.first?.openAsks, 2)
        XCTAssertEqual(inbox.reports.first?.createdDate, try Date("2026-12-01T10:00:00Z", strategy: .iso8601))
        XCTAssertEqual(inbox.alerts.first?.state, .open)
        XCTAssertEqual(inbox.alerts.first?.count, 3)
    }

    func testNullsMissingAndUnknownFields() throws {
        let json = #"{"host_id":"h1","name":null,"reports":null,"extra":{"x":1}}"#
        let inbox = try JSONDecoder().decode(InboxResponse.self, from: Data(json.utf8))
        XCTAssertEqual(inbox.name, "")
        XCTAssertEqual(inbox.reports, [])
        XCTAssertEqual(inbox.alerts, [])
    }

    func testMalformedElementsAreDroppedNotFatal() throws {
        let json = #"{"host_id":"h","reports":["junk",42,null,{"project":"p","run":"r","open_asks":"3","title":null}],"alerts":[{"project":"p","id":"a","state":"snoozed","count":-4}]}"#
        let inbox = try JSONDecoder().decode(InboxResponse.self, from: Data(json.utf8))
        XCTAssertEqual(inbox.reports.count, 1)
        XCTAssertEqual(inbox.reports[0].openAsks, 3)
        XCTAssertEqual(inbox.reports[0].title, "")
        XCTAssertEqual(inbox.alerts[0].state, .unknown("snoozed"))
        XCTAssertEqual(inbox.alerts[0].state.availableActions, [], "unknown state offers no actions")
        XCTAssertEqual(inbox.alerts[0].count, 0)
    }

    func testDetailQuestions() throws {
        let json = #"{"host_id":"h","version":"7","questions":[{"id":"q","mode":"multi","options":["x","","x","y"]},{"id":"","mode":"text"},{"id":"q2","mode":"hologram"},{"id":"q3"}]}"#
        let d = try JSONDecoder().decode(DetailResponse.self, from: Data(json.utf8))
        XCTAssertNil(d.state)
        XCTAssertEqual(d.questions.map(\.id), ["q", "q2", "q3"], "questions without an id are dropped")
        XCTAssertEqual(d.questions[0].options, ["x", "y"])
        XCTAssertNil(d.questions[1].mode, "unknown mode is kept but unanswerable")
        XCTAssertEqual(d.questions[2].mode, .text)
    }

    func testEffectiveOptions() {
        XCTAssertEqual(Question(id: "q", mode: .yesno).effectiveOptions, ["yes", "no"])
        XCTAssertEqual(Question(id: "q", mode: .approval).effectiveOptions, ["approved", "changes-requested"])
        XCTAssertEqual(Question(id: "q", mode: .decision, options: ["A", "B"]).effectiveOptions, ["A", "B"])
    }

    func testRFC3339() {
        XCTAssertNotNil(RFC3339.parse("2026-12-01T10:00:00Z"))
        XCTAssertNotNil(RFC3339.parse("2026-12-01T10:00:00.123+02:00"))
        XCTAssertNil(RFC3339.parse(""))
        XCTAssertNil(RFC3339.parse("yesterday"))
    }
}

final class HostAddressTests: XCTestCase {
    func testAcceptsAndNormalizes() throws {
        XCTAssertEqual(try HostAddress.normalize("mac.tail-1234.ts.net").absoluteString, "https://mac.tail-1234.ts.net")
        XCTAssertEqual(try HostAddress.normalize(" HTTPS://Mac.Tail-1234.TS.net:7420/ ").absoluteString,
                       "https://mac.tail-1234.ts.net:7420")
        XCTAssertEqual(try HostAddress.normalize("https://mac.tail-1234.ts.net:443").absoluteString,
                       "https://mac.tail-1234.ts.net")
        XCTAssertEqual(try HostAddress.normalize("https://mac.tail-1234.ts.net.").absoluteString,
                       "https://mac.tail-1234.ts.net")
    }

    func testRejects() {
        let cases: [(String, HostAddress.Problem)] = [
            ("", .empty),
            ("   ", .empty),
            ("http://mac.tail-1234.ts.net", .notHTTPS),
            ("ftp://mac.tail-1234.ts.net", .notHTTPS),
            ("https://example.com", .notTailnet),
            ("https://ts.net", .notTailnet),
            ("https://tail-1234.ts.net", .notTailnet),
            ("https://mac.tail-1234.ts.net.evil.com", .notTailnet),
            ("https://mac.tail-1234.ts.netx", .notTailnet),
            ("https://100.64.0.1", .notTailnet),
            ("https://-bad.tail.ts.net", .notTailnet),
            ("https://ma_c.tail.ts.net", .notTailnet),
            ("https://user:pw@mac.tail-1234.ts.net", .hasCredentials),
            ("https://user@mac.tail-1234.ts.net", .hasCredentials),
            ("https://mac.tail-1234.ts.net/api", .hasPathOrQuery),
            ("https://mac.tail-1234.ts.net?x=1", .hasPathOrQuery),
            ("https://mac.tail-1234.ts.net#f", .hasPathOrQuery),
            ("https://mac.tail-1234.ts.net:0", .badPort),
            ("https://mac.tail-1234.ts.net:8080", .badPort),
        ]
        for (input, want) in cases {
            XCTAssertThrowsError(try HostAddress.normalize(input), input) { err in
                XCTAssertEqual(err as? HostAddress.Problem, want, input)
            }
        }
    }
}

final class APIPathTests: XCTestCase {
    let base = URL(string: "https://mac.tail-1234.ts.net:7420")!

    func testInbox() throws {
        XCTAssertEqual(try APIPath.inbox.url(relativeTo: base).absoluteString, "https://mac.tail-1234.ts.net:7420/api/v1/inbox")
    }

    func testSegmentsAreEncodedIndividually() throws {
        let url = try APIPath.report(project: "a/b?c#d", run: "50% done").url(relativeTo: base)
        XCTAssertEqual(url.absoluteString, "https://mac.tail-1234.ts.net:7420/api/v1/reports/a%2Fb%3Fc%23d/50%25%20done")
        XCTAssertNil(url.query())
        XCTAssertEqual(url.pathComponents.count, 6)
    }

    func testDotSegmentsCannotTraverse() throws {
        let url = try APIPath.alert(project: "..", id: ".").url(relativeTo: base)
        XCTAssertEqual(url.absoluteString, "https://mac.tail-1234.ts.net:7420/api/v1/alerts/%2E%2E/%2E")
        XCTAssertEqual(url.standardized.path(percentEncoded: true), "/api/v1/alerts/%2E%2E/%2E")
    }

    func testUnicode() throws {
        let url = try APIPath.alert(project: "café", id: "ü").url(relativeTo: base)
        XCTAssertTrue(url.absoluteString.hasSuffix("/alerts/caf%C3%A9/%C3%BC"))
    }

    func testEmptySegmentRefused() {
        XCTAssertThrowsError(try APIPath.report(project: "", run: "r").url(relativeTo: base))
    }
}

final class WriteRequestTests: XCTestCase {
    func q(_ mode: Question.Mode, _ options: [String] = []) -> Question {
        Question(id: "q1", prompt: "Pick", mode: mode, options: options)
    }

    func answer(_ question: Question, _ value: String = "", values: [String] = [], note: String = "") throws -> WriteRequest {
        try WriteRequest.answer(project: "p", run: "r", hostID: "h", version: "v",
                                question: question, value: value, values: values, note: note)
    }

    func testChoiceBody() throws {
        let w = try answer(q(.choice, ["a", "b"]), "b", note: "  why  ")
        XCTAssertEqual(w.path, .report(project: "p", run: "r"))
        XCTAssertEqual(w.body["block"], .string("q1"))
        XCTAssertEqual(w.body["value"], .string("b"))
        XCTAssertEqual(w.body["note"], .string("why"))
        XCTAssertEqual(w.body["host_id"], .string("h"))
        XCTAssertEqual(w.body["version"], .string("v"))
        guard case .string(let rid) = w.body["request_id"] else { return XCTFail("no request_id") }
        XCTAssertNotNil(UUID(uuidString: rid))
        XCTAssertNil(w.body["values"])
    }

    func testEachWriteHasAFreshRequestID() throws {
        let a = try answer(q(.yesno), "yes"), b = try answer(q(.yesno), "yes")
        XCTAssertNotEqual(a.body["request_id"], b.body["request_id"])
    }

    func testChoiceRejectsUnofferedValue() {
        XCTAssertThrowsError(try answer(q(.choice, ["a"]), "z"))
        XCTAssertThrowsError(try answer(q(.yesno), "maybe"))
        XCTAssertThrowsError(try answer(q(.decision, ["A", "B"]), "C"))
        XCTAssertNoThrow(try answer(q(.approval), "changes-requested"))
    }

    func testMultiKeepsHostOrder() throws {
        let w = try answer(q(.multi, ["x", "y", "z"]), values: ["z", "x"])
        XCTAssertEqual(w.body["values"], .array([.string("x"), .string("z")]))
        XCTAssertEqual(w.body["value"], .string("x, z"))
        XCTAssertThrowsError(try answer(q(.multi, ["x"]), values: [])) { XCTAssertEqual($0 as? WriteRequest.Problem, .noSelection) }
        XCTAssertThrowsError(try answer(q(.multi, ["x"]), values: ["x", "nope"]))
    }

    func testTextLimits() {
        XCTAssertThrowsError(try answer(q(.text), "   ")) { XCTAssertEqual($0 as? WriteRequest.Problem, .emptyText) }
        XCTAssertThrowsError(try answer(q(.text), String(repeating: "x", count: 4097))) { XCTAssertEqual($0 as? WriteRequest.Problem, .tooLong) }
        XCTAssertThrowsError(try answer(q(.text), "a\u{1B}[31m")) { XCTAssertEqual($0 as? WriteRequest.Problem, .controlCharacters) }
        XCTAssertNoThrow(try answer(q(.text), "line one\nline two\tok"))
    }

    func testUnknownModeRefused() throws {
        let json = #"{"id":"q","mode":"hologram"}"#
        let question = try JSONDecoder().decode(Question.self, from: Data(json.utf8))
        XCTAssertThrowsError(try answer(question, "x")) { XCTAssertEqual($0 as? WriteRequest.Problem, .unknownMode) }
    }

    func testAlertActionsFollowState() throws {
        func make(_ state: AlertState?, _ action: AlertAction?, _ note: String = "") throws -> WriteRequest {
            try WriteRequest.alert(project: "p", id: "a", hostID: "h", version: "v", state: state, action: action, note: note)
        }
        let ack = try make(.open, .ack)
        XCTAssertEqual(ack.body["action"], .string("ack"))
        XCTAssertEqual(ack.body["kind"], .string("comment"))
        XCTAssertNil(ack.body["text"])
        XCTAssertThrowsError(try make(.resolved, .ack)) { XCTAssertEqual($0 as? WriteRequest.Problem, .actionNotAvailable) }
        XCTAssertThrowsError(try make(.unknown("x"), .resolve))
        XCTAssertThrowsError(try make(nil, .resolve))
        XCTAssertNoThrow(try make(.resolved, .reopen))
        let note = try make(.unknown("x"), nil, "hi")
        XCTAssertEqual(note.body["action"], .string(""))
        XCTAssertEqual(note.body["text"], .string("hi"))
        XCTAssertThrowsError(try make(.open, nil, "  "))
    }

    func testBodyHasNoForbiddenFields() throws {
        let w = try WriteRequest.alert(project: "p", id: "a", hostID: "h", version: "v", state: .open, action: .resolve, note: "done")
        XCTAssertEqual(Set(w.body.keys), ["host_id", "version", "request_id", "action", "kind", "text"])
    }
}
