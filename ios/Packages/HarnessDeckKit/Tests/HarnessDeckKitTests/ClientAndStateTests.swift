import XCTest
@testable import HarnessDeckKit

final class APIClientTests: XCTestCase {
    let reg = StubProtocol.registry
    var client: APIClient!
    let mac = Fixtures.host("mac", pinned: "h1")

    override func setUp() {
        reg.reset()
        client = APIClient(configuration: StubProtocol.configuration())
    }

    func testHardenedConfiguration() {
        let c = APIClient.hardenedConfiguration()
        XCTAssertNil(c.httpCookieStorage)
        XCTAssertFalse(c.httpShouldSetCookies)
        XCTAssertNil(c.urlCredentialStorage)
        XCTAssertNil(c.urlCache)
        XCTAssertFalse(c.waitsForConnectivity)
    }

    func testRedirectBlockerRefuses() async {
        let blocker = RedirectBlocker()
        let resp = HTTPURLResponse(url: URL(string: "https://a.b.ts.net")!, statusCode: 302, httpVersion: nil, headerFields: nil)!
        let task = URLSession.shared.dataTask(with: URL(string: "https://a.b.ts.net")!)
        let next = await blocker.urlSession(.shared, task: task, willPerformHTTPRedirection: resp,
                                            newRequest: URLRequest(url: URL(string: "https://evil.example")!))
        XCTAssertNil(next)
        task.cancel()
    }

    func testInboxSuccessAndRequestShape() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1", reports: "[\(Fixtures.report)]")))
        let inbox = try await client.inbox(host: mac)
        XCTAssertEqual(inbox.reports.count, 1)
        let r = try XCTUnwrap(reg.requests.first)
        XCTAssertEqual(r.method, "GET")
        XCTAssertEqual(r.url.absoluteString, "https://mac.tail-1234.ts.net/api/v1/inbox")
        XCTAssertNil(r.headers["Authorization"])
        XCTAssertNil(r.headers["Cookie"])
    }

    func testCookiesAreNeverStoredOrSent() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: StubProtocol.Reply(
            body: Data(Fixtures.inbox(hostID: "h1").utf8),
            headers: ["Content-Type": "application/json", "Set-Cookie": "s=1; Secure"]))
        _ = try await client.inbox(host: mac)
        _ = try await client.inbox(host: mac)
        XCTAssertEqual(reg.requests.count, 2)
        XCTAssertNil(reg.requests[1].headers["Cookie"])
    }

    func testIdentityMismatchIsRefused() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "intruder")))
        await assertThrows(try await client.inbox(host: mac), .identityMismatch(expected: "h1", got: "intruder"))
    }

    func testMissingIdentityIsRefused() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(#"{"name":"x","reports":[]}"#))
        await assertThrows(try await client.inbox(host: mac), .missingIdentity)
    }

    func testDetailRequiresPin() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.reportDetail(hostID: "h1")))
        let unpinned = Fixtures.host("mac")
        await assertThrows(try await client.detail(.report(project: "p", run: "r"), host: unpinned), .missingIdentity)
        let d = try? await client.detail(.report(project: "p", run: "r"), host: mac)
        XCTAssertEqual(d?.questions.first?.id, "q1")
    }

    func testRedirectResponseIsAnError() async {
        reg.on(host: Fixtures.hostName("mac"), reply: StubProtocol.Reply(status: 302, headers: ["Location": "https://evil.example/"]))
        await assertThrows(try await client.inbox(host: mac), .redirected)
    }

    func testConflictAndErrors() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .text("stale version", status: 409))
        await assertThrows(try await client.inbox(host: mac), .conflict(message: "stale version"))

        reg.on(host: Fixtures.hostName("mac"), reply: .text("bad\u{1B}[31m answer\n\nnope", status: 400))
        do {
            _ = try await client.inbox(host: mac)
            XCTFail("expected error")
        } catch {
            XCTAssertEqual(error, .http(status: 400, message: "bad [31m answer nope"))
            XCTAssertFalse(error.outcomeUncertain)
        }

        reg.on(host: Fixtures.hostName("mac"), reply: .text("boom", status: 503))
        do { _ = try await client.inbox(host: mac); XCTFail() } catch { XCTAssertTrue(error.outcomeUncertain) }
    }

    func testMalformedAndOversized() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .json("[1,2]"))
        await assertThrows(try await client.inbox(host: mac), .malformed)
        reg.on(host: Fixtures.hostName("mac"), reply: .json("<html>"))
        await assertThrows(try await client.inbox(host: mac), .malformed)
        let big = String(repeating: " ", count: APIClient.maxResponseBytes + 1)
        reg.on(host: Fixtures.hostName("mac"), reply: .json("{\"host_id\":\"h1\"}" + big))
        await assertThrows(try await client.inbox(host: mac), .tooLarge)
    }

    func testTransportFailureIsUncertain() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .fail(.networkConnectionLost))
        do { _ = try await client.inbox(host: mac); XCTFail() } catch {
            guard case .transport = error else { return XCTFail("\(error)") }
            XCTAssertTrue(error.outcomeUncertain)
        }
    }

    func testConnectionFailuresOfferSpecificRecovery() async {
        reg.on(host: Fixtures.hostName("mac"), reply: .fail(.serverCertificateHasBadDate))
        await assertThrows(try await client.inbox(host: mac),
                           .transport("Couldn’t verify the HTTPS connection. Run hdeck doctor on the computer."))
        reg.on(host: Fixtures.hostName("mac"), reply: .fail(.notConnectedToInternet))
        await assertThrows(try await client.inbox(host: mac), .transport("This iPhone is offline."))
    }

    func testSendPostsJSONToEncodedPath() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json("{}"))
        let w = try WriteRequest.alert(project: "a b", id: "x/y", hostID: "h1", version: "v9", state: .open, action: .ack)
        try await client.send(w, host: mac)
        let r = try XCTUnwrap(reg.requests.first)
        XCTAssertEqual(r.method, "POST")
        XCTAssertEqual(r.url.absoluteString, "https://mac.tail-1234.ts.net/api/v1/alerts/a%20b/x%2Fy")
        XCTAssertEqual(r.headers["Content-Type"], "application/json")
        let obj = try XCTUnwrap(JSONSerialization.jsonObject(with: r.body) as? [String: String])
        XCTAssertEqual(obj["host_id"], "h1")
        XCTAssertEqual(obj["version"], "v9")
        XCTAssertEqual(obj["action"], "ack")
        XCTAssertEqual(obj["kind"], "comment")
    }

    func testSendRefusesWriteForAnotherHost() async throws {
        let w = try WriteRequest.alert(project: "p", id: "a", hostID: "other", version: "v", state: .open, action: .ack)
        await assertThrows(try await client.send(w, host: mac), .missingIdentity)
        XCTAssertTrue(reg.requests.isEmpty, "nothing was sent")
    }

    func testPlainMessageSanitizes() {
        XCTAssertEqual(APIClient.plainMessage(Data("  a\r\nb\u{0}c  ".utf8)), "a b c")
        XCTAssertEqual(APIClient.plainMessage(Data(repeating: 0x41, count: 5000)).count, 280)
    }
}

func assertThrows<T>(_ expr: @autoclosure () async throws(APIError) -> T, _ want: APIError,
                     file: StaticString = #filePath, line: UInt = #line) async {
    do {
        _ = try await expr()
        XCTFail("expected \(want)", file: file, line: line)
    } catch {
        XCTAssertEqual(error, want, file: file, line: line)
    }
}

final class PrivateStoreTests: XCTestCase {
    var dir: URL!

    override func setUpWithError() throws {
        dir = FileManager.default.temporaryDirectory.appending(path: "hdk-store-\(UUID().uuidString)")
    }

    override func tearDownWithError() throws {
        try? FileManager.default.removeItem(at: dir)
    }

    func testFilesArePrivateAndExcludedFromBackup() throws {
        let store = try PrivateStore(root: dir)
        let host = Fixtures.host("mac", pinned: "h1")
        try store.saveHosts([host])
        try store.saveCache(.init(fetched: Date(), inbox: InboxResponse(hostID: "h1", name: "mac")), for: host)
        for url in [store.root, store.cacheDirectory, store.hostsFile, store.cacheFile(for: host.id)] {
            let v = try url.resourceValues(forKeys: [.isExcludedFromBackupKey])
            XCTAssertEqual(v.isExcludedFromBackup, true, url.lastPathComponent)
        }
        let perms = try FileManager.default.attributesOfItem(atPath: store.hostsFile.path(percentEncoded: false))[.posixPermissions] as? Int
        XCTAssertEqual(perms, 0o600)
        XCTAssertEqual(store.loadHosts(), [host])
    }

    func testCacheFromAnotherIdentityIsDiscarded() throws {
        let store = try PrivateStore(root: dir)
        var host = Fixtures.host("mac", pinned: "h1")
        try store.saveCache(.init(fetched: Date(), inbox: InboxResponse(hostID: "h1", name: "mac")), for: host)
        XCTAssertNotNil(store.loadCache(for: host))
        host.pinnedHostID = "h2"
        XCTAssertNil(store.loadCache(for: host))
        XCTAssertFalse(FileManager.default.fileExists(atPath: store.cacheFile(for: host.id).path(percentEncoded: false)))
        // A mismatched save is a no-op.
        try store.saveCache(.init(fetched: Date(), inbox: InboxResponse(hostID: "h1", name: "mac")), for: host)
        XCTAssertNil(store.loadCache(for: host))
    }

    func testPrune() throws {
        let store = try PrivateStore(root: dir)
        let a = Fixtures.host("a", pinned: "ha"), b = Fixtures.host("b", pinned: "hb")
        try store.saveCache(.init(fetched: Date(), inbox: InboxResponse(hostID: "ha", name: "")), for: a)
        try store.saveCache(.init(fetched: Date(), inbox: InboxResponse(hostID: "hb", name: "")), for: b)
        store.pruneCaches(keeping: [a.id])
        XCTAssertNotNil(store.loadCache(for: a))
        XCTAssertNil(store.loadCache(for: b))
    }
}

@MainActor
final class AppModelTests: XCTestCase {
    let reg = StubProtocol.registry
    var dir: URL!

    override func setUp() async throws {
        reg.reset()
        dir = FileManager.default.temporaryDirectory.appending(path: "hdk-app-\(UUID().uuidString)")
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: dir)
    }

    func makeModel() throws -> AppModel {
        AppModel(client: APIClient(configuration: StubProtocol.configuration()), store: try PrivateStore(root: dir))
    }

    func testAddHostPinsIdentityAndPersists() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1", name: "Studio", reports: "[\(Fixtures.report)]")))
        let model = try makeModel()
        let host = try await model.addHost("mac.tail-1234.ts.net")
        XCTAssertEqual(host.pinnedHostID, "h1")
        XCTAssertEqual(model.hosts.first?.displayName, "Studio")
        XCTAssertEqual(model.reports.count, 1)

        // A fresh launch restores the host and its cached summaries, marked stale.
        let relaunched = try makeModel()
        XCTAssertEqual(relaunched.hosts.map(\.pinnedHostID), ["h1"])
        XCTAssertEqual(relaunched.reports.count, 1)
        XCTAssertEqual(relaunched.reports.first?.isStale, true)
    }

    func testEmptyFeedRequiresFreshResultsFromVisibleHosts() async throws {
        let model = try makeModel()
        XCTAssertFalse(model.hasFreshFeed)
        for name in ["a", "b"] {
            reg.on(host: Fixtures.hostName(name), reply: .json(Fixtures.inbox(hostID: name)))
            try await model.addHost("\(name).tail-1234.ts.net")
        }
        XCTAssertTrue(model.hasFreshFeed)
        let relaunched = try makeModel()
        XCTAssertFalse(relaunched.hasFreshFeed, "saved empty summaries cannot establish All Clear")
        let a = relaunched.hosts[0].id, b = relaunched.hosts[1].id
        reg.on(host: Fixtures.hostName("b"), reply: .fail(.cannotConnectToHost))
        await relaunched.refreshAll()
        XCTAssertFalse(relaunched.hasFreshFeed)
        XCTAssertTrue(relaunched.inboxAlerts.isEmpty && relaunched.inboxQuestions.isEmpty)
        relaunched.hostFilter = a
        XCTAssertTrue(relaunched.hasFreshFeed)
        relaunched.hostFilter = b
        XCTAssertFalse(relaunched.hasFreshFeed)
        reg.on(host: Fixtures.hostName("b"), reply: .json(Fixtures.inbox(hostID: "b")))
        await relaunched.refresh(b)
        relaunched.hostFilter = nil
        XCTAssertTrue(relaunched.hasFreshFeed)
        relaunched.store?.clearCache(for: a)
        let uncached = try makeModel()
        uncached.hostFilter = a
        XCTAssertFalse(uncached.hasFreshFeed)
    }

    func testFailedReportReadInvalidatesOnlyItsHostsEmptyInboxUntilSync() async throws {
        let model = try makeModel()
        let address = Fixtures.hostName("laptop")
        let complete = Fixtures.inbox(hostID: "a", reports: #"[{"project":"p","run":"r","open_asks":0}]"#)
        reg.on(host: address, reply: .json(complete))
        let laptop = try await model.addHost(address)
        reg.on(host: Fixtures.hostName("lab"), reply: .json(Fixtures.inbox(hostID: "b")))
        let lab = try await model.addHost(Fixtures.hostName("lab"))
        XCTAssertTrue(model.hasFreshFeed && model.inboxQuestions.isEmpty && model.inboxAlerts.isEmpty)
        let report = try XCTUnwrap(model.reports.first)
        reg.on(host: address, reply: .fail(.cannotConnectToHost))
        await DetailModel(item: report, app: model).load()
        XCTAssertFalse(model.hasFreshFeed)
        XCTAssertTrue(model.reports.first?.isStale == true)
        model.hostFilter = lab.id
        XCTAssertTrue(model.hasFreshFeed)
        model.hostFilter = nil
        let old = model.states[laptop.id]?.refreshID
        reg.on(host: address, reply: .json(complete))
        await model.refresh(laptop.id)
        XCTAssertTrue(model.hasFreshFeed)
        model.detailFailed(laptop.id, error: .transport("older failure"), refreshID: old)
        XCTAssertTrue(model.hasFreshFeed)
    }

    func testPartialFeedKeepsValidRowsAndLastCompleteCacheUntilRetry() async throws {
        let model = try makeModel()
        let address = Fixtures.hostName("a")
        let empty = #"{"host_id":"a","reports":null,"alerts":null}"#
        reg.on(host: address, reply: .json(empty))
        let host = try await model.addHost(address)
        XCTAssertTrue(model.hasFreshFeed)
        let lastFullSync = try XCTUnwrap(host.lastSync)
        for payload in [
            #"{"host_id":"a","reports":null,"alerts":[false]}"#,
            #"{"host_id":"a","reports":null,"alerts":[{}]}"#,
            #"{"host_id":"a","reports":{},"alerts":null}"#,
            #"{"host_id":"a","reports":null}"#,
            #"{"host_id":"a","reports":[{"project":"p","run":"r","open_asks":"?"}],"alerts":null}"#
        ] {
            reg.on(host: address, reply: .json(payload))
            await model.refresh(host.id)
            XCTAssertFalse(model.hasFreshFeed, payload)
            XCTAssertEqual(model.states[host.id]?.inbox?.isIncomplete, true)
        }
        reg.on(host: address, reply: .json(Fixtures.inbox(hostID: "a", alerts: "[null,\(Fixtures.alert)]")))
        await model.refresh(host.id)
        XCTAssertFalse(model.hasFreshFeed)
        XCTAssertEqual(model.inboxAlerts.count, 1)
        let item = try XCTUnwrap(model.inboxAlerts.first)
        reg.on(host: address, reply: .fail(.cannotConnectToHost))
        await DetailModel(item: item, app: model).load()
        XCTAssertNotNil(model.states[host.id]?.error)
        XCTAssertEqual(model.states[host.id]?.inbox?.isIncomplete, true)
        XCTAssertEqual(model.inboxAlerts.first?.isStale, true)
        XCTAssertFalse(model.hasFreshFeed)
        XCTAssertEqual(model.store?.loadCache(for: host)?.inbox.alerts.count, 0)
        XCTAssertEqual(model.host(host.id)?.lastSync, lastFullSync)
        reg.on(host: address, reply: .json(empty))
        await model.refresh(host.id)
        XCTAssertTrue(model.hasFreshFeed)
        XCTAssertGreaterThan(try XCTUnwrap(model.host(host.id)?.lastSync), lastFullSync)
        reg.on(host: Fixtures.hostName("b"), reply: .json(#"{"host_id":"b","reports":null,"alerts":false}"#))
        let incomplete = try await model.addHost(Fixtures.hostName("b"))
        XCTAssertNil(incomplete.lastSync)
        XCTAssertNil(try makeModel().host(incomplete.id)?.lastSync)
    }

    func testAddHostFailuresSaveNothing() async throws {
        let model = try makeModel()
        do { try await model.addHost("example.com"); XCTFail() } catch { XCTAssertEqual(error, .invalid(.notTailnet)) }
        reg.on(host: Fixtures.hostName("down"), reply: .fail(.cannotConnectToHost))
        do { try await model.addHost("down.tail-1234.ts.net"); XCTFail() } catch {
            guard case .unreachable = error else { return XCTFail("\(error)") }
        }
        XCTAssertTrue(model.hosts.isEmpty)
        XCTAssertTrue(try makeModel().hosts.isEmpty)
    }

    func testDuplicateAddressAndIdentityRejected() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1")))
        reg.on(host: Fixtures.hostName("alias"), reply: .json(Fixtures.inbox(hostID: "h1")))
        let model = try makeModel()
        try await model.addHost("mac.tail-1234.ts.net")
        do { try await model.addHost("https://MAC.tail-1234.ts.net/"); XCTFail() } catch {
            guard case .duplicateAddress = error else { return XCTFail("\(error)") }
        }
        do { try await model.addHost("alias.tail-1234.ts.net"); XCTFail() } catch {
            guard case .duplicateIdentity = error else { return XCTFail("\(error)") }
        }
        XCTAssertEqual(model.hosts.count, 1)
    }

    func testHostsSyncInParallelAndIndependently() async throws {
        reg.on(host: Fixtures.hostName("a"), reply: .json(Fixtures.inbox(hostID: "ha", alerts: "[\(Fixtures.alert)]")))
        reg.on(host: Fixtures.hostName("b"), reply: .json(Fixtures.inbox(hostID: "hb", alerts: "[\(Fixtures.alert)]")))
        reg.on(host: Fixtures.hostName("c"), reply: .json(Fixtures.inbox(hostID: "hc", reports: "[\(Fixtures.report)]")))
        let model = try makeModel()
        for n in ["a", "b", "c"] { try await model.addHost("\(n).tail-1234.ts.net") }
        XCTAssertEqual(model.inboxAlerts.count, 2, "same project/id on two hosts stays two items")
        XCTAssertEqual(Set(model.inboxAlerts.map(\.id.hostID)), ["ha", "hb"])

        // a: slow but fine; b: now fails; c: slow and fine.
        reg.on(host: Fixtures.hostName("a"), reply: .json(Fixtures.inbox(hostID: "ha", alerts: "[]"), delay: 0.6))
        reg.on(host: Fixtures.hostName("b"), reply: .fail(.timedOut))
        reg.on(host: Fixtures.hostName("c"), reply: .json(Fixtures.inbox(hostID: "hc", reports: "[]"), delay: 0.6))
        let start = Date()
        await model.refreshAll()
        XCTAssertLessThan(Date().timeIntervalSince(start), 1.1, "hosts are fetched concurrently")

        let ids = model.hosts.map(\.id)
        XCTAssertNil(model.states[ids[0]]?.error)
        XCTAssertNotNil(model.states[ids[1]]?.error)
        XCTAssertNil(model.states[ids[2]]?.error)
        // b's failure keeps its last good data, flagged stale; a's update applied.
        XCTAssertEqual(model.inboxAlerts.map(\.id.hostID), ["hb"])
        XCTAssertEqual(model.inboxAlerts.first?.isStale, true)
        XCTAssertEqual(model.reports.count, 0)
    }

    func testIdentityChangeAfterPinningIsRefused() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1", reports: "[\(Fixtures.report)]")))
        let model = try makeModel()
        let host = try await model.addHost("mac.tail-1234.ts.net")
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "evil", reports: "[]")))
        await model.refresh(host.id)
        XCTAssertEqual(model.states[host.id]?.error, .identityMismatch(expected: "h1", got: "evil"))
        XCTAssertEqual(model.hosts.first?.pinnedHostID, "h1")
        XCTAssertEqual(model.reports.count, 1, "the impostor's data was not applied")
    }

    func testFailedRemovalPreservesAssociation() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1")))
        let model = try makeModel()
        let host = try await model.addHost("mac.tail-1234.ts.net")
        let store = try PrivateStore(root: dir)
        try FileManager.default.removeItem(at: store.hostsFile)
        try FileManager.default.createDirectory(at: store.hostsFile, withIntermediateDirectories: false)
        XCTAssertFalse(model.removeHost(host.id))
        XCTAssertNotNil(model.host(host.id))
        XCTAssertNotNil(store.loadCache(for: host))
    }

    func testNewRefreshDiscardsEarlierResults() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1")))
        let model = try makeModel()
        let host = try await model.addHost("mac.tail-1234.ts.net")
        let old = Fixtures.inbox(hostID: "h1", alerts: "[\(Fixtures.alert)]")
        reg.on(host: Fixtures.hostName("mac"), reply: .json(old, delay: 0.3))
        let pending = Task { await model.refresh(host.id) }
        let deadline = ContinuousClock.now + .seconds(2)
        while reg.requests.count < 2 && ContinuousClock.now < deadline { await Task.yield() }
        XCTAssertGreaterThanOrEqual(reg.requests.count, 2)
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1")))
        await model.refresh(host.id, afterWrite: true)
        await pending.value
        XCTAssertTrue(model.inboxAlerts.isEmpty)
        XCTAssertTrue(try makeModel().inboxAlerts.isEmpty)
    }

    func testRemoveHostClearsCacheAndFilter() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1", reports: "[\(Fixtures.report)]")))
        let model = try makeModel()
        let host = try await model.addHost("mac.tail-1234.ts.net")
        let store = try PrivateStore(root: dir)
        XCTAssertTrue(FileManager.default.fileExists(atPath: store.cacheFile(for: host.id).path(percentEncoded: false)))
        model.hostFilter = host.id
        model.removeHost(host.id)
        XCTAssertNil(model.hostFilter)
        XCTAssertTrue(model.reports.isEmpty)
        XCTAssertFalse(FileManager.default.fileExists(atPath: store.cacheFile(for: host.id).path(percentEncoded: false)))
        XCTAssertTrue(try makeModel().hosts.isEmpty)
    }

    func testFilterAndOrdering() async throws {
        let alerts = """
        [{"project":"p","id":"info","state":"open","severity":"info","updated":"2026-12-03T00:00:00Z"},
         {"project":"p","id":"warn","state":"open","severity":"warning","updated":"2026-12-01T00:00:00Z"},
         {"project":"p","id":"acked","state":"acked","severity":"critical"},
         {"project":"p","id":"done","state":"resolved","severity":"critical"},
         {"project":"","id":"orphan","state":"open"}]
        """
        reg.on(host: Fixtures.hostName("a"), reply: .json(Fixtures.inbox(hostID: "ha", alerts: alerts)))
        reg.on(host: Fixtures.hostName("b"), reply: .json(Fixtures.inbox(hostID: "hb", reports: "[\(Fixtures.report)]")))
        let model = try makeModel()
        let a = try await model.addHost("a.tail-1234.ts.net")
        let b = try await model.addHost("b.tail-1234.ts.net")
        XCTAssertEqual(model.inboxAlerts.map(\.id.id), ["warn", "info", "acked"])
        XCTAssertEqual(model.inboxQuestions.count, 1)
        model.hostFilter = a.id
        XCTAssertTrue(model.reports.isEmpty)
        model.hostFilter = b.id
        XCTAssertTrue(model.inboxAlerts.isEmpty)
        XCTAssertEqual(model.reports.count, 1)
    }
}

@MainActor
final class DetailModelTests: XCTestCase {
    let reg = StubProtocol.registry
    var dir: URL!
    var app: AppModel!
    var item: FeedItem!

    override func setUp() async throws {
        reg.reset()
        dir = FileManager.default.temporaryDirectory.appending(path: "hdk-detail-\(UUID().uuidString)")
        reg.on(host: Fixtures.hostName("mac")) { r in
            if r.url.path().hasSuffix("/inbox") { return .json(Fixtures.inbox(hostID: "h1", alerts: "[\(Fixtures.alert)]")) }
            return .json(Fixtures.alertDetail(hostID: "h1"))
        }
        app = AppModel(client: APIClient(configuration: StubProtocol.configuration()), store: try PrivateStore(root: dir))
        try await app.addHost("mac.tail-1234.ts.net")
        item = try XCTUnwrap(app.inboxAlerts.first)
    }

    override func tearDown() async throws {
        try? FileManager.default.removeItem(at: dir)
    }

    func testLoadThenSendRefetches() async throws {
        let model = DetailModel(item: item, app: app)
        await model.load()
        XCTAssertEqual(model.detail?.state, .open)
        XCTAssertTrue(model.canWrite)
        let write = try XCTUnwrap(try model.makeAlertWrite(action: .ack, note: ""))
        reg.on(host: Fixtures.hostName("mac")) { r in
            if r.method == "POST" { return .json("{}") }
            if r.url.path().hasSuffix("/inbox") { return .json(Fixtures.inbox(hostID: "h1")) }
            return .json(Fixtures.alertDetail(hostID: "h1", state: "acked", version: "v2"))
        }
        let ok = await model.submit(write)
        XCTAssertTrue(ok)
        XCTAssertEqual(model.detail?.state, .acked)
        XCTAssertEqual(model.banner, .sent("mac"))
        XCTAssertTrue(app.inboxAlerts.isEmpty, "host inbox refetched")
    }

    func testConflictReloadsAndRequiresNewConfirmation() async throws {
        let model = DetailModel(item: item, app: app)
        await model.load()
        let write = try XCTUnwrap(try model.makeAlertWrite(action: .resolve, note: ""))
        reg.on(host: Fixtures.hostName("mac")) { r in
            if r.method == "POST" { return .text("stale", status: 409) }
            return .json(Fixtures.alertDetail(hostID: "h1", state: "acked", version: "v2"))
        }
        let ok = await model.submit(write)
        XCTAssertFalse(ok)
        XCTAssertEqual(model.banner, .conflict)
        XCTAssertEqual(model.detail?.version, "v2")
        XCTAssertTrue(model.canWrite)
        // The old confirmation is bound to the old version and is refused locally.
        let resent = await model.submit(write)
        XCTAssertFalse(resent)
        XCTAssertEqual(reg.requests.filter { $0.method == "POST" }.count, 1)
    }

    func testUncertainOutcomeLocksUntilReload() async throws {
        let model = DetailModel(item: item, app: app)
        await model.load()
        let write = try XCTUnwrap(try model.makeAlertWrite(action: .ack, note: "on it"))
        reg.on(host: Fixtures.hostName("mac")) { r in
            if r.method == "POST" { return .fail(.networkConnectionLost) }
            return .json(Fixtures.alertDetail(hostID: "h1", state: "acked", version: "v2"))
        }
        let ok = await model.submit(write)
        XCTAssertFalse(ok)
        XCTAssertTrue(model.isLocked)
        XCTAssertFalse(app.hasFreshFeed)
        XCTAssertFalse(model.canWrite)
        guard case .uncertain = model.banner else { return XCTFail("\(String(describing: model.banner))") }
        let replayed = await model.submit(write)
        XCTAssertFalse(replayed, "no replay while locked")
        XCTAssertEqual(reg.requests.filter { $0.method == "POST" }.count, 1)

        await model.load()
        XCTAssertFalse(model.isLocked)
        XCTAssertEqual(model.detail?.state, .acked)
    }

    func testRejectedWriteIsReportedWithoutLock() async throws {
        let model = DetailModel(item: item, app: app)
        await model.load()
        let write = try XCTUnwrap(try model.makeAlertWrite(action: nil, note: "fyi"))
        reg.on(host: Fixtures.hostName("mac"), reply: .text("note too long", status: 400))
        let ok = await model.submit(write)
        XCTAssertFalse(ok)
        XCTAssertFalse(model.isLocked)
        XCTAssertEqual(model.banner, .failed(APIError.http(status: 400, message: "note too long").errorDescription!))
    }

    func testFailedRefreshLocksPreviouslyLoadedDetail() async throws {
        let model = DetailModel(item: item, app: app)
        await model.load()
        XCTAssertTrue(model.canWrite)
        reg.on(host: Fixtures.hostName("mac"), reply: .fail(.notConnectedToInternet))
        await model.load()
        XCTAssertNotNil(model.detail)
        XCTAssertFalse(model.canWrite)
    }

    func testIdentityMismatchRevokesOpenDetail() async throws {
        let model = DetailModel(item: item, app: app)
        await model.load()
        let write = try XCTUnwrap(try model.makeAlertWrite(action: .ack, note: "private"))
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "other")))
        await app.refreshAll()
        XCTAssertFalse(model.canWrite)
        let sent = await model.submit(write)
        XCTAssertFalse(sent)
        XCTAssertFalse(reg.requests.contains { $0.method == "POST" })
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.inbox(hostID: "h1")))
        await app.refreshAll()
        XCTAssertFalse(model.canWrite)
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.alertDetail(hostID: "h1")))
        await model.load()
        XCTAssertTrue(model.canWrite)
    }

    func testMismatchedDetailInvalidatesOtherScreens() async throws {
        let first = DetailModel(item: item, app: app)
        let second = DetailModel(item: item, app: app)
        await first.load()
        let write = try XCTUnwrap(try first.makeAlertWrite(action: .ack, note: "private"))
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.alertDetail(hostID: "replacement")))
        await second.load()
        XCTAssertFalse(first.canWrite)
        let sent = await first.submit(write)
        XCTAssertFalse(sent)
        XCTAssertFalse(reg.requests.contains { $0.method == "POST" })
    }

    func testDetailFromImpostorIsRefused() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(Fixtures.alertDetail(hostID: "evil")))
        let model = DetailModel(item: item, app: app)
        await model.load()
        XCTAssertEqual(model.phase, .failed(.identityMismatch(expected: "h1", got: "evil")))
        XCTAssertFalse(model.canWrite)
    }
}

#if DEBUG && targetEnvironment(simulator)
final class SimulatorTrialTests: XCTestCase {
    func testOnlyTwoFixedConsoleRoutesAndPins() throws {
        let a = String(repeating: "a", count: 32), b = String(repeating: "b", count: 32)
        let trial = SimulatorTrial(laptop: .init(port: 31001, id: a), homelab: .init(port: 31002, id: b))
        var host = HostRecord(baseURL: try HostAddress.normalize("laptop.demo.ts.net"))
        let request = try trial.request(.report(project: "p", run: "a/b"), host: host)
        XCTAssertEqual(request.url?.absoluteString, "http://127.0.0.1:31001/api/local/hosts/\(a)/reports/p/a%2Fb")
        XCTAssertThrowsError(try trial.displayName(for: host, receivedID: b))
        XCTAssertThrowsError(try trial.request(.alert(project: "..", id: "a"), host: host))
        host.baseURL = try HostAddress.normalize("external.demo.ts.net")
        XCTAssertThrowsError(try trial.request(.inbox, host: host))
        host.baseURL = try HostAddress.normalize("homelab.demo.ts.net")
        XCTAssertEqual(try trial.displayName(for: host, receivedID: b), "Homelab")
        host.pinnedHostID = a
        XCTAssertThrowsError(try trial.request(.inbox, host: host))
    }
}
#endif
