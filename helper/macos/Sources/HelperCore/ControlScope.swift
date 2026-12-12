public enum DesktopRequest { case observe, resolve, act }
public enum ControlInput {
    case escapeDown, keyDown, buttonDown, keyUp, modifierChange, pointerMotion, scroll, other

    public func signal(during request: DesktopRequest?) -> ControlSignal? {
        switch self {
        case .escapeDown: return .stopped
        case .keyDown, .buttonDown: return request == .act ? .intervened : nil
        case .keyUp, .modifierChange, .pointerMotion, .scroll, .other: return nil
        }
    }
}
public enum ControlSignal: String { case stopped, intervened }

public final class ControlScope {
    public enum Use { case task, request(DesktopRequest) }
    private var task = false
    private var request: DesktopRequest?
    private var active: Bool { task || request != nil }

    public init() {}

    public func begin(_ use: Use, latch: StopLatch, install: () throws -> Void) throws {
        try latch.whileRunning {}
        if !active { try install() }
        switch use {
        case .task: task = true
        case .request(let kind): request = kind
        }
    }

    public func end(_ use: Use, remove: () -> Void) {
        let wasActive = active
        switch use {
        case .task: task = false
        case .request: request = nil
        }
        if wasActive && !active { remove() }
    }

    public func classify(_ input: ControlInput) -> ControlSignal? {
        active ? input.signal(during: request) : nil
    }
}

public enum StopFirst {
    public static func run<T>(begin: () async throws -> Void, end: () async -> Void,
                              work: () async throws -> T) async throws -> T {
        try await begin()
        do {
            let result = try await work()
            await end()
            return result
        } catch {
            await end()
            throw error
        }
    }
}

public enum StopKey {
    public enum AfterFailure: Equatable { case report, leave }

    public static func atStart(trusted: Bool, tapWorks: () -> Bool) -> Refusal? {
        trusted && !tapWorks() ? .stop_key : nil
    }

    public static func afterFailure(trustedAtStart: Bool, trustedNow: Bool) -> AfterFailure {
        !trustedAtStart && trustedNow ? .leave : .report
    }
}
