import Darwin
import Foundation

public enum Launch: Equatable {
    case serve(dataDir: String, tokenFile: String, language: Language?)
    case placement

    public static func parse(_ arguments: [String]) throws -> Launch {
        if arguments == ["--placement"] { return .placement }
        guard arguments.count % 2 == 0 else { throw Failure("Expected --data-dir and --token-file") }
        var options = [String: String]()
        for i in stride(from: 0, to: arguments.count, by: 2) {
            let key = arguments[i]
            guard ["--data-dir", "--token-file", "--language"].contains(key), options[key] == nil
            else { throw Failure("Unexpected launch argument") }
            options[key] = arguments[i+1]
        }
        guard let data = options["--data-dir"], data.hasPrefix("/"), let token = options["--token-file"]
        else { throw Failure("Expected --data-dir and --token-file") }
        let expected = URL(fileURLWithPath: data).appendingPathComponent("helper/token").standardizedFileURL.path
        guard URL(fileURLWithPath: token).standardizedFileURL.path == expected
        else { throw Failure("Token must be the selected profile's token") }
        var language: Language?
        if let value = options["--language"] {
            guard let chosen = Language(rawValue: value) else { throw Failure("Expected --language ko or en") }
            language = chosen
        }
        return .serve(dataDir: data, tokenFile: token, language: language)
    }
}

public enum ParentLink {
    public static let descriptor: Int32 = 3

    public static func check(_ fd: Int32) throws {
        var info = stat()
        guard fstat(fd, &info) == 0, (info.st_mode & S_IFMT) == S_IFIFO
        else { throw Failure("Expected the screen's pipe on descriptor 3") }
    }

    public static func watch(_ fd: Int32, queue: DispatchQueue, onClose: @escaping () -> Void) -> DispatchSourceRead {
        let source = DispatchSource.makeReadSource(fileDescriptor: fd, queue: queue)
        source.setEventHandler { [weak source] in
            source?.cancel()
            onClose()
        }
        source.resume()
        return source
    }
}

public struct PeerMismatch: Error, CustomStringConvertible {
    public let description: String
    public init(_ description: String) { self.description = description }
}

public enum ExitCode {
    public static func failure(_ error: Error) -> Int32 { error is PeerMismatch ? 4 : 1 }

    public static func reason(_ error: Error) -> String {
        (error as? Failure)?.description ?? (error as? PeerMismatch)?.description ?? "Computer connection failed"
    }
}

public enum PeerPath {
    public static func resolved(_ path: String) -> String? {
        guard let real = realpath(path, nil) else { return nil }
        defer { free(real) }
        return String(cString: real)
    }

    public static func coreBeside(executable: String) -> Bool {
        guard let me = resolved(executable) else { return false }
        var info = stat()
        let core = URL(fileURLWithPath: me).deletingLastPathComponent().appendingPathComponent("biv-core").path
        return stat(core, &info) == 0 && (info.st_mode & S_IFMT) == S_IFREG
    }

    public static func matches(peer: String, executable: String) -> Bool {
        guard let me = resolved(executable), let actual = resolved(peer),
              let expected = resolved(URL(fileURLWithPath: me).deletingLastPathComponent()
                  .appendingPathComponent("biv-core").path) else { return false }
        return actual == expected
    }
}
