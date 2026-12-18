import Foundation

// iPhone notifications, one independent opt-in per pinned host.
//
// - Only the user turns a host on. Nothing here prompts for permission
//   except that explicit choice, and nothing turns a host back on after the
//   user turned it off.
// - Every registration is preceded by a fresh inbox read that verifies the
//   pin and supplies `push_version`. Nothing is sent to a host that doesn't
//   offer notifications.
// - The APNs token lives in memory only. It is re-sent to each opted-in host
//   when it first arrives in a launch or when it changes.
// - A response counts only if it names the pinned host and the state asked
//   for. Anything else leaves the outcome unknown, which keeps an "off"
//   pending until a host confirms it.
// - 409 is never retried automatically, so a host's single slot is never
//   taken from another device.
// - Nothing is enrolled without durable private storage. Before an enable
//   is sent, the host's state is saved as unknown, so an app killed before
//   the reply still revokes on relaunch if the user turned it off.

/// What the user chose for one host and what that host last confirmed.
public struct PushSettings: Codable, Equatable, Hashable, Sendable {
    /// Random, private to one host. Never shown or logged.
    var deviceID: UUID
    /// The user's choice. Only an explicit toggle sets it to true.
    public internal(set) var wanted: Bool
    /// The host's last verified state for this device; nil after a request
    /// whose outcome is unknown.
    public internal(set) var registered: Bool?
    /// A refused token refresh needs an explicit retry, even after relaunch.
    var refreshRefused: Bool?

    init(deviceID: UUID = UUID(), wanted: Bool, registered: Bool? = false) {
        self.deviceID = deviceID
        self.wanted = wanted
        self.registered = registered
    }
}

public enum PushAuthorization: Sendable { case notDetermined, denied, authorized }

/// The system side of notifications, supplied by the app target.
@MainActor
public protocol PushPlatform: AnyObject {
    /// Current permission, without prompting.
    func authorization() async -> PushAuthorization
    /// Prompts once if undecided. Only called from an explicit user choice.
    func requestAuthorization() async -> PushAuthorization
    /// Asks the system for an APNs token. The token arrives through
    /// `AppModel.pushTokenReceived`.
    func registerForPush()
}

/// Why the last attempt for a host didn't finish. Shown in plain words.
public enum PushIssue: Equatable, Sendable {
    case unavailable, notAllowed, refused, rejected, unreachable, noToken, saveFailed
}

/// The delivery state shown for one host.
public enum PushDelivery: Equatable, Sendable {
    case off, updating, on, waitingForToken
    /// The user turned it off but the host hasn't confirmed: it may still send.
    case turningOff
    case problem(PushIssue)
}

/// `POST /api/v1/device`.
struct DeviceRegistration: Encodable, Equatable, Sendable {
    var hostID: String
    var version: String
    var requestID: String
    var deviceID: String
    var enabled: Bool
    var token: String?

    enum CodingKeys: String, CodingKey {
        case hostID = "host_id", version, requestID = "request_id", deviceID = "device_id", enabled, token
    }
}

struct DeviceResponse: Decodable {
    var hostID: String
    var enabled: Bool
    enum CodingKeys: String, CodingKey { case hostID = "host_id", enabled }
}

extension APIClient {
    /// Sends one registration change and accepts only a response that names
    /// the pinned host and the requested state. Never retried.
    func registerDevice(_ registration: DeviceRegistration, host: HostRecord) async throws(APIError) {
        guard let pinned = host.pinnedHostID, registration.hostID == pinned else { throw .missingIdentity }
        let body: Data
        do { body = try JSONEncoder().encode(registration) } catch { throw .badRequest }
        var req = try request(.device, host: host)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = body
        let data = try await perform(req)
        guard let resp = try? JSONDecoder().decode(DeviceResponse.self, from: data) else { throw .malformed }
        try Self.checkIdentity(resp.hostID, pinned: pinned)
        guard resp.enabled == registration.enabled else { throw .malformed }
    }
}

extension Data {
    var lowercaseHex: String { map { String(format: "%02x", $0) }.joined() }
}

extension AppModel {
    public var pushSupported: Bool { pushPlatform != nil }

    /// Installs the system side. Call once, from the build that may register.
    public func attachPush(_ platform: any PushPlatform) {
        pushPlatform = platform
    }

    public func pushDelivery(_ id: UUID) -> PushDelivery {
        let state = states[id]
        if state?.pushBusy == true { return .updating }
        let settings = host(id)?.push
        if let issue = state?.pushIssue {
            // An unfinished "off" stays a warning whatever stopped it.
            if settings?.wanted == false, settings?.registered != false { return .turningOff }
            return .problem(issue)
        }
        guard let settings else { return .off }
        if !settings.wanted { return settings.registered == false ? .off : .turningOff }
        if settings.refreshRefused == true { return .problem(.refused) }
        if settings.registered == true { return .on }
        return .waitingForToken
    }

    /// The user's explicit choice for one host.
    public func setPush(_ on: Bool, for id: UUID) async {
        guard let platform = pushPlatform, let host = host(id), host.pinnedHostID != nil else { return }
        let choice = UUID()
        pushChoice[id] = choice
        states[id]?.pushIssue = nil
        if on {
            // Without durable storage a later "off" couldn't be remembered.
            guard store != nil else {
                states[id]?.pushIssue = .saveFailed
                return
            }
            var auth = await platform.authorization()
            if auth == .notDetermined { auth = await platform.requestAuthorization() }
            // A newer choice or a removal made during the prompt wins.
            guard pushChoice[id] == choice, self.host(id) != nil else { return }
            guard auth == .authorized else {
                states[id]?.pushIssue = .notAllowed
                return
            }
            guard updatePush(id, { $0.wanted = true; $0.refreshRefused = nil }) else { return }
            if apnsToken == nil {
                tokenFailed = false
                platform.registerForPush()
                return
            }
        } else {
            guard updatePush(id, { $0.wanted = false; $0.refreshRefused = nil }) else { return }
        }
        await reconcilePush(id)
    }

    /// Launch and foreground: notice revoked permission, finish pending
    /// "off" requests, and ask for this launch's token if any host wants it.
    /// Never prompts.
    public func syncPush() async {
        guard let platform = pushPlatform, store != nil else { return }
        let opted = hosts.filter { $0.push?.wanted == true }.map(\.id)
        let pendingOff = hosts.filter { $0.push.map { !$0.wanted && $0.registered != false } ?? false }.map(\.id)
        if !opted.isEmpty {
            let allowed = await platform.authorization() == .authorized
            for id in opted {
                if !allowed { states[id]?.pushIssue = .notAllowed }
                else if states[id]?.pushIssue == .notAllowed { states[id]?.pushIssue = nil }
            }
            if allowed {
                if apnsToken == nil { platform.registerForPush() }
                // A host that failed earlier is retried; 409 waits for the user.
                await reconcileAll(opted.filter { states[$0]?.pushIssue != .refused })
            }
        }
        await reconcileAll(pendingOff)
    }

    /// The APNs token for this launch, possibly rotated.
    public func pushTokenReceived(_ token: Data) async {
        guard pushPlatform != nil, (1...256).contains(token.count) else { return }
        apnsToken = token.lowercaseHex
        tokenFailed = false
        let opted = hosts.filter { $0.push?.wanted == true }.map(\.id)
        for id in opted where states[id]?.pushIssue == .noToken { states[id]?.pushIssue = nil }
        await reconcileAll(opted)
    }

    public func pushTokenFailed() {
        tokenFailed = true
        for host in hosts where host.push?.wanted == true && apnsToken == nil {
            states[host.id]?.pushIssue = .noToken
        }
    }

    /// Before removing a host, ask it to stop. Returns false when the host
    /// may still send notifications, so the caller can warn first.
    public func turnOffPushBeforeRemoval(_ id: UUID) async -> Bool {
        // A permission prompt still open can no longer turn this host on.
        pushChoice[id] = UUID()
        let settings = host(id)?.push
        let needsOff = settings.map { $0.wanted || $0.registered != false } ?? false
        // A request still on the wire may yet turn the host on.
        guard needsOff || pushInFlight.contains(id) else { return true }
        if pushPlatform == nil { return false }
        await setPush(false, for: id)
        // Another pass may still be finishing; each request times out.
        while pushInFlight.contains(id), host(id) != nil {
            try? await Task.sleep(for: .milliseconds(200))
        }
        return host(id)?.push?.registered == false
    }

    // MARK: Internals

    /// Persists a change to one host's settings before anything is sent, so
    /// a relaunch can never resurrect an older choice.
    @discardableResult
    func updatePush(_ id: UUID, _ change: (inout PushSettings) -> Void) -> Bool {
        guard let i = hosts.firstIndex(where: { $0.id == id }) else { return false }
        var next = hosts
        var settings = next[i].push ?? PushSettings(wanted: false)
        change(&settings)
        next[i].push = settings
        do {
            guard let store else { throw CocoaError(.fileWriteUnknown) }
            try store.saveHosts(next)
        } catch {
            states[id]?.pushIssue = .saveFailed
            return false
        }
        hosts = next
        return true
    }

    /// Hosts are independent: a slow one never delays another.
    func reconcileAll(_ ids: [UUID]) async {
        await withTaskGroup(of: Void.self) { group in
            for id in ids { group.addTask { await self.reconcilePush(id) } }
        }
    }

    /// Runs at most one request sequence per host. A change made meanwhile
    /// is picked up by another pass once the current one finishes.
    func reconcilePush(_ id: UUID) async {
        guard pushPlatform != nil else { return }
        guard !pushInFlight.contains(id) else {
            pushRerun.insert(id)
            return
        }
        pushInFlight.insert(id)
        defer {
            pushInFlight.remove(id)
            states[id]?.pushBusy = false
        }
        repeat {
            pushRerun.remove(id)
            await reconcileOnce(id)
        } while pushRerun.contains(id) && host(id) != nil
    }

    private func reconcileOnce(_ id: UUID) async {
        guard let host = host(id), let pin = host.pinnedHostID, let settings = host.push else { return }
        let enable = settings.wanted
        let token = apnsToken
        if enable {
            guard settings.refreshRefused != true else { return }
            guard let token else {
                if tokenFailed { states[id]?.pushIssue = .noToken }
                return
            }
            if settings.registered == true, confirmedTokens[id] == token { return }
        } else if settings.registered == false {
            return
        }
        states[id]?.pushBusy = true

        // Preflight: a fresh, pin-verified read supplies the version.
        let version: String
        do {
            guard let v = try await client.inbox(host: host).pushVersion else {
                states[id]?.pushIssue = .unavailable
                return
            }
            version = v
        } catch {
            if case .identityMismatch = error { identityFailed(id, error: error) }
            if case .missingIdentity = error { identityFailed(id, error: error) }
            states[id]?.pushIssue = .unreachable
            return
        }
        // The choice or the host may have changed during the read.
        guard let current = self.host(id), current.pinnedHostID == pin, current.push == settings else {
            pushRerun.insert(id)
            return
        }
        // Before an enable leaves, the host may hold this device from here on.
        // Saved first so a kill before the reply still leaves an "off" to send.
        let before = settings.registered
        if enable, before != nil {
            guard updatePush(id, { $0.registered = nil }) else { return }
        }
        let registration = DeviceRegistration(
            hostID: pin, version: version, requestID: UUID().uuidString.lowercased(),
            deviceID: settings.deviceID.uuidString.lowercased(), enabled: enable, token: enable ? token : nil)
        do {
            try await client.registerDevice(registration, host: current)
            // A verified fact about the host, whatever the user chose since.
            states[id]?.pushIssue = nil
            confirmedTokens[id] = enable ? token : nil
            recordRegistered(id, deviceID: settings.deviceID, enable)
        } catch {
            confirmedTokens[id] = nil
            switch error {
            case .conflict:
                // The host kept its old state. An unsuccessful first enrollment
                // can switch back off. A refresh must never request a revoke.
                if enable {
                    guard self.host(id)?.push?.deviceID == settings.deviceID else { return }
                    guard updatePush(id, { current in
                        current.registered = before
                        guard current.wanted else { return }
                        if before == false { current.wanted = false }
                        else { current.refreshRefused = true }
                    }) else { return }
                    if self.host(id)?.push?.refreshRefused == true || before == false {
                        states[id]?.pushIssue = .refused
                    }
                } else {
                    states[id]?.pushIssue = .unreachable
                }
            case .identityMismatch, .missingIdentity:
                // Something answered the write, but not the pinned host.
                identityFailed(id, error: error)
                recordRegistered(id, deviceID: settings.deviceID, nil)
                states[id]?.pushIssue = .unreachable
            case .http(let status, _) where status == 404 || status == 501:
                if enable { recordRegistered(id, deviceID: settings.deviceID, before) }
                states[id]?.pushIssue = .unavailable
            case let e where e.outcomeUncertain:
                recordRegistered(id, deviceID: settings.deviceID, nil)
                states[id]?.pushIssue = .unreachable
            default:
                // Refused outright, so not applied.
                if enable { recordRegistered(id, deviceID: settings.deviceID, before) }
                states[id]?.pushIssue = .rejected
            }
        }
    }

    private func recordRegistered(_ id: UUID, deviceID: UUID, _ value: Bool?) {
        guard host(id)?.push?.deviceID == deviceID else { return }
        updatePush(id) { $0.registered = value }
    }
}
