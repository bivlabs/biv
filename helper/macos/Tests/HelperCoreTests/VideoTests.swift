import Foundation
import HelperCore
import Testing

@Test func videoRequestTakesTypeCountAndAnOptionalRange() throws {
    let whole = try VideoRequest.parse(["--type", "mov", "--count", "18"])
    #expect(whole.type == "mov" && whole.mime == "video/quicktime" && whole.count == 18 && whole.start == nil && whole.end == nil)
    let range = try VideoRequest.parse(["--end", "9.5", "--type", "mp4", "--start", "2", "--count", "6"])
    #expect(range.type == "mp4" && range.mime == "video/mp4" && range.count == 6 && range.start == 2 && range.end == 9.5)
    let bad: [[String]] = [
        [], ["--type", "mov"], ["--count", "18"], ["--type", "webm", "--count", "18"], ["--type", "MOV", "--count", "18"],
        ["--type", "mov", "--count", "19"], ["--type", "mov", "--count", "0"], ["--type", "mov", "--count", "x"],
        ["--type", "mov", "--count", "18", "--start", "5", "--end", "5"], ["--type", "mov", "--count", "18", "--start", "-1"],
        ["--type", "mov", "--count", "18", "--end", "nan"], ["--type", "mov", "--count", "18", "--path", "/tmp/a.mov"],
        ["--type", "mov", "--type", "mp4", "--count", "18"], ["--type", "mov", "--count"],
    ]
    for arguments in bad {
        #expect(throws: Failure.self) { try VideoRequest.parse(arguments) }
    }
}

@Test func videoTypesAreTheOnesTheEngineKnows() {
    #expect(VideoTypes.mime == ["mov": "video/quicktime", "mp4": "video/mp4", "m4v": "video/x-m4v"])
}

@Test func videoPlanSpreadsAtMostEighteenMomentsOverTheRange() throws {
    let long = try #require(VideoPlan.times(duration: 600, start: nil, end: nil, count: 18))
    #expect(long.count == 18)
    #expect(zip(long, long.dropFirst()).allSatisfy { $0 < $1 })
    #expect(long.first! > 0 && long.last! < 600)
    let short = try #require(VideoPlan.times(duration: 3, start: nil, end: nil, count: 18))
    #expect(short.count == 6)
    let range = try #require(VideoPlan.times(duration: 600, start: 40, end: 50, count: 18))
    #expect(range.count == 18 && range.allSatisfy { $0 > 40 && $0 < 50 })
    let clipped = try #require(VideoPlan.times(duration: 10, start: 8, end: 30, count: 18))
    #expect(clipped.count == 4 && clipped.allSatisfy { $0 > 8 && $0 < 10 })
    #expect(VideoPlan.times(duration: 0.1, start: nil, end: nil, count: 18)?.count == 1)
    #expect(VideoPlan.times(duration: 10, start: 10, end: nil, count: 18) == nil)
    #expect(VideoPlan.times(duration: 0, start: nil, end: nil, count: 18) == nil)
}

@Test func videoPlanTrustsOnlyAFiniteDurationAboveZero() throws {
    #expect(!VideoPlan.readable(.infinity))
    #expect(!VideoPlan.readable(.nan))
    #expect(!VideoPlan.readable(0) && !VideoPlan.readable(-1))
    #expect(VideoPlan.readable(1e300))
    #expect(VideoPlan.times(duration: .infinity, start: nil, end: nil, count: 18) == nil)
    #expect(VideoPlan.times(duration: .nan, start: nil, end: nil, count: 18) == nil)
    let huge = try #require(VideoPlan.times(duration: 1e300, start: nil, end: nil, count: 18))
    #expect(huge.count == 18 && zip(huge, huge.dropFirst()).allSatisfy { $0 < $1 })
    let far = try #require(VideoPlan.times(duration: 1e300, start: 1e299, end: nil, count: 18))
    #expect(far.count == 18 && far.allSatisfy { $0 >= 1e299 })
}

@Test func videoLayoutKeepsTheShapeWithinTwoSheetsOfNine() {
    let wide = VideoLayout(frameWidth: 1920, frameHeight: 1080)
    #expect(wide.tileWidth == 640 && wide.tileHeight == 360)
    #expect(wide.size(tiles: 9) == (1920, 1080))
    #expect(wide.size(tiles: 4) == (1920, 720))
    #expect(wide.size(tiles: 2) == (1280, 360))
    let tall = VideoLayout(frameWidth: 1080, frameHeight: 1920)
    #expect(tall.tileWidth == 360 && tall.tileHeight == 640)
    #expect(tall.size(tiles: 9) == (1080, 1920))
    #expect(VideoLayout(frameWidth: 0, frameHeight: 0).tileWidth == 640)
    #expect(VideoLayout.sheets(18) == [0..<9, 9..<18])
    #expect(VideoLayout.sheets(10) == [0..<9, 9..<10])
    #expect(VideoLayout.sheets(4) == [0..<4])
    #expect(VideoLayout.sheets(30) == [0..<9, 9..<18])
    #expect(wide.origin(0) == (0, 0) && wide.origin(4) == (640, 360) && wide.origin(8) == (1280, 720))
    for layout in [wide, tall] {
        let full = layout.size(tiles: 9)
        #expect(full.width <= 2000 && full.height <= 2000)
    }
}

@Test func videoClockShowsMinutesSecondsAndTenths() {
    #expect(VideoClock.label(0) == "0:00.0")
    #expect(VideoClock.label(42.56) == "0:42.5")
    #expect(VideoClock.label(65.3) == "1:05.3")
    #expect(VideoClock.label(3723.4) == "1:02:03.4")
    #expect(VideoClock.label(-1) == "0:00.0")
}

@Test func videoKindsComeFromTheFrameworksErrorCodes() {
    #expect(VideoKind.from(errorCode: -11828) == .unsupported_format)
    #expect(VideoKind.from(errorCode: -11831) == .protected)
    #expect(VideoKind.from(errorCode: -11835) == .protected)
    #expect(VideoKind.from(errorCode: -11829) == .damaged)
    #expect(VideoKind.from(errorCode: -11821) == .damaged)
}

@Test func videoReplyIsOneObjectWithOnlyWhatItsKindNeeds() throws {
    let refused = String(decoding: VideoReply.refused(.no_video).json(), as: UTF8.self)
    #expect(refused == "{\"kind\":\"no_video\"}\n")
    let ok = VideoReply.ok(duration: 12.00049, times: [0.3333333, 1.5], sheets: [Data([1, 2, 3])])
    let decoded = try JSONDecoder().decode(VideoReply.self, from: ok.json())
    #expect(decoded.kind == .ok && decoded.duration == 12 && decoded.times == [0.333, 1.5] && decoded.sheets == ["AQID"])
}
