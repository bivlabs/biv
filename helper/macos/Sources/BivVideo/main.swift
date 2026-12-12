import AVFoundation
import CoreGraphics
import CoreText
import Darwin
import Foundation
import HelperCore
import ImageIO
import UniformTypeIdentifiers

func leave(_ message: String) -> Never {
    FileHandle.standardError.write(Data((message + "\n").utf8))
    exit(2)
}

func answer(_ reply: VideoReply) -> Never {
    FileHandle.standardOutput.write(reply.json())
    exit(0)
}

func frames(_ request: VideoRequest) async -> VideoReply {
    let asset = AVURLAsset(url: URL(fileURLWithPath: "/dev/fd/\(VideoRequest.descriptor)"), options: [
        AVURLAssetOverrideMIMETypeKey: request.mime,
        AVURLAssetReferenceRestrictionsKey: AVAssetReferenceRestrictions.forbidAll.rawValue,
    ])
    do {
        let (duration, protected) = try await asset.load(.duration, .hasProtectedContent)
        if protected { return .refused(.protected) }
        guard VideoPlan.readable(duration.seconds) else { return .refused(.damaged) }
        guard let track = try await asset.loadTracks(withMediaType: .video).first else { return .refused(.no_video) }
        let (size, transform) = try await track.load(.naturalSize, .preferredTransform)
        let shown = size.applying(transform)
        guard let times = VideoPlan.times(duration: duration.seconds, start: request.start, end: request.end,
                                          count: request.count) else { return .refused(.outside_clip) }
        let layout = VideoLayout(frameWidth: abs(shown.width), frameHeight: abs(shown.height))
        let generator = AVAssetImageGenerator(asset: asset)
        generator.requestedTimeToleranceBefore = .zero
        generator.requestedTimeToleranceAfter = .zero
        generator.appliesPreferredTrackTransform = true
        generator.maximumSize = CGSize(width: layout.tileWidth, height: layout.tileHeight)
        var moments: [(image: CGImage, at: Double)] = []
        for time in times {
            let (image, actual) = try await generator.image(at: CMTime(seconds: time, preferredTimescale: 600))
            if let last = moments.last, actual.seconds <= last.at { continue }
            moments.append((image, actual.seconds))
        }
        guard !moments.isEmpty else { return .refused(.damaged) }
        var sheets: [Data] = []
        for range in VideoLayout.sheets(moments.count) {
            guard let sheet = draw(Array(moments[range]), layout: layout) else { return .refused(.damaged) }
            sheets.append(sheet)
        }
        return .ok(duration: duration.seconds, times: moments.prefix(VideoLayout.perSheet * VideoLayout.maxSheets).map(\.at),
                   sheets: sheets)
    } catch {
        return .refused(VideoKind.from(errorCode: (error as NSError).code))
    }
}

func draw(_ moments: [(image: CGImage, at: Double)], layout: VideoLayout) -> Data? {
    let size = layout.size(tiles: moments.count)
    guard let context = CGContext(data: nil, width: size.width, height: size.height, bitsPerComponent: 8, bytesPerRow: 0,
                                  space: CGColorSpaceCreateDeviceRGB(), bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)
    else { return nil }
    context.setFillColor(gray: 0.1, alpha: 1)
    context.fill(CGRect(x: 0, y: 0, width: size.width, height: size.height))
    let font = CTFontCreateUIFontForLanguage(.system, 26, nil)
    for (n, moment) in moments.enumerated() {
        let corner = layout.origin(n)
        let tile = CGRect(x: corner.x, y: size.height - corner.y - layout.tileHeight,
                          width: layout.tileWidth, height: layout.tileHeight)
        let fitted = AVMakeRect(aspectRatio: CGSize(width: moment.image.width, height: moment.image.height), insideRect: tile)
        context.draw(moment.image, in: fitted)
        var attributes: [NSAttributedString.Key: Any] = [
            NSAttributedString.Key(kCTForegroundColorAttributeName as String): CGColor(gray: 1, alpha: 1)]
        if let font { attributes[NSAttributedString.Key(kCTFontAttributeName as String)] = font }
        let line = CTLineCreateWithAttributedString(NSAttributedString(string: VideoClock.label(moment.at), attributes: attributes))
        let bounds = CTLineGetBoundsWithOptions(line, [])
        context.setFillColor(red: 0, green: 0, blue: 0, alpha: 0.7)
        context.fill(CGRect(x: tile.minX + 8, y: tile.minY + 8, width: bounds.width + 16, height: bounds.height + 12))
        context.textPosition = CGPoint(x: tile.minX + 16, y: tile.minY + 14 - bounds.origin.y)
        CTLineDraw(line, context)
    }
    guard let image = context.makeImage() else { return nil }
    for quality in VideoLayout.qualities {
        let data = NSMutableData()
        guard let out = CGImageDestinationCreateWithData(data, UTType.jpeg.identifier as CFString, 1, nil) else { return nil }
        CGImageDestinationAddImage(out, image, [kCGImageDestinationLossyCompressionQuality: quality] as CFDictionary)
        if CGImageDestinationFinalize(out), data.length <= VideoLayout.sheetBytes { return data as Data }
    }
    return nil
}

umask(0o077)
let request: VideoRequest
do { request = try VideoRequest.parse(Array(CommandLine.arguments.dropFirst())) } catch { leave("\(error)") }
var described = stat()
guard fstat(VideoRequest.descriptor, &described) == 0, (described.st_mode & S_IFMT) == S_IFREG
else { leave("Expected the video on descriptor 3") }
answer(await frames(request))
