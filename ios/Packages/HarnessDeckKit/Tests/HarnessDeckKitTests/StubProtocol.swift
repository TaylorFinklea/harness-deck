import Foundation
@testable import HarnessDeckKit

/// Intercepts every request made through a test session. No request ever
/// leaves the process; an unregistered host fails with a transport error.
final class StubProtocol: URLProtocol, @unchecked Sendable {
    struct Reply: Sendable {
        var status: Int = 200
        var body: Data = Data()
        var headers: [String: String] = ["Content-Type": "application/json"]
        var delay: TimeInterval = 0
        var failure: URLError.Code?

        static func json(_ s: String, status: Int = 200, delay: TimeInterval = 0) -> Reply {
            Reply(status: status, body: Data(s.utf8), delay: delay)
        }
        static func text(_ s: String, status: Int) -> Reply {
            Reply(status: status, body: Data(s.utf8), headers: ["Content-Type": "text/plain"])
        }
        static func fail(_ code: URLError.Code, delay: TimeInterval = 0) -> Reply {
            Reply(delay: delay, failure: code)
        }
    }

    struct Recorded: Sendable {
        var method: String
        var url: URL
        var headers: [String: String]
        var body: Data
    }

    /// Per-test registry, keyed by URL host. Tests using it run serially
    /// within a class; each test resets it.
    final class Registry: @unchecked Sendable {
        private let lock = NSLock()
        private var routes: [String: (Recorded) -> Reply] = [:]
        private var log: [Recorded] = []

        func reset() { lock.withLock { routes = [:]; log = [] } }
        func on(host: String, _ handler: @escaping (Recorded) -> Reply) { lock.withLock { routes[host] = handler } }
        func on(host: String, reply: Reply) { on(host: host) { _ in reply } }
        var requests: [Recorded] { lock.withLock { log } }

        fileprivate func handle(_ r: Recorded) -> Reply? {
            lock.withLock {
                log.append(r)
                return routes[r.url.host() ?? ""].map { $0(r) }
            }
        }
    }

    static let registry = Registry()

    static func configuration() -> URLSessionConfiguration {
        let c = APIClient.hardenedConfiguration()
        c.protocolClasses = [StubProtocol.self]
        return c
    }

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    private var cancelled = false

    override func startLoading() {
        var body = request.httpBody ?? Data()
        if body.isEmpty, let stream = request.httpBodyStream {
            stream.open()
            var buf = [UInt8](repeating: 0, count: 4096)
            while stream.hasBytesAvailable {
                let n = stream.read(&buf, maxLength: buf.count)
                if n <= 0 { break }
                body.append(buf, count: n)
            }
            stream.close()
        }
        let rec = Recorded(method: request.httpMethod ?? "GET", url: request.url!,
                           headers: request.allHTTPHeaderFields ?? [:], body: body)
        let reply = Self.registry.handle(rec) ?? .fail(.cannotFindHost)
        let deliver: @Sendable () -> Void = { [self] in
            guard !cancelled else { return }
            if let code = reply.failure {
                client?.urlProtocol(self, didFailWithError: URLError(code))
                return
            }
            let resp = HTTPURLResponse(url: rec.url, statusCode: reply.status, httpVersion: "HTTP/1.1",
                                       headerFields: reply.headers)!
            client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: reply.body)
            client?.urlProtocolDidFinishLoading(self)
        }
        if reply.delay > 0 {
            DispatchQueue.global().asyncAfter(deadline: .now() + reply.delay, execute: deliver)
        } else {
            deliver()
        }
    }

    override func stopLoading() { cancelled = true }
}

enum Fixtures {
    static func inbox(hostID: String, name: String = "mac", reports: String = "[]", alerts: String = "[]") -> String {
        #"{"host_id":"\#(hostID)","name":"\#(name)","reports":\#(reports),"alerts":\#(alerts)}"#
    }

    static let report = #"{"project":"alpha","run":"r1","title":"Ship it","created":"2026-12-01T10:00:00Z","harness":"claude","status":"done","verdict":"pass","open_asks":2}"#
    static let alert = #"{"project":"alpha","id":"a1","state":"open","severity":"warning","title":"CI red","count":3,"updated":"2026-12-02T10:00:00Z","pending":0}"#

    static func reportDetail(hostID: String, version: String = "v1") -> String {
        #"{"host_id":"\#(hostID)","version":"\#(version)","title":"Ship it","text":"Body <b>not html</b>","questions":[{"id":"q1","prompt":"Pick","mode":"choice","options":["a","b"]}]}"#
    }

    static func alertDetail(hostID: String, state: String = "open", version: String = "v1") -> String {
        #"{"host_id":"\#(hostID)","version":"\#(version)","title":"CI red","text":"failing","state":"\#(state)","notes":[{"by":"agent","kind":"comment","text":"looking","at":"2026-12-02T10:00:00Z"}]}"#
    }

    static func host(_ name: String, pinned: String? = nil) -> HostRecord {
        HostRecord(baseURL: URL(string: "https://\(name).tail-1234.ts.net")!, pinnedHostID: pinned)
    }

    static func hostName(_ name: String) -> String { "\(name).tail-1234.ts.net" }
}
