#if DEBUG && targetEnvironment(simulator)
import Foundation

/// Only the separately bundled Simulator trial supplies these two consoles.
/// Addresses entered in Hosts never choose a network destination.
public struct SimulatorTrial: Decodable, Sendable {
    struct Console: Decodable, Sendable {
        let port: UInt16
        let id: String
    }

    let laptop: Console
    let homelab: Console

    private static let laptopURL = URL(string: "https://laptop.demo.ts.net")!
    private static let homelabURL = URL(string: "https://homelab.demo.ts.net")!

    private func console(_ host: HostRecord) throws(APIError) -> Console {
        let target: Console
        switch host.baseURL {
        case Self.laptopURL: target = laptop
        case Self.homelabURL: target = homelab
        default: throw .badRequest
        }
        guard target.port > 1023, target.id.utf8.count == 32,
              target.id.allSatisfy({ $0.isHexDigit }), host.pinnedHostID == nil || host.pinnedHostID == target.id
        else { throw .badRequest }
        return target
    }

    func request(_ path: APIPath, host: HostRecord) throws(APIError) -> URLRequest {
        let target = try console(host)
        var url = URLComponents()
        url.scheme = "http"
        url.host = "127.0.0.1"
        url.port = Int(target.port)
        let parts = path.segments.dropFirst(2)
        guard parts.allSatisfy({ !$0.isEmpty && $0 != "." && $0 != ".." }) else { throw .badRequest }
        url.percentEncodedPath = "/api/local/hosts/\(target.id)/" + parts.map(APIPath.encodeSegment).joined(separator: "/")
        guard let dest = url.url else { throw .badRequest }
        var request = URLRequest(url: dest, timeoutInterval: 4)
        request.setValue("1", forHTTPHeaderField: "X-Hdeck-Local")
        return request
    }

    func displayName(for host: HostRecord, receivedID: String) throws(APIError) -> String {
        try APIClient.checkIdentity(receivedID, pinned: console(host).id)
        return host.baseURL == Self.laptopURL ? "Laptop" : "Homelab"
    }

    @MainActor
    public func model() throws -> AppModel {
        let hosts = [
            HostRecord(baseURL: Self.laptopURL, serverName: "Laptop", pinnedHostID: laptop.id),
            HostRecord(baseURL: Self.homelabURL, serverName: "Homelab", pinnedHostID: homelab.id),
        ]
        for host in hosts { _ = try console(host) }
        guard laptop.id != homelab.id, laptop.port != homelab.port else { throw APIError.badRequest }
        let root = FileManager.default.temporaryDirectory.appending(path: "Trial-\(laptop.id)")
        let store = try PrivateStore(root: root)
        if !FileManager.default.fileExists(atPath: store.hostsFile.path) { try store.saveHosts(hosts) }
        return AppModel(client: APIClient(trial: self), store: store)
    }
}
#endif
