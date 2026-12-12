import CryptoKit
import Darwin
import Foundation
import HelperCore

private final class FD {
    let raw: Int32
    init(_ raw: Int32) throws {
        guard raw >= 0 else { throw Failure("Could not open a private helper resource") }
        self.raw = raw
    }
    deinit { Darwin.close(raw) }
}

private func checkFile(_ info: stat, type: mode_t, mode: mode_t) throws {
    guard info.st_uid == getuid(), (info.st_mode & S_IFMT) == type,
          info.st_mode & 0o7777 == mode else { throw Failure("Unsafe helper resource type, owner or mode") }
}

private func verify(_ fd: FD, type: mode_t, mode: mode_t) throws -> stat {
    var info = stat()
    guard fstat(fd.raw, &info) == 0 else { throw Failure("Cannot inspect helper resource") }
    try checkFile(info, type: type, mode: mode)
    return info
}

private func writeAll(_ bytes: Data, _ fd: Int32) throws {
    try bytes.withUnsafeBytes { buf in
        var offset = 0
        while offset < buf.count {
            let n = Darwin.write(fd, buf.baseAddress!.advanced(by: offset), buf.count - offset)
            if n < 0 && errno == EINTR { continue }
            guard n > 0 else { throw Failure("Private write failed") }
            offset += n
        }
    }
}

final class LocalPeer: @unchecked Sendable {
    let token: String
    private let socket: FD
    private let shots: FD
    private let writer = NSLock()
    private let reader = NSLock()
    private var buffered = Data()

    init(dataDir data: String) throws {
        let dir = URL(fileURLWithPath: data).appendingPathComponent("helper").standardizedFileURL
        let dirFD = try FD(open(dir.path, O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC))
        _ = try verify(dirFD, type: S_IFDIR, mode: 0o700)
        shots = try FD(openat(dirFD.raw, "shots", O_RDONLY | O_DIRECTORY | O_NOFOLLOW | O_CLOEXEC))
        _ = try verify(shots, type: S_IFDIR, mode: 0o700)
        let secret = try FD(openat(dirFD.raw, "token", O_RDONLY | O_NONBLOCK | O_NOFOLLOW | O_CLOEXEC))
        let info = try verify(secret, type: S_IFREG, mode: 0o600)
        var bytes = [UInt8](repeating: 0, count: 65)
        guard info.st_nlink == 1, info.st_size == 64, Darwin.read(secret.raw, &bytes, 65) == 64,
              bytes.prefix(64).allSatisfy({ (48...57).contains($0) || (97...102).contains($0) })
        else { throw Failure("Invalid engine token file") }
        token = String(decoding: bytes.prefix(64), as: UTF8.self)

        var entry = stat()
        guard fstatat(dirFD.raw, "helper.sock", &entry, AT_SYMLINK_NOFOLLOW) == 0
        else { throw Failure("Engine socket is unavailable") }
        try checkFile(entry, type: S_IFSOCK, mode: 0o600)
        socket = try FD(Darwin.socket(AF_UNIX, SOCK_STREAM, 0))
        var addr = sockaddr_un()
        let path = dir.appendingPathComponent("helper.sock").path.utf8CString
        guard path.count <= MemoryLayout.size(ofValue: addr.sun_path) else { throw Failure("Socket path too long") }
        addr.sun_family = sa_family_t(AF_UNIX)
        addr.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        withUnsafeMutableBytes(of: &addr.sun_path) { dest in path.withUnsafeBytes { dest.copyBytes(from: $0) } }
        let fd = socket.raw
        let rc = withUnsafePointer(to: &addr) { pointer in
            pointer.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
            }
        }
        var current = stat(), uid: uid_t = 0, gid: gid_t = 0, peer: pid_t = 0
        var len = socklen_t(MemoryLayout.size(ofValue: peer))
        guard rc == 0, lstat(dir.appendingPathComponent("helper.sock").path, &current) == 0,
              entry.st_dev == current.st_dev, entry.st_ino == current.st_ino,
              getpeereid(fd, &uid, &gid) == 0, uid == getuid(),
              getsockopt(fd, SOL_LOCAL, LOCAL_PEERPID, &peer, &len) == 0, peer > 1
        else { throw Failure("Engine socket or peer identity changed") }
        try Self.verifyExecutable(peer)
        var yes: Int32 = 1, timeout = timeval(tv_sec: 3, tv_usec: 0)
        guard setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &yes, socklen_t(MemoryLayout.size(ofValue: yes))) == 0,
              setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &timeout, socklen_t(MemoryLayout.size(ofValue: timeout))) == 0
        else { throw Failure("Cannot secure helper transport") }
    }

    private static func verifyExecutable(_ pid: pid_t) throws {
        guard let peer = executablePath(pid), let me = executablePath(getpid())
        else { throw Failure("Cannot identify engine executable") }
        guard PeerPath.matches(peer: peer, executable: me)
        else { throw PeerMismatch("Socket peer is not the Biv Core beside this program") }
    }

    func acknowledged() throws {
        let line = try readLine()
        guard !line.isEmpty else { throw Failure("Engine closed before acknowledging") }
        try Wire.acknowledge(Wire.decode(line))
    }

    func readLine() throws -> Data {
        reader.lock(); defer { reader.unlock() }
        var line = Data()
        var block = [UInt8](repeating: 0, count: 8192)
        while true {
            if let end = buffered.firstIndex(of: 10) {
                line.append(buffered[...end]); buffered.removeSubrange(...end)
                guard line.count <= Wire.limit else { throw Failure("Frame too large") }
                return line
            }
            line.append(buffered); buffered.removeAll(keepingCapacity: true)
            guard line.count < Wire.limit else { throw Failure("Unterminated frame") }
            let n = Darwin.read(socket.raw, &block, block.count)
            if n < 0 && errno == EINTR { continue }
            if n == 0 && line.isEmpty { return Data() }
            guard n > 0 else { throw Failure("Helper socket closed mid-frame") }
            buffered.append(contentsOf: block.prefix(n))
        }
    }

    func send(_ frame: Data) throws {
        writer.lock(); defer { writer.unlock() }
        try writeAll(frame, socket.raw)
    }

    func savePNG(_ bytes: Data, width: Int, height: Int) throws -> Wire.Object {
        guard (1...(6 << 20)).contains(bytes.count), (1...1568).contains(width), (1...1568).contains(height)
        else { throw Failure("Screenshot exceeds the image limit") }
        let name = UUID().uuidString + ".png"
        let file = try FD(openat(shots.raw, name, O_WRONLY | O_EXCL | O_CREAT | O_NOFOLLOW | O_CLOEXEC, 0o600))
        do { try writeAll(bytes, file.raw) }
        catch { unlinkat(shots.raw, name, 0); throw error }
        return ["path": "shots/"+name, "width": width, "height": height, "size": bytes.count,
                "sha256": SHA256.hash(data: bytes).map { String(format: "%02x", $0) }.joined()]
    }
}
