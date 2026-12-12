import Foundation

public enum VideoTypes {
    public static let mime: [String: String] = ["mov": "video/quicktime", "mp4": "video/mp4", "m4v": "video/x-m4v"]
}

public struct VideoRequest: Equatable {
    public static let descriptor: Int32 = 3
    public static let maxCount = 18

    public let type: String, mime: String, count: Int, start: Double?, end: Double?

    public static func parse(_ arguments: [String]) throws -> VideoRequest {
        guard arguments.count % 2 == 0 else { throw Failure("Expected --type and --count") }
        var options = [String: String]()
        for i in stride(from: 0, to: arguments.count, by: 2) {
            let key = arguments[i]
            guard ["--type", "--count", "--start", "--end"].contains(key), options[key] == nil
            else { throw Failure("Unexpected video argument") }
            options[key] = arguments[i + 1]
        }
        guard let type = options["--type"], let mime = VideoTypes.mime[type] else { throw Failure("Expected a known --type") }
        guard let text = options["--count"], let count = Int(text), (1...maxCount).contains(count)
        else { throw Failure("Expected --count from 1 to 18") }
        let start = try options["--start"].map(seconds), end = try options["--end"].map(seconds)
        if let start, let end, start >= end { throw Failure("Expected --start before --end") }
        return VideoRequest(type: type, mime: mime, count: count, start: start, end: end)
    }

    private static func seconds(_ text: String) throws -> Double {
        guard let value = Double(text), value.isFinite, value >= 0 else { throw Failure("Expected seconds") }
        return value
    }
}

public enum VideoKind: String, Codable, Sendable {
    case ok, unsupported_format, damaged, protected, no_video, outside_clip

    public static func from(errorCode: Int) -> VideoKind {
        switch errorCode {
        case -11828: return .unsupported_format
        case -11831, -11835: return .protected
        default: return .damaged
        }
    }
}

public enum VideoPlan {
    public static let spacing = 0.5

    public static func readable(_ duration: Double) -> Bool { duration.isFinite && duration > 0 }

    public static func times(duration: Double, start: Double?, end: Double?, count: Int) -> [Double]? {
        let from = start ?? 0, to = min(end ?? duration, duration)
        guard readable(duration), from < to, count > 0 else { return nil }
        let span = to - from
        let n = Int(min(Double(count), max(1, (span / spacing).rounded(.down))))
        return (0..<n).map { from + (Double($0) + 0.5) * span / Double(n) }
    }
}

public struct VideoLayout: Equatable {
    public static let edge = 640, columns = 3, perSheet = 9, maxSheets = 2
    public static let sheetBytes = 2 << 20
    public static let qualities = [0.8, 0.65, 0.5, 0.35]

    public let tileWidth: Int, tileHeight: Int

    public init(frameWidth: Double, frameHeight: Double) {
        guard frameWidth > 0, frameHeight > 0 else {
            tileWidth = Self.edge; tileHeight = Self.edge * 9 / 16
            return
        }
        if frameWidth >= frameHeight {
            tileWidth = Self.edge
            tileHeight = max(1, Int((Double(Self.edge) * frameHeight / frameWidth).rounded()))
        } else {
            tileHeight = Self.edge
            tileWidth = max(1, Int((Double(Self.edge) * frameWidth / frameHeight).rounded()))
        }
    }

    public static func sheets(_ count: Int) -> [Range<Int>] {
        stride(from: 0, to: min(count, perSheet * maxSheets), by: perSheet).map { $0..<min($0 + perSheet, count) }
    }

    public func size(tiles: Int) -> (width: Int, height: Int) {
        let rows = (tiles + Self.columns - 1) / Self.columns
        return (min(tiles, Self.columns) * tileWidth, rows * tileHeight)
    }

    public func origin(_ n: Int) -> (x: Int, y: Int) {
        ((n % Self.columns) * tileWidth, (n / Self.columns) * tileHeight)
    }
}

public enum VideoClock {
    public static func label(_ seconds: Double) -> String {
        let tenths = Int((max(0, seconds) * 10).rounded(.down))
        let hours = tenths / 36000, minutes = tenths / 600 % 60, secs = tenths / 10 % 60, tenth = tenths % 10
        if hours > 0 { return String(format: "%d:%02d:%02d.%d", hours, minutes, secs, tenth) }
        return String(format: "%d:%02d.%d", minutes, secs, tenth)
    }
}

public struct VideoReply: Codable, Equatable {
    public let kind: VideoKind
    public let duration: Double?
    public let times: [Double]?
    public let sheets: [String]?

    public static func refused(_ kind: VideoKind) -> VideoReply {
        VideoReply(kind: kind, duration: nil, times: nil, sheets: nil)
    }

    public static func ok(duration: Double, times: [Double], sheets: [Data]) -> VideoReply {
        let milliseconds = { (t: Double) in (t * 1000).rounded() / 1000 }
        return VideoReply(kind: .ok, duration: milliseconds(duration), times: times.map(milliseconds),
                          sheets: sheets.map { $0.base64EncodedString() })
    }

    public func json() -> Data {
        let encoder = JSONEncoder()
        encoder.outputFormatting = .sortedKeys
        return ((try? encoder.encode(self)) ?? Data(#"{"kind":"damaged"}"#.utf8)) + Data("\n".utf8)
    }
}
