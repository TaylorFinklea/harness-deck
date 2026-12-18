import Foundation
import XCTest
@testable import HarnessDeckKit

@MainActor
final class FakePlatform: PushPlatform {
    var status: PushAuthorization = .authorized
    var grant: PushAuthorization = .authorized
    var prompts = 0
    var registrations = 0
    /// How long the system prompt stays up.
    var promptDelay: Duration = .zero
    func authorization() async -> PushAuthorization { status }
    func requestAuthorization() async -> PushAuthorization {
        prompts += 1
        if promptDelay > .zero { try? await Task.sleep(for: promptDelay) }
        status = grant
        return status
    }
    func registerForPush() { registrations += 1 }
}

private let refA = String(repeating: "a", count: 64)
private let refB = String(repeating: "0123456789abcdef", count: 4)
private let tokenA = Data([0xAB, 0x01, 0xFF])
private let tokenB = Data([0x10, 0x20])

private func inbox(_ host: String, version: String? = "pv1", refs: String = "[]") -> String {
    let push = version.map { #","push_version":"\#($0)""# } ?? ""
    return #"{"host_id":"\#(host)","name":"mac","reports":[],"alerts":[]\#(push),"notification_refs":\#(refs)}"#
}

final class PushWireTests: XCTestCase {
    func testInboxPushFieldsAreOptionalLenientAndNeverCached() throws {
        let plain = try JSONDecoder().decode(InboxResponse.self, from: Data(Fixtures.inbox(hostID: "h").utf8))
        XCTAssertNil(plain.pushVersion)
        XCTAssertEqual(plain.notificationRefs, [])
        for raw in [#""push_version":"","notification_refs":null"#, #""push_version":7,"notification_refs":{}"#] {
            let r = try JSONDecoder().decode(InboxResponse.self,
                                             from: Data(#"{"host_id":"h","reports":[],"alerts":[],\#(raw)}"#.utf8))
            XCTAssertNil(r.pushVersion)
            XCTAssertEqual(r.notificationRefs, [])
            XCTAssertFalse(r.isIncomplete)
        }
        let refs = """
        [{"ref":"\(refA)","kind":"report","project":"atlas","id":"run","block_id":"pick"},
         {"ref":"\(refB)","kind":"alert","project":"atlas","id":"a1"},
         {"ref":"\(refA.uppercased())","kind":"alert","project":"p","id":"i"},
         {"ref":"abc","kind":"alert","project":"p","id":"i"},
         {"ref":"\(refA)","kind":"report","project":"p","id":"i"},
         {"ref":"\(refB)","kind":"alert","project":"p","id":"i","block_id":"x"},
         {"ref":"\(refB)","kind":"other","project":"p","id":"i"}, 5]
        """
        let r = try JSONDecoder().decode(InboxResponse.self, from: Data(inbox("h", refs: refs).utf8))
        XCTAssertEqual(r.pushVersion, "pv1")
        XCTAssertEqual(r.notificationRefs, [
            NotificationRef(ref: refA, kind: .report, project: "atlas", id: "run", blockID: "pick"),
            NotificationRef(ref: refB, kind: .alert, project: "atlas", id: "a1"),
        ])
        let stored = String(decoding: try JSONEncoder.store.encode(r), as: UTF8.self)
        XCTAssertFalse(stored.contains("push_version"))
        XCTAssertFalse(stored.contains("notification_refs"))
        XCTAssertFalse(stored.contains(refA))
    }

    func testPushReferenceAcceptsOnlyPinAndRef() {
        XCTAssertNotNil(PushReference(["host_id": "lab", "ref": refA]))
        for fields in [["host_id": "lab", "ref": refA.uppercased()], ["host_id": "lab", "ref": String(refA.dropLast())],
                       ["host_id": "", "ref": refA], ["host_id": "a/b", "ref": refA], ["ref": refA],
                       ["host_id": "lab", "ref": refA, "url": "https://x.test"],
                       ["host_id": "lab", "ref": refA, "project": "atlas"]] {
            XCTAssertNil(PushReference(fields))
        }
        // The exact Simulator trial destinations are unchanged.
        XCTAssertNotNil(NotificationTarget(["host_id": "lab", "kind": "alert", "project": "p", "id": "i"]))
        XCTAssertNil(NotificationTarget(["host_id": "lab", "ref": refA]))
    }
}

@MainActor
final class PushModelTests: XCTestCase {
    let reg = StubProtocol.registry
    var root: URL!
    let mac = Fixtures.host("mac", pinned: "h1")
    let lab = Fixtures.host("lab", pinned: "h2")

    override func setUp() async throws {
        reg.reset()
        root = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        try PrivateStore(root: root).saveHosts([mac, lab])
    }

    override func tearDown() async throws { try? FileManager.default.removeItem(at: root) }

    func makeApp(_ platform: FakePlatform? = FakePlatform()) throws -> AppModel {
        let app = AppModel(client: APIClient(configuration: StubProtocol.configuration()), store: try PrivateStore(root: root))
        if let platform { app.attachPush(platform) }
        return app
    }

    /// A host that offers notifications and accepts every registration.
    func serve(_ name: String, pin: String, version: String? = "pv1", status: Int = 200,
               enabledReply: ((Bool) -> String)? = nil) {
        reg.on(host: Fixtures.hostName(name)) { r in
            if r.method == "GET" { return .json(inbox(pin, version: version)) }
            let body = (try? JSONSerialization.jsonObject(with: r.body)) as? [String: Any] ?? [:]
            let enabled = body["enabled"] as? Bool ?? false
            if status != 200 { return .text("raw server detail", status: status) }
            return .json(enabledReply?(enabled) ?? #"{"host_id":"\#(pin)","enabled":\#(enabled)}"#)
        }
    }

    func posts(_ name: String) -> [[String: Any]] {
        reg.requests.filter { $0.method == "POST" && $0.url.host() == Fixtures.hostName(name) }.map {
            XCTAssertEqual($0.url.path(), "/api/v1/device")
            return (try? JSONSerialization.jsonObject(with: $0.body)) as? [String: Any] ?? [:]
        }
    }

    func testEnableWaitsForTokenThenPreflightsAndSendsExactBody() async throws {
        serve("mac", pin: "h1")
        let platform = FakePlatform()
        platform.status = .notDetermined
        let app = try makeApp(platform)
        await app.syncPush()
        XCTAssertEqual(platform.prompts, 0, "nothing prompts until the user chooses")
        XCTAssertEqual(platform.registrations, 0)
        XCTAssertTrue(reg.requests.isEmpty)

        await app.setPush(true, for: mac.id)
        XCTAssertEqual(platform.prompts, 1)
        XCTAssertEqual(platform.registrations, 1)
        XCTAssertEqual(app.pushDelivery(mac.id), .waitingForToken)
        XCTAssertTrue(reg.requests.isEmpty)

        await app.pushTokenReceived(tokenA)
        XCTAssertEqual(reg.requests.map(\.method), ["GET", "POST"])
        XCTAssertEqual(reg.requests[0].url.path(), "/api/v1/inbox")
        let body = try XCTUnwrap(posts("mac").first)
        XCTAssertEqual(Set(body.keys), ["host_id", "version", "request_id", "device_id", "enabled", "token"])
        XCTAssertEqual(body["host_id"] as? String, "h1")
        XCTAssertEqual(body["version"] as? String, "pv1")
        XCTAssertEqual(body["enabled"] as? Bool, true)
        XCTAssertEqual(body["token"] as? String, "ab01ff")
        XCTAssertNotNil(UUID(uuidString: body["request_id"] as? String ?? ""))
        XCTAssertNotNil(UUID(uuidString: body["device_id"] as? String ?? ""))
        XCTAssertEqual(app.pushDelivery(mac.id), .on)
        XCTAssertEqual(app.pushDelivery(lab.id), .off, "hosts are independent")

        // The token is never written to disk; the device id is, privately.
        let saved = String(decoding: try Data(contentsOf: root.appending(path: "hosts.json")), as: UTF8.self)
        XCTAssertFalse(saved.contains("ab01ff"))
        XCTAssertTrue(saved.contains((body["device_id"] as? String ?? "-").uppercased()))
    }

    func testTokenRotationResendsOnlyWhenChangedAndDeviceIDIsStable() async throws {
        serve("mac", pin: "h1")
        serve("lab", pin: "h2")
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        await app.setPush(true, for: lab.id)
        await app.pushTokenReceived(tokenA)
        XCTAssertEqual(posts("mac").count, 1)
        await app.pushTokenReceived(tokenB)
        XCTAssertEqual(posts("mac").map { $0["token"] as? String }, ["ab01ff", "1020"])
        XCTAssertEqual(posts("mac").map { $0["request_id"] as? String }.count, 2)
        XCTAssertNotEqual(posts("mac")[0]["request_id"] as? String, posts("mac")[1]["request_id"] as? String)
        let macDevice = try XCTUnwrap(posts("mac")[0]["device_id"] as? String)
        XCTAssertEqual(posts("mac")[1]["device_id"] as? String, macDevice)
        XCTAssertNotEqual(posts("lab")[0]["device_id"] as? String, macDevice, "device ids are per host")

        // Relaunch: the token arrives again and is re-sent once, same device id.
        let relaunched = try makeApp()
        XCTAssertEqual(relaunched.pushDelivery(mac.id), .on)
        await relaunched.syncPush()
        await relaunched.pushTokenReceived(tokenB)
        XCTAssertEqual(posts("mac").count, 3)
        XCTAssertEqual(posts("mac")[2]["device_id"] as? String, macDevice)
    }

    func testDeniedPermissionNeverOptsIn() async throws {
        serve("mac", pin: "h1")
        let platform = FakePlatform()
        platform.status = .denied
        let app = try makeApp(platform)
        await app.setPush(true, for: mac.id)
        XCTAssertEqual(platform.prompts, 0)
        XCTAssertEqual(app.pushDelivery(mac.id), .problem(.notAllowed))
        XCTAssertNil(app.host(mac.id)?.push)
        XCTAssertTrue(reg.requests.isEmpty)
    }

    func testHostWithoutPushVersionGetsNothing() async throws {
        serve("mac", pin: "h1", version: nil)
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        XCTAssertEqual(reg.requests.map(\.method), ["GET"])
        XCTAssertEqual(app.pushDelivery(mac.id), .problem(.unavailable))
    }

    func testPreflightRefusesAnotherServerAtTheAddress() async throws {
        reg.on(host: Fixtures.hostName("mac"), reply: .json(inbox("intruder")))
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        XCTAssertEqual(reg.requests.map(\.method), ["GET"])
        XCTAssertEqual(app.pushDelivery(mac.id), .problem(.unreachable))
        XCTAssertEqual(app.states[mac.id]?.error, .identityMismatch(expected: "h1", got: "intruder"))
    }

    func testUnverifiedResponsesAreNotTrusted() async throws {
        for reply in [#"{"host_id":"other","enabled":true}"#, #"{"host_id":"h1","enabled":false}"#, #"{"host_id":"h1"}"#] {
            reg.reset()
            try PrivateStore(root: root).saveHosts([mac, lab])
            serve("mac", pin: "h1", enabledReply: { _ in reply })
            let app = try makeApp()
            await app.pushTokenReceived(tokenA)
            await app.setPush(true, for: mac.id)
            XCTAssertEqual(posts("mac").count, 1)
            XCTAssertNotEqual(app.pushDelivery(mac.id), .on, reply)
            XCTAssertNil(app.host(mac.id)?.push?.registered, "outcome unknown")
        }
    }

    func testConflictStopsWithoutRetryingOrTakingTheSlot() async throws {
        serve("mac", pin: "h1", status: 409)
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        XCTAssertEqual(app.pushDelivery(mac.id), .problem(.refused))
        XCTAssertEqual(app.host(mac.id)?.push?.wanted, false)
        await app.syncPush()
        await app.pushTokenReceived(tokenB)
        let relaunched = try makeApp()
        await relaunched.syncPush()
        await relaunched.pushTokenReceived(tokenA)
        XCTAssertEqual(posts("mac").count, 1, "409 is never retried automatically")
        // The host confirmed it applied nothing: no revoke is left pending.
        XCTAssertEqual(relaunched.host(mac.id)?.push?.registered, false)
        XCTAssertEqual(relaunched.pushDelivery(mac.id), .off)
    }

    func testRefreshConflictDoesNotRevokeOrRetryOnRelaunch() async throws {
        serve("mac", pin: "h1")
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        serve("mac", pin: "h1", status: 409)
        await app.pushTokenReceived(tokenB)
        XCTAssertEqual(app.pushDelivery(mac.id), .problem(.refused))
        await app.syncPush()
        let relaunched = try makeApp()
        await relaunched.syncPush()
        await relaunched.pushTokenReceived(tokenB)
        XCTAssertEqual(relaunched.host(mac.id)?.push?.wanted, true)
        XCTAssertEqual(relaunched.host(mac.id)?.push?.registered, true)
        XCTAssertEqual(relaunched.pushDelivery(mac.id), .problem(.refused))
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [true, true])
        serve("mac", pin: "h1")
        await relaunched.setPush(true, for: mac.id)
        XCTAssertEqual(relaunched.pushDelivery(mac.id), .on)
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [true, true, true])
    }

    /// A host that holds the enable reply back, so the test can act while
    /// it is on the wire. Disables answer at once unless `offFails`.
    func serveSlowEnable(offFails: Bool = false) {
        reg.on(host: Fixtures.hostName("mac")) { r in
            if r.method == "GET" { return .json(inbox("h1")) }
            let on = String(decoding: r.body, as: UTF8.self).contains(#""enabled":true"#)
            if !on, offFails { return .fail(.notConnectedToInternet) }
            return .json(#"{"host_id":"h1","enabled":\#(on)}"#, delay: on ? 0.3 : 0)
        }
    }

    func testEnableKilledBeforeReplyStillRevokesOnRelaunch() async throws {
        serveSlowEnable()
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        let id = mac.id
        let enabling = Task { await app.setPush(true, for: id) }
        try await Task.sleep(for: .milliseconds(100))
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [true])
        await app.setPush(false, for: id)
        // Killed here, before the reply: keep the disk exactly as it is now.
        let killed = FileManager.default.temporaryDirectory.appending(path: UUID().uuidString)
        try FileManager.default.copyItem(at: root, to: killed)
        defer { try? FileManager.default.removeItem(at: killed) }
        let saved = try XCTUnwrap(PrivateStore(root: killed).loadHosts().first { $0.id == id }?.push)
        XCTAssertFalse(saved.wanted)
        XCTAssertNil(saved.registered, "the host may already hold this device")
        await enabling.value

        reg.reset()
        serve("mac", pin: "h1")
        let relaunched = AppModel(client: APIClient(configuration: StubProtocol.configuration()),
                                  store: try PrivateStore(root: killed))
        relaunched.attachPush(FakePlatform())
        XCTAssertEqual(relaunched.pushDelivery(id), .turningOff)
        await relaunched.syncPush()
        await relaunched.pushTokenReceived(tokenB)
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [false], "only a revoke, never a re-enable")
        XCTAssertEqual(relaunched.pushDelivery(id), .off)
    }

    func testRemovalDuringEnableWaitsForConfirmedOff() async throws {
        serveSlowEnable()
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        let id = mac.id
        let enabling = Task { await app.setPush(true, for: id) }
        try await Task.sleep(for: .milliseconds(100))
        let removable = await app.turnOffPushBeforeRemoval(id)
        XCTAssertTrue(removable)
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [true, false])
        XCTAssertEqual(app.host(id)?.push?.registered, false)
        await enabling.value
    }

    func testRemovalNeverSucceedsWhileAnEnableIsUnconfirmed() async throws {
        serveSlowEnable(offFails: true)
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        let id = mac.id
        let enabling = Task { await app.setPush(true, for: id) }
        try await Task.sleep(for: .milliseconds(100))
        // Turned off first, then removed, while the enable is still out.
        await app.setPush(false, for: id)
        let removable = await app.turnOffPushBeforeRemoval(id)
        XCTAssertFalse(removable, "the enable landed and the off wasn't confirmed")
        XCTAssertEqual(posts("mac").first?["enabled"] as? Bool, true)
        XCTAssertEqual(posts("mac").last?["enabled"] as? Bool, false)
        XCTAssertEqual(app.pushDelivery(id), .turningOff)
        await enabling.value
    }

    func testLatePermissionPromptNeverOverridesANewerChoice() async throws {
        serve("mac", pin: "h1")
        let platform = FakePlatform()
        platform.status = .notDetermined
        platform.promptDelay = .milliseconds(200)
        let app = try makeApp(platform)
        await app.pushTokenReceived(tokenA)
        let id = mac.id
        let enabling = Task { await app.setPush(true, for: id) }
        try await Task.sleep(for: .milliseconds(50))
        await app.setPush(false, for: id)
        await enabling.value
        XCTAssertEqual(platform.prompts, 1)
        XCTAssertEqual(app.host(id)?.push?.wanted, false)
        XCTAssertEqual(app.pushDelivery(id), .off)

        // Removal while the prompt is up also wins.
        platform.status = .notDetermined
        let again = Task { await app.setPush(true, for: id) }
        try await Task.sleep(for: .milliseconds(50))
        let removable = await app.turnOffPushBeforeRemoval(id)
        XCTAssertTrue(removable)
        await again.value
        XCTAssertEqual(platform.prompts, 2)
        XCTAssertEqual(app.host(id)?.push?.wanted, false)
        XCTAssertTrue(posts("mac").isEmpty)
    }

    func testNoDurableStorageNeverEnrolls() async throws {
        serve("mac", pin: "h1")
        let platform = FakePlatform()
        platform.status = .notDetermined
        let app = AppModel(client: APIClient(configuration: StubProtocol.configuration()), store: nil)
        app.seedForDemo([mac])
        app.attachPush(platform)
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        await app.syncPush()
        XCTAssertEqual(platform.prompts, 0)
        XCTAssertEqual(platform.registrations, 0)
        XCTAssertTrue(reg.requests.isEmpty)
        XCTAssertNil(app.host(mac.id)?.push)
        XCTAssertEqual(app.pushDelivery(mac.id), .problem(.saveFailed))
    }

    func testOfflineDisableStaysPendingAndNeverReenables() async throws {
        serve("mac", pin: "h1")
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        await app.setPush(true, for: mac.id)
        reg.on(host: Fixtures.hostName("mac"), reply: .fail(.notConnectedToInternet))
        await app.setPush(false, for: mac.id)
        XCTAssertEqual(app.pushDelivery(mac.id), .turningOff)
        XCTAssertEqual(app.host(mac.id)?.push?.wanted, false)
        let removable = await app.turnOffPushBeforeRemoval(mac.id)
        XCTAssertFalse(removable, "removal must warn")

        // Relaunch online: only "off" is sent, even after a token arrives.
        serve("mac", pin: "h1")
        let relaunched = try makeApp()
        XCTAssertEqual(relaunched.pushDelivery(mac.id), .turningOff)
        await relaunched.pushTokenReceived(tokenA)
        await relaunched.syncPush()
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [true, false])
        XCTAssertNil(posts("mac")[1]["token"], "no token when disabling")
        XCTAssertEqual(relaunched.pushDelivery(mac.id), .off)
        let removableNow = await relaunched.turnOffPushBeforeRemoval(mac.id)
        XCTAssertTrue(removableNow)
    }

    func testDisableDuringEnableEndsOff() async throws {
        reg.on(host: Fixtures.hostName("mac")) { r in
            if r.method == "GET" { return .json(inbox("h1")) }
            let on = String(decoding: r.body, as: UTF8.self).contains(#""enabled":true"#)
            return .json(#"{"host_id":"h1","enabled":\#(on)}"#, delay: on ? 0.2 : 0)
        }
        let app = try makeApp()
        await app.pushTokenReceived(tokenA)
        let id = mac.id
        let enabling = Task { await app.setPush(true, for: id) }
        try await Task.sleep(for: .milliseconds(100))
        await app.setPush(false, for: mac.id)
        await enabling.value
        XCTAssertEqual(posts("mac").map { $0["enabled"] as? Bool }, [true, false])
        XCTAssertEqual(app.host(mac.id)?.push?.wanted, false)
        XCTAssertEqual(app.host(mac.id)?.push?.registered, false)
        XCTAssertEqual(app.pushDelivery(mac.id), .off)
    }

    func testTapResolvesOnlyThroughAFreshUniqueRef() async throws {
        let refs = #"[{"ref":"\#(refA)","kind":"report","project":"atlas","id":"run","block_id":"pick"},"# +
            #"{"ref":"\#(refB)","kind":"alert","project":"atlas","id":"a1"},{"ref":"\#(refB)","kind":"alert","project":"atlas","id":"a2"}]"#
        reg.on(host: Fixtures.hostName("lab"), reply: .json(inbox("h2", refs: refs)))
        let app = try makeApp(nil)
        let tap = try XCTUnwrap(PushReference(["host_id": "h2", "ref": refA]))
        guard case .found(let target) = await tap.resolve(in: app) else { return XCTFail() }
        XCTAssertEqual(target.key, ItemKey(hostID: "h2", kind: .report, project: "atlas", id: "run"))
        XCTAssertEqual(target.blockID, "pick")
        XCTAssertEqual(target.item(in: app)?.hostRecordID, lab.id)
        guard case .gone = await PushReference(["host_id": "h2", "ref": refB])!.resolve(in: app) else {
            return XCTFail("ambiguous refs never resolve")
        }
        guard case .unknownHost = await PushReference(["host_id": "h9", "ref": refA])!.resolve(in: app) else {
            return XCTFail()
        }
        reg.on(host: Fixtures.hostName("lab"), reply: .json(inbox("h1", refs: refs)))
        guard case .unreachable = await tap.resolve(in: app) else { return XCTFail("wrong server") }
        reg.on(host: Fixtures.hostName("lab"), reply: .fail(.notConnectedToInternet))
        guard case .unreachable = await tap.resolve(in: app) else { return XCTFail("no stale cache") }
        XCTAssertTrue(reg.requests.allSatisfy { $0.method == "GET" && $0.url.path() == "/api/v1/inbox" })
    }
}
