import Foundation

/// A small presentation vocabulary for the peer's existing text projection.
/// Never interpret HTML, link destinations, attachments or remote resources.
public struct ReportText {
    public enum Style { case body, heading, bullet, code }
    public let style: Style
    public let text: String

    public static func parts(_ source: String) -> [Self] {
        // Bound the number of native views for oversized or malformed documents.
        let literal = [Self(style: .body, text: source)]
        guard source.utf8.count <= 64 * 1024 else { return literal }
        let lines = source.components(separatedBy: "\n")
        guard lines.count <= 512 else { return literal }
        var result: [Self] = []
        var i = 0
        while i < lines.count {
            let line = lines[i]
            i += 1
            if line.isEmpty { continue }
            if line.hasPrefix("```") {
                guard let end = lines[i...].firstIndex(of: "```") else { return literal }
                result.append(Self(style: .code, text: lines[i..<end].joined(separator: "\n")))
                i = end + 1
            } else if let prefix = ["# ", "## ", "### "].first(where: { line.hasPrefix($0) }) {
                result.append(Self(style: .heading, text: String(line.dropFirst(prefix.count))))
            } else if line.hasPrefix("- ") || line.hasPrefix("* ") {
                result.append(Self(style: .bullet, text: String(line.dropFirst(2))))
            } else {
                result.append(Self(style: .body, text: line))
            }
        }
        return result.isEmpty ? literal : result
    }

    public var formatted: AttributedString {
        // Keep links (including the actual URL), angle brackets and code literal.
        guard style != .code, text.utf8.count <= 4096,
              !text.contains("["), !text.contains("<"), !text.contains("\n"),
              text.contains("**") || text.contains("`") else { return AttributedString(text) }
        var value = AttributedString()
        var tail = text[...]
        while let start = tail.firstIndex(where: { $0 == "*" || $0 == "`" }) {
            let marker = tail[start] == "*" ? "**" : "`"
            guard tail[start...].hasPrefix(marker) else { return AttributedString(text) }
            let inner = tail.index(start, offsetBy: marker.count)
            guard let end = tail[inner...].range(of: marker), end.lowerBound > inner else {
                return AttributedString(text)
            }
            value += AttributedString(tail[..<start])
            var span = AttributedString(tail[inner..<end.lowerBound])
            span.inlinePresentationIntent = marker == "**" ? .stronglyEmphasized : .code
            value += span
            tail = tail[end.upperBound...]
        }
        value += AttributedString(tail)
        return value
    }
}
