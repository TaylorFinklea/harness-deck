#if DEBUG
import Foundation

/// Synthetic data for SwiftUI previews and the `-demo` launch argument in
/// Debug builds. Every request is answered in-process by `DemoProtocol`;
/// nothing leaves the device and nothing is written to disk. Not compiled
/// into Release builds.
public enum Demo {
    @MainActor
    public static func model() -> AppModel {
        let config = APIClient.hardenedConfiguration()
        config.protocolClasses = [DemoProtocol.self]
        let model = AppModel(client: APIClient(configuration: config), store: nil)
        model.seedForDemo([
            HostRecord(baseURL: URL(string: "https://studio.demo-tailnet.ts.net:7420")!, serverName: "Studio",
                       pinnedHostID: "demo-studio", lastSync: Date()),
            HostRecord(baseURL: URL(string: "https://build.demo-tailnet.ts.net")!, serverName: "Build Box",
                       pinnedHostID: "demo-build", lastSync: Date().addingTimeInterval(-3600)),
        ])
        return model
    }
}

final class DemoProtocol: URLProtocol, @unchecked Sendable {
    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }
    override func stopLoading() {}

    override func startLoading() {
        guard let url = request.url else { return }
        let (status, body) = Self.respond(method: request.httpMethod ?? "GET", url: url)
        let resp = HTTPURLResponse(url: url, statusCode: status, httpVersion: "HTTP/1.1",
                                   headerFields: ["Content-Type": "application/json"])!
        client?.urlProtocol(self, didReceive: resp, cacheStoragePolicy: .notAllowed)
        client?.urlProtocol(self, didLoad: Data(body.utf8))
        client?.urlProtocolDidFinishLoading(self)
    }

    private static func iso(_ minutesAgo: Double) -> String {
        Date().addingTimeInterval(-minutesAgo * 60).formatted(.iso8601)
    }

    static func respond(method: String, url: URL) -> (Int, String) {
        let studio = url.host()?.hasPrefix("studio") == true
        let hostID = studio ? "demo-studio" : "demo-build"
        let path = url.path(percentEncoded: false)
        if method == "POST" { return (200, "{}") }
        if path.hasSuffix("/inbox") {
            if studio {
                return (200, """
                {"host_id":"demo-studio","name":"Studio","reports":[
                 {"project":"harness-deck","run":"2026-12-16-ios","title":"iPhone companion: native inbox","created":"\(iso(12))","harness":"claude-code","status":"done","verdict":"needs review","open_asks":2},
                 {"project":"harness-deck","run":"2026-12-15-search","title":"Saved searches audit","created":"\(iso(1500))","harness":"codex","status":"done","verdict":"pass","open_asks":0}],
                "alerts":[
                 {"project":"harness-deck","id":"ci-red","state":"open","severity":"critical","title":"CI failing on main","count":3,"updated":"\(iso(5))","pending":0},
                 {"project":"site","id":"cert","state":"acked","severity":"warning","title":"TLS certificate expires in 9 days","count":1,"updated":"\(iso(300))","pending":1}]}
                """)
            }
            return (200, """
            {"host_id":"demo-build","name":"Build Box","reports":[
             {"project":"pipeline","run":"r-77","title":"Nightly dependency sweep","created":"\(iso(90))","harness":"opencode","status":"done","verdict":"","open_asks":1}],
            "alerts":[{"project":"pipeline","id":"disk","state":"open","severity":"warning","title":"Disk 92% full","count":1,"updated":"\(iso(40))","pending":0}]}
            """)
        }
        if path.contains("/alerts/") {
            return (200, """
            {"host_id":"\(hostID)","version":"v3","title":"CI failing on main","state":"open",
             "text":"go test ./... failed in internal/render.\\n\\nTestReportPageCSP: renderer <script> missing nonce.\\nFirst seen 3 runs ago.",
             "notes":[{"by":"agent","kind":"comment","text":"Bisecting — likely the new block template.","at":"\(iso(4))"}]}
            """)
        }
        return (200, """
        {"host_id":"\(hostID)","version":"v1","title":"iPhone companion: native inbox",
         "text":"Summary\\n\\nAdded Inbox and Reports tabs backed by remote API v1. Hosts sync in parallel and are pinned by host_id.\\n\\nRisks\\n- Server endpoint ships separately.\\n- <b>Markup</b> is shown literally, never rendered.",
         "questions":[
          {"id":"ship","prompt":"Ship to TestFlight this week?","mode":"approval","options":[]},
          {"id":"tabs","prompt":"Which tabs should open first?","mode":"multi","options":["Inbox","Reports","Hosts"]},
          {"id":"name","prompt":"Anything to rename?","mode":"text","options":[]}]}
        """)
    }
}
#endif
