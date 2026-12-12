import AppKit
import ApplicationServices
import HelperCore

func leave(_ code: Int32, _ error: Error) -> Never {
    FileHandle.standardError.write(Data((ExitCode.reason(error) + "\n").utf8))
    exit(code)
}

final class Delegate: NSObject, NSApplicationDelegate {
    let peer: LocalPeer, placement: Placement, language: Language, trustedAtStart: Bool

    init(peer: LocalPeer, placement: Placement, language: Language, trustedAtStart: Bool) {
        self.peer = peer; self.placement = placement; self.language = language; self.trustedAtStart = trustedAtStart
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        Task { @MainActor in
            do {
                let session = Session(peer, placement: placement, language: language, trustedAtStart: trustedAtStart)
                try await session.run()
                exit(0)
            } catch {
                leave(1, error)
            }
        }
    }
}

umask(0o077)
let exitRelease = HeldButton.releaseOnExit()
let launch: Launch
do { launch = try Launch.parse(Array(CommandLine.arguments.dropFirst())) } catch { leave(2, error) }
let environment = ProcessInfo.processInfo.environment

switch launch {
case .placement:
    do {
        let placement = Placement.decide(environment: environment, ancestry: try ownAncestry(), responsible: responsibleProcess())
        let beside = executablePath(getpid()).map(PeerPath.coreBeside(executable:)) ?? false
        FileHandle.standardOutput.write(try placement.report(coreBeside: beside))
        exit(0)
    } catch { leave(1, error) }

case .serve(let dataDir, _, let argument):
    do { try ParentLink.check(ParentLink.descriptor) } catch { leave(2, error) }
    let parent = ParentLink.watch(ParentLink.descriptor, queue: DispatchQueue(label: "biv-computer.parent")) { exit(0) }
    AXUIElementSetMessagingTimeout(AXUIElementCreateSystemWide(), 0.5)
    do {
        guard executablePath(getpid()).map(PeerPath.coreBeside(executable:)) == true
        else { throw PeerMismatch("No Biv Core is installed beside this program") }
        let placement = Placement.decide(environment: environment, ancestry: try ownAncestry(), responsible: responsibleProcess())
        let peer = try LocalPeer(dataDir: dataDir)
        let trusted = AXIsProcessTrusted()
        if let refusal = placement.refusal ?? StopKey.atStart(trusted: trusted, tapWorks: Presence.probeTap) {
            try peer.send(Wire.hello(peer.token, permissions(), refused: refusal))
            try peer.acknowledged()
            exit(0)
        }
        let language = Language.choose(argument: argument, preferred: Locale.preferredLanguages)
        let delegate = Delegate(peer: peer, placement: placement, language: language, trustedAtStart: trusted)
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.delegate = delegate
        withExtendedLifetime((parent, delegate)) { app.run() }
    } catch { leave(ExitCode.failure(error), error) }
}
