import Foundation
import HelperCore
import Testing

@Test func activationBringsForwardOnlyAnAllowedTargetThatIsNotInFront() throws {
    let rules = DenyRules(hosts: [AppIdentity("example.term", 42)])
    let notes = AppIdentity("example.notes", 99), terminal = AppIdentity("example.term", 42)
    #expect(Activation.step(target: notes, front: notes, rules: rules) == .inFront)
    for front in [terminal, nil, AppIdentity("example.notes", 100)] {
        #expect(Activation.step(target: notes, front: front, rules: rules) == .bringForward)
    }
    for denied in [terminal, AppIdentity("com.googlecode.iterm2", 7), AppIdentity("example.notes", 42), AppIdentity("", 99)] {
        #expect(Activation.step(target: notes, front: denied, rules: rules) == .bringForward)
        #expect(Activation.step(target: denied, front: notes, rules: rules) == .leave)
    }
}

private enum ActivationCall: Equatable { case setFrontmost, activate, wait }

private func activationRun(arrivesAfter: Int?, language: Language = .en) -> ([ActivationCall], Error?) {
    var calls = [ActivationCall]()
    func record(_ call: ActivationCall) { calls.append(call) }
    do {
        try Activation.bringForward(inFront: { arrivesAfter.map { calls.count >= $0 } ?? false },
                                    setFrontmost: { record(.setFrontmost) }, activate: { record(.activate) },
                                    wait: { record(.wait) }, language: language)
        return (calls, nil)
    } catch {
        return (calls, error)
    }
}

@Test func bringingForwardTriesTheAttributeThenActivationThenRefusesItsOwnWay() throws {
    let arrived: [(Int, [ActivationCall])] = [
        (1, [.setFrontmost]),
        (2, [.setFrontmost, .activate]),
        (3, [.setFrontmost, .activate, .wait]),
    ]
    for (after, expected) in arrived {
        let (calls, error) = activationRun(arrivesAfter: after)
        #expect(calls == expected)
        #expect(error == nil)
    }
    for language in Language.allCases {
        let (calls, error) = activationRun(arrivesAfter: nil, language: language)
        #expect(calls == [.setFrontmost, .activate, .wait])
        #expect(error as? ActionRefused == ActionRefused(.not_in_front, language: language))
    }
}

@Test func theTerminalComesBackOnlyOverTheTargetItWasCoveredBy() {
    let rules = DenyRules(hosts: [AppIdentity("example.term.server", 42), AppIdentity("", 41)])
    let notes = AppIdentity("example.notes", 99)
    for terminal in [AppIdentity("example.term", 7), AppIdentity("example.term.server", 42), AppIdentity("example.other", 41)] {
        #expect(Activation.handBack(previous: terminal, target: notes, front: notes, rules: rules) == terminal)
        #expect(Activation.handBack(previous: terminal, target: notes, front: AppIdentity("example.mail", 5), rules: rules) == nil)
        #expect(Activation.handBack(previous: terminal, target: notes, front: nil, rules: rules) == nil)
    }
    for previous in [nil, AppIdentity("example.mail", 5), AppIdentity("example.ter", 6), notes] {
        #expect(Activation.handBack(previous: previous, target: notes, front: notes, rules: rules) == nil)
    }
}

@Test func everyRefusalTravelsWithItsKindAndThePersonsWords() throws {
    for kind in ActionRefused.Kind.allCases {
        for language in Language.allCases {
            let error = Wire.failure(ActionRefused(kind, language: language))
            #expect(error["code"] as? Int == -32001)
            let data = try #require(error["data"] as? Wire.Object)
            #expect(data["kind"] as? String == "refused")
            #expect(data["refused"] as? String == kind.rawValue)
            #expect(data["message"] as? String == ActionRefused(kind, language: language).line)
            #expect(error["message"] as? String == ActionRefused(kind, language: .en).line)
            _ = try Wire.decode(Wire.encode(["id": "1", "error": error]))
        }
    }
    #expect(Set(ActionRefused.Kind.allCases.map(\.rawValue)) == ["secure_input", "not_in_front"])
    try SecureInput.check(enabled: false, language: .en)
    #expect(throws: ActionRefused(.secure_input, language: .ko)) { try SecureInput.check(enabled: true, language: .ko) }
    let plain = Wire.failure(Failure("Target process changed")) as NSDictionary
    #expect(plain == ["code": -32001, "message": "Target process changed"] as NSDictionary)
}

@Test func anActingCallThatRanOutOfTimeIsAFailureOfUnknownOutcome() throws {
    #expect(ActingCall.outcome(0) == .done)
    #expect(ActingCall.outcome(-25204) == .unknown)
    for status: Int32 in [-25200, -25205, -25206] {
        #expect(ActingCall.outcome(status) == .failed(status))
    }
    try ActingCall.check(0)
    var messages = Set<String>()
    for status: Int32 in [-25204, -25200] {
        do {
            try ActingCall.check(status)
            Issue.record("Status \(status) passed")
        } catch {
            #expect(!(error is ActionRefused))
            let reply = Wire.failure(error)
            #expect(reply["code"] as? Int == -32001)
            #expect(reply["data"] == nil)
            messages.insert(try #require(reply["message"] as? String))
        }
    }
    #expect(messages.count == 2)
}

private func activationFrame(_ json: String) throws -> Wire.Object {
    try Wire.decode(Data((json + "\n").utf8))
}

@Test func whatEachRequestBecomesIsDecidedWhole() throws {
    let package = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent()
    let fixture = package.appendingPathComponent("../../core/internal/desktop/testdata/contract/drag.jsonl")
    let lines = try Data(contentsOf: fixture).split(separator: 10).map { Data($0) + [10] }
    let unknown = try activationFrame(#"{"jsonrpc":"2.0","id":"9","method":"window/fly","params":{}}"#)
    for request in [try Wire.decode(lines[0]), try Wire.decode(lines[2]), unknown] {
        guard case .reject(let error) = Wire.request(request) else { Issue.record("Served \(request)"); continue }
        #expect(error["code"] as? Int == -32601)
        _ = try Wire.decode(Wire.encode(["id": try #require(request["id"]), "error": error]))
    }
    for bad in [#"{"jsonrpc":"2.0","id":"3","method":"window/act","params":{"app":"","action":"press"}}"#,
                #"{"jsonrpc":"2.0","id":"4","method":"window/observe","params":{}}"#,
                #"{"jsonrpc":"2.0","id":"5","method":"task/begin","params":{"x":1}}"#] {
        guard case .reject(let error) = Wire.request(try activationFrame(bad)) else { Issue.record("Served \(bad)"); continue }
        #expect(error["code"] as? Int == -32602)
    }
    let served = [#"{"jsonrpc":"2.0","id":"1","method":"task/begin"}"#,
                  #"{"jsonrpc":"2.0","id":"2","method":"apps/list","params":{}}"#,
                  #"{"jsonrpc":"2.0","id":"3","method":"window/observe","params":{"app":"example.notes"}}"#,
                  #"{"jsonrpc":"2.0","id":"4","method":"window/act","params":{"app":"example.notes","action":"press","ref":"b1"}}"#,
                  #"{"jsonrpc":"2.0","id":"5","method":"permissions/open","params":{"pane":"accessibility"}}"#]
    var methods = [String]()
    for json in served {
        guard case .run(let operation) = Wire.request(try activationFrame(json)) else { Issue.record("Refused \(json)"); continue }
        switch operation {
        case .beginTask: methods.append("task/begin")
        case .list: methods.append("apps/list")
        case .observe("example.notes"): methods.append("window/observe")
        case .act(let action) where action.ref == "b1": methods.append("window/act")
        case .open(.accessibility): methods.append("permissions/open")
        default: Issue.record("Wrong operation for \(json)")
        }
    }
    #expect(methods == ["task/begin", "apps/list", "window/observe", "window/act", "permissions/open"])
}
