import AVFoundation
import Darwin
import Foundation
import HelperCore
import ImageIO
import Testing

private final class VideoReadBundle {}

private struct VideoReadRun {
    let status: Int32
    let reply: VideoReply?
}

private func videoReadScratch() throws -> URL {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("video-test-" + UUID().uuidString)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
}

private func videoReadClip(_ url: URL, seconds: Int, fps: Int32 = 10, width: Int = 320, height: Int = 180) async throws {
    let writer = try AVAssetWriter(outputURL: url, fileType: url.pathExtension == "mp4" ? .mp4 : .mov)
    let input = AVAssetWriterInput(mediaType: .video, outputSettings: [
        AVVideoCodecKey: AVVideoCodecType.h264, AVVideoWidthKey: width, AVVideoHeightKey: height])
    input.expectsMediaDataInRealTime = false
    let adaptor = AVAssetWriterInputPixelBufferAdaptor(assetWriterInput: input, sourcePixelBufferAttributes: [
        kCVPixelBufferPixelFormatTypeKey as String: kCVPixelFormatType_32BGRA,
        kCVPixelBufferWidthKey as String: width, kCVPixelBufferHeightKey as String: height])
    writer.add(input)
    try #require(writer.startWriting())
    writer.startSession(atSourceTime: .zero)
    var frame = 0
    await withCheckedContinuation { written in
        input.requestMediaDataWhenReady(on: DispatchQueue(label: "video-test-writer")) {
            while input.isReadyForMoreMediaData && frame < seconds * Int(fps) {
                var buffer: CVPixelBuffer?
                CVPixelBufferPoolCreatePixelBuffer(nil, adaptor.pixelBufferPool!, &buffer)
                CVPixelBufferLockBaseAddress(buffer!, [])
                memset(CVPixelBufferGetBaseAddress(buffer!), Int32(frame % 256), CVPixelBufferGetDataSize(buffer!))
                CVPixelBufferUnlockBaseAddress(buffer!, [])
                adaptor.append(buffer!, withPresentationTime: CMTime(value: CMTimeValue(frame), timescale: fps))
                frame += 1
            }
            if frame == seconds * Int(fps) {
                input.markAsFinished()
                frame += 1
                written.resume()
            }
        }
    }
    try await videoReadFinish(writer)
}

private func videoReadSoundOnly(_ url: URL) async throws {
    let writer = try AVAssetWriter(outputURL: url, fileType: .mov)
    let input = AVAssetWriterInput(mediaType: .audio, outputSettings: [
        AVFormatIDKey: kAudioFormatMPEG4AAC, AVSampleRateKey: 44100, AVNumberOfChannelsKey: 1])
    input.expectsMediaDataInRealTime = false
    writer.add(input)
    try #require(writer.startWriting())
    writer.startSession(atSourceTime: .zero)
    var description = AudioStreamBasicDescription(mSampleRate: 44100, mFormatID: kAudioFormatLinearPCM,
        mFormatFlags: kLinearPCMFormatFlagIsSignedInteger | kLinearPCMFormatFlagIsPacked, mBytesPerPacket: 2,
        mFramesPerPacket: 1, mBytesPerFrame: 2, mChannelsPerFrame: 1, mBitsPerChannel: 16, mReserved: 0)
    var format: CMAudioFormatDescription?
    try #require(CMAudioFormatDescriptionCreate(allocator: nil, asbd: &description, layoutSize: 0, layout: nil,
        magicCookieSize: 0, magicCookie: nil, extensions: nil, formatDescriptionOut: &format) == noErr)
    let frames = 44100
    var block: CMBlockBuffer?
    try #require(CMBlockBufferCreateWithMemoryBlock(allocator: nil, memoryBlock: nil, blockLength: frames * 2,
        blockAllocator: nil, customBlockSource: nil, offsetToData: 0, dataLength: frames * 2, flags: 0,
        blockBufferOut: &block) == noErr)
    try #require(CMBlockBufferFillDataBytes(with: 0, blockBuffer: block!, offsetIntoDestination: 0, dataLength: frames * 2) == noErr)
    var sample: CMSampleBuffer?
    try #require(CMAudioSampleBufferCreateReadyWithPacketDescriptions(allocator: nil, dataBuffer: block!,
        formatDescription: format!, sampleCount: frames, presentationTimeStamp: .zero, packetDescriptions: nil,
        sampleBufferOut: &sample) == noErr)
    var sent = false
    await withCheckedContinuation { written in
        input.requestMediaDataWhenReady(on: DispatchQueue(label: "video-test-sound")) {
            if !sent && input.isReadyForMoreMediaData {
                sent = true
                input.append(sample!)
                input.markAsFinished()
                written.resume()
            }
        }
    }
    try await videoReadFinish(writer)
}

private func videoReadFinish(_ writer: AVAssetWriter) async throws {
    await writer.finishWriting()
    try #require(writer.status == .completed)
}

private func videoReadAbove(_ fd: Int32) throws -> Int32 {
    try #require(fd >= 0)
    let above = fcntl(fd, F_DUPFD_CLOEXEC, 10)
    close(fd)
    try #require(above >= 10)
    return above
}

private func videoReadRun(_ file: URL, _ arguments: [String]) throws -> VideoReadRun {
    let program = Bundle(for: VideoReadBundle.self).bundleURL.deletingLastPathComponent().appendingPathComponent("biv-video")
    let fd = try videoReadAbove(open(file.path, O_RDONLY))
    defer { close(fd) }
    var ends: [Int32] = [-1, -1]
    try #require(pipe(&ends) == 0)
    let out = try ends.map(videoReadAbove)
    var actions: posix_spawn_file_actions_t?
    posix_spawn_file_actions_init(&actions)
    defer { posix_spawn_file_actions_destroy(&actions) }
    posix_spawn_file_actions_adddup2(&actions, fd, 3)
    posix_spawn_file_actions_adddup2(&actions, out[1], 1)
    let argv = ([program.path] + arguments).map { strdup($0) } + [nil]
    defer { argv.forEach { free($0) } }
    var env: [UnsafeMutablePointer<CChar>?] = [nil]
    var pid: pid_t = 0
    try #require(posix_spawn(&pid, program.path, &actions, nil, argv, &env) == 0)
    close(out[1])
    let reader = FileHandle(fileDescriptor: out[0], closeOnDealloc: true)
    let finished = DispatchSemaphore(value: 0)
    var data = Data()
    DispatchQueue(label: "video-test-reader").async {
        data = reader.readDataToEndOfFile()
        finished.signal()
    }
    if finished.wait(timeout: .now() + 60) == .timedOut {
        kill(pid, SIGKILL)
        finished.wait()
    }
    var status: Int32 = 0
    waitpid(pid, &status, 0)
    let code = (status & 0x7f) == 0 ? (status >> 8) & 0xff : -1
    return VideoReadRun(status: code, reply: try? JSONDecoder().decode(VideoReply.self, from: data))
}

private func videoReadSheets(_ reply: VideoReply) -> [CGImage] {
    (reply.sheets ?? []).compactMap { Data(base64Encoded: $0) }.compactMap {
        CGImageSourceCreateWithData($0 as CFData, nil).flatMap { CGImageSourceCreateImageAtIndex($0, 0, nil) }
    }
}

@Test(.timeLimit(.minutes(1))) func videoReadLooksAtEighteenMomentsInOrderOnTwoSheets() async throws {
    let dir = try videoReadScratch()
    defer { try? FileManager.default.removeItem(at: dir) }
    let clip = dir.appendingPathComponent("long.mov")
    try await videoReadClip(clip, seconds: 12)
    let run = try videoReadRun(clip, ["--type", "mov", "--count", "18"])
    let reply = try #require(run.reply)
    #expect(run.status == 0 && reply.kind == .ok)
    let times = try #require(reply.times)
    #expect(times.count == 18)
    #expect(zip(times, times.dropFirst()).allSatisfy { $0 < $1 })
    #expect(times.allSatisfy { $0 >= 0 && $0 <= 12 })
    #expect(reply.duration == 12)
    let sheets = videoReadSheets(reply)
    #expect(sheets.count == 2 && reply.sheets?.count == 2)
    for (sheet, encoded) in zip(sheets, reply.sheets ?? []) {
        #expect(sheet.width <= 2000 && sheet.height <= 2000)
        #expect(Data(base64Encoded: encoded)!.count <= VideoLayout.sheetBytes)
    }
    #expect(sheets.first?.width == 1920 && sheets.first?.height == 1080)
}

@Test(.timeLimit(.minutes(1))) func videoReadTakesFewerMomentsOfAShortClipAndKeepsToARange() async throws {
    let dir = try videoReadScratch()
    defer { try? FileManager.default.removeItem(at: dir) }
    let short = dir.appendingPathComponent("short.mp4")
    try await videoReadClip(short, seconds: 2)
    let few = try #require(try videoReadRun(short, ["--type", "mp4", "--count", "18"]).reply)
    #expect(few.kind == .ok && few.times?.count == 4 && few.sheets?.count == 1)
    let long = dir.appendingPathComponent("range.mov")
    try await videoReadClip(long, seconds: 12)
    let range = try #require(try videoReadRun(long, ["--type", "mov", "--count", "18", "--start", "3", "--end", "6"]).reply)
    let times = try #require(range.times)
    #expect(range.kind == .ok && times.count == 6 && times.allSatisfy { $0 >= 3 && $0 < 6 })
    #expect(try videoReadRun(long, ["--type", "mov", "--count", "18", "--start", "30"]).reply?.kind == .outside_clip)
}

@Test(.timeLimit(.minutes(1))) func videoReadRefusesWhatItCannotRead() async throws {
    let dir = try videoReadScratch()
    defer { try? FileManager.default.removeItem(at: dir) }
    let text = dir.appendingPathComponent("text.mov")
    try Data("not a video\n".utf8).write(to: text)
    let damaged = try videoReadRun(text, ["--type", "mov", "--count", "18"])
    #expect(damaged.status == 0 && damaged.reply?.kind == .damaged)
    let sound = dir.appendingPathComponent("sound.mov")
    try await videoReadSoundOnly(sound)
    #expect(try videoReadRun(sound, ["--type", "mov", "--count", "18"]).reply?.kind == .no_video)
    let other = try videoReadRun(text, ["--type", "webm", "--count", "18"])
    #expect(other.status == 2 && other.reply == nil)
}
