import Foundation

public struct Drag: Codable, Equatable {
    public let app: String
    public let x, y, to_x, to_y: Int
    public init(app: String, x: Int, y: Int, toX: Int, toY: Int) {
        self.app = app; self.x = x; self.y = y; to_x = toX; to_y = toY
    }
}

public struct PlanPoint: Equatable {
    public let x, y: Double
    public init(x: Double, y: Double) { self.x = x; self.y = y }
}

public enum PointerStep: Equatable { case down(PlanPoint), move(PlanPoint), up(PlanPoint) }

public enum PointerPlan {
    public static func click(at point: PlanPoint) -> [PointerStep] { [.down(point), .up(point)] }

    public static func drag(from: PlanPoint, to: PlanPoint) -> [PointerStep] {
        let moves = min(24, max(8, Int((hypot(to.x - from.x, to.y - from.y) / 24).rounded(.up))))
        let path = (1...moves).map { i -> PointerStep in
            guard i < moves else { return .move(to) }
            let part = Double(i) / Double(moves)
            return .move(PlanPoint(x: from.x + (to.x - from.x) * part, y: from.y + (to.y - from.y) * part))
        }
        return [.down(from)] + path + [.up(to)]
    }
}

public final class HeldButton: @unchecked Sendable {
    public static let shared = HeldButton()
    private let lock = NSLock()
    private var held: PlanPoint?
    private var letGo: ((PlanPoint) -> Void)?
    private var sealed = false

    public init() {}

    public func post(_ step: PointerStep, release: @escaping (PlanPoint) -> Void,
                     send: (_ posting: Posting) throws -> Void) throws {
        lock.lock(); defer { lock.unlock() }
        guard !sealed else { throw Failure("Stopped by you. Start a new task to resume.") }
        try send(Posting(button: self, step: step, release: release))
    }

    public struct Posting {
        fileprivate let button: HeldButton, step: PointerStep, release: (PlanPoint) -> Void
        public func callAsFunction() { button.record(step, release) }
    }

    private func record(_ step: PointerStep, _ release: @escaping (PlanPoint) -> Void) {
        switch step {
        case .down(let point), .move(let point): held = point; letGo = release
        case .up: held = nil; letGo = nil
        }
    }

    public func release(seal: Bool = false) {
        lock.lock(); defer { lock.unlock() }
        if let held, let letGo { letGo(held) }
        held = nil; letGo = nil
        if seal { sealed = true }
    }

    public static func releaseOnExit(signals: [Int32] = [SIGTERM, SIGHUP, SIGINT]) -> [DispatchSourceSignal] {
        atexit { HeldButton.shared.release(seal: true) }
        return signals.map { number in
            signal(number, SIG_IGN)
            let source = DispatchSource.makeSignalSource(signal: number, queue: .global())
            source.setEventHandler { exit(0) }
            source.resume()
            return source
        }
    }
}

public enum PointerRun {
    public static func perform(_ steps: [PointerStep], on button: HeldButton, pause: () -> Void,
                               release: @escaping (PlanPoint) -> Void,
                               send: (_ index: Int, _ posting: HeldButton.Posting) throws -> Void) throws {
        defer { button.release() }
        for (index, step) in steps.enumerated() {
            if index > 0 { pause() }
            try button.post(step, release: release) { posting in try send(index, posting) }
        }
    }
}
