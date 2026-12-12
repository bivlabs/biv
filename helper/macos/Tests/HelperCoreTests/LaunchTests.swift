import Darwin
import Foundation
import HelperCore
import Testing

@Test func launchTakesTheProfileAndAnOptionalLanguage() throws {
    #expect(try Launch.parse(["--data-dir", "/p", "--token-file", "/p/helper/token"])
        == .serve(dataDir: "/p", tokenFile: "/p/helper/token", language: nil))
    #expect(try Launch.parse(["--token-file", "/p/helper/token", "--data-dir", "/p", "--language", "ko"])
        == .serve(dataDir: "/p", tokenFile: "/p/helper/token", language: .ko))
    #expect(try Launch.parse(["--placement"]) == .placement)
    let bad: [[String]] = [
        [], ["--placement", "--data-dir", "/p"], ["--data-dir", "p", "--token-file", "p/helper/token"],
        ["--data-dir", "/p", "--token-file", "/q/helper/token"],
        ["--data-dir", "/p", "--token-file", "/p/helper/token", "--language", "fr"],
        ["--data-dir", "/p", "--token-file", "/p/helper/token", "--engine-pid", "42"],
        ["--data-dir", "/p", "--data-dir", "/p", "--token-file", "/p/helper/token"],
    ]
    for arguments in bad {
        #expect(throws: Failure.self) { try Launch.parse(arguments) }
    }
}

@Test func parentPipeEndCallsTheExit() throws {
    var ends: [Int32] = [-1, -1]
    try #require(pipe(&ends) == 0)
    defer { close(ends[0]) }
    try ParentLink.check(ends[0])
    let ended = DispatchSemaphore(value: 0)
    let source = ParentLink.watch(ends[0], queue: DispatchQueue(label: "launch-test-parent")) { ended.signal() }
    defer { source.cancel() }
    #expect(ended.wait(timeout: .now()) == .timedOut)
    close(ends[1])
    #expect(ended.wait(timeout: .now() + 5) == .success)
}

private func launchScratch() throws -> URL {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent("launch-test-" + UUID().uuidString)
    try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
    return dir
}

@Test func parentLinkRefusesAnythingButAPipe() throws {
    let dir = try launchScratch()
    defer { try? FileManager.default.removeItem(at: dir) }
    let file = dir.appendingPathComponent("plain")
    #expect(FileManager.default.createFile(atPath: file.path, contents: Data()))
    let fd = open(file.path, O_RDONLY)
    defer { close(fd) }
    #expect(throws: Failure.self) { try ParentLink.check(fd) }
    #expect(throws: Failure.self) { try ParentLink.check(-1) }
}

@Test func peerMustBeTheEngineBesideThisProgram() throws {
    let dir = try launchScratch()
    defer { try? FileManager.default.removeItem(at: dir) }
    let fm = FileManager.default
    for folder in ["bin", "other"] {
        try fm.createDirectory(at: dir.appendingPathComponent(folder), withIntermediateDirectories: true)
    }
    for file in ["bin/biv-computer", "bin/biv-core", "other/biv-core"] {
        #expect(fm.createFile(atPath: dir.appendingPathComponent(file).path, contents: Data()))
    }
    try fm.createSymbolicLink(at: dir.appendingPathComponent("link"), withDestinationURL: dir.appendingPathComponent("bin"))
    let path = { (name: String) in dir.appendingPathComponent(name).path }
    #expect(PeerPath.matches(peer: path("bin/biv-core"), executable: path("bin/biv-computer")))
    #expect(PeerPath.matches(peer: path("bin/biv-core"), executable: path("link/biv-computer")))
    #expect(!PeerPath.matches(peer: path("other/biv-core"), executable: path("bin/biv-computer")))
    #expect(!PeerPath.matches(peer: path("bin/biv-computer"), executable: path("bin/biv-computer")))
    try fm.removeItem(atPath: path("bin/biv-core"))
    #expect(!PeerPath.matches(peer: path("other/biv-core"), executable: path("bin/biv-computer")))
}

@Test func launchSaysWhetherABivCoreSitsBesideTheProgram() throws {
    let dir = try launchScratch()
    defer { try? FileManager.default.removeItem(at: dir) }
    let fm = FileManager.default
    for folder in ["bin", "empty", "folder/biv-core"] {
        try fm.createDirectory(at: dir.appendingPathComponent(folder), withIntermediateDirectories: true)
    }
    for file in ["bin/biv-computer", "bin/biv-core", "empty/biv-computer", "folder/biv-computer"] {
        #expect(fm.createFile(atPath: dir.appendingPathComponent(file).path, contents: Data()))
    }
    try fm.createSymbolicLink(at: dir.appendingPathComponent("link"), withDestinationURL: dir.appendingPathComponent("bin"))
    let path = { (name: String) in dir.appendingPathComponent(name).path }
    #expect(PeerPath.coreBeside(executable: path("bin/biv-computer")))
    #expect(PeerPath.coreBeside(executable: path("link/biv-computer")))
    #expect(!PeerPath.coreBeside(executable: path("empty/biv-computer")))
    #expect(!PeerPath.coreBeside(executable: path("folder/biv-computer")))
    #expect(!PeerPath.coreBeside(executable: path("missing/biv-computer")))
}

@Test func aBivCoreThatIsNotBesideTheProgramExitsWithItsOwnCode() {
    #expect(ExitCode.failure(PeerMismatch("Socket peer is not the Biv Core beside this program")) == 4)
    #expect(ExitCode.failure(Failure("Engine socket is unavailable")) == 1)
    #expect(ExitCode.failure(CocoaError(.fileNoSuchFile)) == 1)
    #expect(!ExitCode.reason(PeerMismatch("x")).isEmpty)
}
