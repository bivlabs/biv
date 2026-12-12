import AppKit
import ApplicationServices
import HelperCore

final class Session {
    let peer: LocalPeer
    let desktop: Desktop
    let presence: Presence
    let changes: WindowChanges
    private let hosts: [HostApp]
    private let trustedAtStart: Bool
    private var leaving = false
    private let events = DispatchQueue(label: "biv-computer.notifications")

    @MainActor init(_ peer: LocalPeer, placement: Placement, language: Language, trustedAtStart: Bool) {
        self.peer = peer
        hosts = placement.hosts
        self.trustedAtStart = trustedAtStart
        let latch = StopLatch()
        desktop = Desktop(DenyRules(hosts: placement.ancestors), latch, language)
        changes = WindowChanges { [events] change in
            events.async { Self.notify(peer, change.rawValue, [:]) }
        }
        presence = Presence(latch: latch, language: language) { [events] method in
            events.async { Self.notify(peer, method, [:]) }
        }
    }

    static func notify(_ peer: LocalPeer, _ method: String, _ params: Wire.Object) {
        do { try peer.send(Wire.encode(["method": method, "params": params])) }
        catch { exit(1) }
    }

    @MainActor func monitorPermissions(_ initial: Permissions) {
        changes.start()
        var previous = initial
        let timer = Timer(timeInterval: 1, repeats: true) { [events, peer] _ in
            let now = permissions()
            guard now != previous else { return }
            previous = now
            events.async {
                do { Self.notify(peer, "permissions_changed", try Wire.object(now)) }
                catch { exit(1) }
            }
        }
        RunLoop.main.add(timer, forMode: .common)
    }

    func run() async throws {
        let initial = permissions()
        try peer.send(Wire.hello(peer.token, initial, hosts: hosts))
        try Wire.acknowledge(Wire.decode(peer.readLine()))
        await monitorPermissions(initial)
        let stream = AsyncStream<Data>(bufferingPolicy: .bufferingOldest(16)) { continuation in
            DispatchQueue(label: "biv-computer.reader").async { [peer] in
                do {
                    while true {
                        let line = try peer.readLine()
                        if line.isEmpty { exit(0) }
                        guard case .enqueued = continuation.yield(line) else { exit(1) }
                    }
                } catch { exit(1) }
            }
        }
        for await line in stream {
            let frame = try Wire.decode(line)
            guard let id = frame["id"] as? String, frame["method"] is String
            else { throw Failure("Expected engine request") }
            let reply: Data
            let op: HelperOperation
            switch Wire.request(frame) {
            case .run(let operation): op = operation
            case .reject(let error):
                try peer.send(Wire.encode(["id": id, "error": error]))
                continue
            }
            do {
                reply = try await Wire.encode(["id": id, "result": execute(op)])
            } catch {
                reply = try Wire.encode(["id": id, "error": Wire.failure(error)])
            }
            try peer.send(reply)
            if leaving { exit(3) }
        }
    }

    private func begin(_ use: ControlScope.Use) async throws {
        do {
            try await presence.begin(use)
        } catch {
            if await presence.tapFailed,
               StopKey.afterFailure(trustedAtStart: trustedAtStart, trustedNow: AXIsProcessTrusted()) == .leave {
                leaving = true
            }
            throw error
        }
    }

    private func execute(_ op: HelperOperation) async throws -> Wire.Object {
        switch op {
        case .beginTask:
            try await begin(.task)
            return [:]
        case .endTask:
            await presence.end(.task)
            return [:]
        case .list:
            return await MainActor.run {
                let apps = NSWorkspace.shared.runningApplications.compactMap { app -> [String: String]? in
                    guard app.activationPolicy == .regular, let id = app.bundleIdentifier else { return nil }
                    return ["bundle_id": id, "name": app.localizedName ?? id]
                }
                return ["apps": apps.sorted { $0["bundle_id"]! < $1["bundle_id"]! }]
            }
        case .open(let pane): try await openPermission(pane); return [:]
        case .unknown: throw Failure("Unknown helper method")
        case .observe(let app):
            await changes.watch(app)
            return try await during(.observe) { try await self.desktop.observe(app, peer: self.peer) }
        case .resolve(let action):
            return try await during(.resolve) { try self.desktop.resolve(action) }
        case .act(let action):
            return try await during(.act) { try self.desktop.apply(action) }
        case .resolveDrag(let drag):
            return try await during(.resolve) { try self.desktop.resolveDrag(drag) }
        case .drag(let drag):
            return try await during(.act) { try self.desktop.drag(drag) }
        }
    }

    private func during(_ request: DesktopRequest, _ work: () async throws -> Wire.Object) async throws -> Wire.Object {
        try await StopFirst.run(begin: { try await self.begin(.request(request)) },
                                end: { await self.presence.end(.request(request)) }, work: work)
    }
}
