import Darwin
import Foundation

/// The app's private on-device storage: one directory under Application
/// Support holding the host list and a read-only cache of each host's inbox
/// summaries.
///
/// - Everything is excluded from iCloud/device backup (directory and files).
/// - Files are written atomically with complete data protection, so they are
///   unreadable while the device is locked.
/// - Only summaries are cached. Report bodies, alert notes and questions are
///   always fetched live and never written to disk.
/// - The cache is display-only: nothing is ever sent to a host from it.
public final class PrivateStore: @unchecked Sendable {
    public let root: URL
    private let lock = NSLock()
    private let fm = FileManager.default

    public static func defaultRoot() throws -> URL {
        let base = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                               appropriateFor: nil, create: true)
        return base.appending(path: "HarnessDeck", directoryHint: .isDirectory)
    }

    public init(root: URL) throws {
        self.root = root
        try ensureDirectory(root)
        try ensureDirectory(cacheDirectory)
    }

    var hostsFile: URL { root.appending(path: "hosts.json") }
    var cacheDirectory: URL { root.appending(path: "inbox-cache", directoryHint: .isDirectory) }
    func cacheFile(for hostRecordID: UUID) -> URL {
        cacheDirectory.appending(path: "\(hostRecordID.uuidString.lowercased()).json")
    }

    // MARK: Hosts

    public func loadHosts() -> [HostRecord] {
        lock.withLock {
            guard let data = try? Data(contentsOf: hostsFile),
                  let hosts = try? JSONDecoder.store.decode([HostRecord].self, from: data) else { return [] }
            return hosts
        }
    }

    public func saveHosts(_ hosts: [HostRecord]) throws {
        try lock.withLock { try write(JSONEncoder.store.encode(hosts), to: hostsFile) }
    }

    // MARK: Inbox cache

    public struct CachedInbox: Codable, Equatable, Sendable {
        public var fetched: Date
        public var inbox: InboxResponse
        public init(fetched: Date, inbox: InboxResponse) {
            self.fetched = fetched
            self.inbox = inbox
        }
    }

    /// The cached summaries for a host, but only if they belong to the host's
    /// pinned identity — a cache from a different server is discarded.
    public func loadCache(for host: HostRecord) -> CachedInbox? {
        lock.withLock {
            let url = cacheFile(for: host.id)
            guard let pinned = host.pinnedHostID,
                  let data = try? Data(contentsOf: url),
                  let cached = try? JSONDecoder.store.decode(CachedInbox.self, from: data),
                  cached.inbox.hostID == pinned else {
                try? fm.removeItem(at: url)
                return nil
            }
            return cached
        }
    }

    public func saveCache(_ cached: CachedInbox, for host: HostRecord) throws {
        guard let pinned = host.pinnedHostID, pinned == cached.inbox.hostID else { return }
        try lock.withLock { try write(JSONEncoder.store.encode(cached), to: cacheFile(for: host.id)) }
    }

    public func clearCache(for hostRecordID: UUID) {
        lock.withLock { _ = try? fm.removeItem(at: cacheFile(for: hostRecordID)) }
    }

    /// Removes cache files whose host is no longer in the list (e.g. after a
    /// crash between removing a host and clearing its cache).
    public func pruneCaches(keeping ids: Set<UUID>) {
        lock.withLock {
            let files = (try? fm.contentsOfDirectory(at: cacheDirectory, includingPropertiesForKeys: nil)) ?? []
            let keep = Set(ids.map { "\($0.uuidString.lowercased()).json" })
            for f in files where !keep.contains(f.lastPathComponent) { try? fm.removeItem(at: f) }
        }
    }

    // MARK: Internals

    private func ensureDirectory(_ url: URL) throws {
        try fm.createDirectory(at: url, withIntermediateDirectories: true,
                               attributes: [.posixPermissions: 0o700])
        try Self.excludeFromBackup(url)
    }

    private func write(_ data: Data, to url: URL) throws {
        // Prepare protection and backup exclusion before the one commit point.
        // If any step fails the previous list and in-memory associations agree.
        let temporary = url.deletingLastPathComponent().appending(path: ".\(UUID().uuidString).tmp")
        let path = temporary.path(percentEncoded: false)
        let fd = Darwin.open(path, O_WRONLY | O_CREAT | O_EXCL | O_CLOEXEC, mode_t(0o600))
        guard fd >= 0 else { throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO) }
        let file = FileHandle(fileDescriptor: fd, closeOnDealloc: true)
        defer { try? fm.removeItem(at: temporary) }
        #if os(iOS)
        try fm.setAttributes([.protectionKey: FileProtectionType.complete], ofItemAtPath: path)
        #endif
        try Self.excludeFromBackup(temporary)
        try file.write(contentsOf: data)
        try file.close()
        guard Darwin.rename(path, url.path(percentEncoded: false)) == 0 else {
            throw POSIXError(POSIXErrorCode(rawValue: errno) ?? .EIO)
        }
    }

    static func excludeFromBackup(_ url: URL) throws {
        var u = url
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try u.setResourceValues(values)
    }
}

extension JSONEncoder {
    static var store: JSONEncoder {
        let e = JSONEncoder()
        e.outputFormatting = [.sortedKeys]
        return e
    }
}

extension JSONDecoder {
    static var store: JSONDecoder {
        let d = JSONDecoder()
        return d
    }
}
