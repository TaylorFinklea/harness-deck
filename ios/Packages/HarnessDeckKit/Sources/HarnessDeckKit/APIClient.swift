import Foundation

/// Errors from talking to one host. Each carries enough to tell the user what
/// happened and — for writes — whether the change may have been applied.
public enum APIError: Error, Equatable, LocalizedError {
    /// The host answered with something other than 200/409.
    case http(status: Int, message: String)
    /// 409: the item changed on the host since it was loaded.
    case conflict(message: String)
    /// The response was not the JSON object the API promises.
    case malformed
    /// The response was larger than the app will read.
    case tooLarge
    /// The host tried to redirect; redirects are never followed.
    case redirected
    /// A different `host_id` answered than the one pinned for this host.
    case identityMismatch(expected: String, got: String)
    /// The response carried no `host_id`, so its origin can't be verified.
    case missingIdentity
    /// The request could not be built (e.g. an empty path segment).
    case badRequest
    /// The connection failed before a response arrived.
    case transport(String)

    public var errorDescription: String? {
        switch self {
        case .http(let status, let message):
            message.isEmpty ? "The host returned an error (HTTP \(status))." : "The host returned an error (HTTP \(status)): \(message)"
        case .conflict: "This item changed on the host since you opened it."
        case .malformed: "The host sent a response the app couldn't read."
        case .tooLarge: "The host's response was too large."
        case .redirected: "The host tried to redirect the request, which the app doesn't follow."
        case .identityMismatch:
            "A different harness-deck server is answering at this address. Nothing from it was shown. If you replaced or reinstalled the server, remove the host and add it again."
        case .missingIdentity: "The host didn't identify itself, so its response was ignored."
        case .badRequest: "This item can't be addressed."
        case .transport(let detail): "Couldn't reach the host. \(detail)"
        }
    }

    /// For a write: true when the request may have been applied even though
    /// no success response arrived. The app then refuses further writes to the
    /// item until a fresh read shows its real state.
    public var outcomeUncertain: Bool {
        switch self {
        case .transport, .malformed, .tooLarge, .redirected: true
        case .http(let status, _): status >= 500
        case .conflict, .identityMismatch, .missingIdentity, .badRequest: false
        }
    }
}

/// Refuses every redirect. The task then completes with the 3xx response,
/// which the client reports as `.redirected`.
final class RedirectBlocker: NSObject, URLSessionTaskDelegate, Sendable {
    func urlSession(_ session: URLSession, task: URLSessionTask,
                    willPerformHTTPRedirection response: HTTPURLResponse,
                    newRequest request: URLRequest) async -> URLRequest? {
        nil
    }
}

/// The HTTP client for remote API v1.
///
/// - One ephemeral session: no cookies, no credential storage, no URL cache,
///   nothing written to disk by URLSession.
/// - Redirects are never followed.
/// - Default system TLS trust (Tailscale certificates are publicly trusted);
///   ATS stays at its strict defaults.
/// - Bounded response size and timeouts; no automatic retries of anything.
public final class APIClient: Sendable {
    public static let maxResponseBytes = 4 * 1024 * 1024

    let session: URLSession
    #if DEBUG && targetEnvironment(simulator)
    private let trial: SimulatorTrial?

    init(trial: SimulatorTrial) {
        self.trial = trial
        session = URLSession(configuration: Self.hardenedConfiguration(), delegate: RedirectBlocker(), delegateQueue: nil)
    }
    #endif

    public static func hardenedConfiguration() -> URLSessionConfiguration {
        let c = URLSessionConfiguration.ephemeral
        c.httpCookieStorage = nil
        c.httpShouldSetCookies = false
        c.httpCookieAcceptPolicy = .never
        c.urlCredentialStorage = nil
        c.urlCache = nil
        c.requestCachePolicy = .reloadIgnoringLocalCacheData
        c.timeoutIntervalForRequest = 15
        c.timeoutIntervalForResource = 30
        c.waitsForConnectivity = false
        c.httpMaximumConnectionsPerHost = 4
        c.tlsMinimumSupportedProtocolVersion = .TLSv12
        c.httpAdditionalHeaders = ["Accept": "application/json"]
        return c
    }

    public init(configuration: URLSessionConfiguration = APIClient.hardenedConfiguration()) {
        #if DEBUG && targetEnvironment(simulator)
        trial = nil
        #endif
        session = URLSession(configuration: configuration, delegate: RedirectBlocker(), delegateQueue: nil)
    }

    deinit { session.invalidateAndCancel() }

    // MARK: Reads

    public func inbox(host: HostRecord) async throws(APIError) -> InboxResponse {
        var resp: InboxResponse = try await get(.inbox, host: host)
        #if DEBUG && targetEnvironment(simulator)
        if let trial { resp.name = try trial.displayName(for: host, receivedID: resp.hostID) }
        #endif
        try Self.checkIdentity(resp.hostID, pinned: host.pinnedHostID)
        return resp
    }

    public func detail(_ path: APIPath, host: HostRecord) async throws(APIError) -> DetailResponse {
        let resp: DetailResponse = try await get(path, host: host)
        // Details are only fetched for hosts with a pin; an unpinned host
        // must complete an inbox sync first.
        guard let pinned = host.pinnedHostID else { throw .missingIdentity }
        try Self.checkIdentity(resp.hostID, pinned: pinned)
        return resp
    }

    // MARK: Writes

    /// Sends one write. Never retried: a failure is reported with
    /// `outcomeUncertain` so the caller can lock the item until it re-reads.
    public func send(_ write: WriteRequest, host: HostRecord) async throws(APIError) {
        guard let pinned = host.pinnedHostID, write.body["host_id"] == .string(pinned) else {
            throw .missingIdentity
        }
        let body: Data
        do { body = try JSONEncoder().encode(write.body) } catch { throw .badRequest }
        var req = try request(write.path, host: host)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = body
        _ = try await perform(req)
    }

    // MARK: Internals

    static func checkIdentity(_ got: String, pinned: String?) throws(APIError) {
        guard !got.isEmpty else { throw .missingIdentity }
        if let pinned, pinned != got { throw .identityMismatch(expected: pinned, got: got) }
    }

    private func request(_ path: APIPath, host: HostRecord) throws(APIError) -> URLRequest {
        #if DEBUG && targetEnvironment(simulator)
        if let trial { return try trial.request(path, host: host) }
        #endif
        guard let url = try? path.url(relativeTo: host.baseURL), url.scheme == "https" else { throw .badRequest }
        var req = URLRequest(url: url)
        req.cachePolicy = .reloadIgnoringLocalCacheData
        return req
    }

    private func get<T: Decodable>(_ path: APIPath, host: HostRecord) async throws(APIError) -> T {
        let data = try await perform(try request(path, host: host))
        do {
            return try JSONDecoder().decode(T.self, from: data)
        } catch {
            throw .malformed
        }
    }

    /// Performs a request and returns the body of a 200 response.
    private func perform(_ req: URLRequest) async throws(APIError) -> Data {
        var data = Data()
        let response: URLResponse
        do {
            let (stream, headers) = try await session.bytes(for: req)
            response = headers
            guard headers.expectedContentLength <= Int64(Self.maxResponseBytes) else {
                stream.task.cancel()
                throw APIError.tooLarge
            }
            for try await byte in stream {
                if data.count >= Self.maxResponseBytes {
                    stream.task.cancel()
                    throw APIError.tooLarge
                }
                data.append(byte)
            }
        } catch let error as APIError {
            throw error
        } catch let error as URLError {
            switch error.code {
            case .cancelled: throw .transport("The request was cancelled.")
            case .timedOut: throw .transport("The host took too long to respond. Try again.")
            case .notConnectedToInternet: throw .transport("This iPhone is offline.")
            case .cannotFindHost, .dnsLookupFailed:
                throw .transport("Check the host address and your Tailscale connection.")
            case .secureConnectionFailed, .serverCertificateUntrusted, .serverCertificateHasBadDate,
                 .serverCertificateHasUnknownRoot, .serverCertificateNotYetValid:
                throw .transport("Couldn’t verify the HTTPS connection. Run hdeck doctor on the computer.")
            default: throw .transport("Check your connection and make sure the computer is awake and sharing.")
            }
        } catch {
            throw .transport("Check your connection and try again.")
        }
        guard let http = response as? HTTPURLResponse else { throw .malformed }
        // Belt and braces: the answer must come from the URL that was asked.
        guard http.url == req.url else { throw .redirected }
        switch http.statusCode {
        case 200:
            // The API promises a JSON object on success.
            guard (try? JSONSerialization.jsonObject(with: data)) is [String: Any] else { throw .malformed }
            return data
        case 300...399:
            throw .redirected
        case 409:
            throw .conflict(message: Self.plainMessage(data))
        default:
            throw .http(status: http.statusCode, message: Self.plainMessage(data))
        }
    }

    /// The server's plain-text error, made safe to show: decoded leniently,
    /// control characters removed, trimmed, and capped.
    static func plainMessage(_ data: Data) -> String {
        let text = String(decoding: data.prefix(2048), as: UTF8.self)
        let cleaned = String(text.unicodeScalars.map { $0.properties.generalCategory == .control ? " " : Character($0) })
        let collapsed = cleaned.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        return String(collapsed.prefix(280))
    }
}
