import Foundation

public enum Activation {
    public static let wait: TimeInterval = 2

    public enum Step: Equatable { case inFront, bringForward, leave }

    public static func step(target: AppIdentity, front: AppIdentity?, rules: DenyRules) -> Step {
        if rules.denies(target) { return .leave }
        return front == target ? .inFront : .bringForward
    }

    public static func bringForward(inFront: () -> Bool, setFrontmost: () -> Void, activate: () -> Void,
                                    wait: () -> Void, language: Language) throws {
        setFrontmost()
        if inFront() { return }
        activate()
        if inFront() { return }
        wait()
        if !inFront() { throw ActionRefused(.not_in_front, language: language) }
    }

    public static func handBack(previous: AppIdentity?, target: AppIdentity, front: AppIdentity?,
                                rules: DenyRules) -> AppIdentity? {
        guard let previous, previous != target, front == target, rules.isHost(previous) else { return nil }
        return previous
    }
}

public enum ActingCall {
    public static let timeout: Float = 5
    static let cannotComplete: Int32 = -25204

    public enum Outcome: Equatable { case done, unknown, failed(Int32) }

    public static func outcome(_ status: Int32) -> Outcome {
        switch status {
        case 0: return .done
        case cannotComplete: return .unknown
        default: return .failed(status)
        }
    }

    public static func check(_ status: Int32) throws {
        switch outcome(status) {
        case .done: return
        case .unknown:
            throw Failure("The action was sent, but whether it took effect is unknown. Do not repeat it before "
                + "observing the window again.")
        case .failed(let status): throw Failure("Accessibility action failed (\(status))")
        }
    }
}

public struct ActionRefused: Error, Equatable, CustomStringConvertible {
    public enum Kind: String, CaseIterable { case secure_input, not_in_front }
    public let kind: Kind
    public let language: Language

    public init(_ kind: Kind, language: Language) { self.kind = kind; self.language = language }

    public var description: String { words.text(.en) }
    public var line: String { words.text(language) }
    private var words: Word {
        switch kind {
        case .secure_input: return .secureInput
        case .not_in_front: return .notInFront
        }
    }
}

public enum SecureInput {
    public static func check(enabled: Bool, language: Language) throws {
        if enabled { throw ActionRefused(.secure_input, language: language) }
    }
}
