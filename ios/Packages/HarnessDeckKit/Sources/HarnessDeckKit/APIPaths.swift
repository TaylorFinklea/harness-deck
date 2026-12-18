import Foundation

/// Builds remote API v1 URLs. Every dynamic segment is percent-encoded on its
/// own, so a project or id containing `/`, `?`, `#`, `%` or `..` can never
/// change which endpoint is addressed.
public enum APIPath: Hashable, Sendable {
    case inbox
    case report(project: String, run: String)
    case alert(project: String, id: String)
    case device

    var segments: [String] {
        switch self {
        case .inbox: ["api", "v1", "inbox"]
        case .report(let project, let run): ["api", "v1", "reports", project, run]
        case .alert(let project, let id): ["api", "v1", "alerts", project, id]
        case .device: ["api", "v1", "device"]
        }
    }

    /// Characters left unescaped in a segment: RFC 3986 "unreserved" only.
    private static let unreserved = CharacterSet(charactersIn:
        "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~")

    public static func encodeSegment(_ s: String) -> String {
        // "." and ".." are dot-segments that URL normalisation would collapse.
        if s == "." { return "%2E" }
        if s == ".." { return "%2E%2E" }
        return s.addingPercentEncoding(withAllowedCharacters: unreserved) ?? ""
    }

    public enum BuildError: Error, Equatable { case emptySegment, invalid }

    public func url(relativeTo base: URL) throws(BuildError) -> URL {
        guard segments.allSatisfy({ !$0.isEmpty }) else { throw .emptySegment }
        var comps = URLComponents()
        comps.scheme = base.scheme
        comps.host = base.host()
        comps.port = base.port
        comps.percentEncodedPath = "/" + segments.map(Self.encodeSegment).joined(separator: "/")
        guard let url = comps.url else { throw .invalid }
        return url
    }
}
