import HelperCore
import Testing

@Test func userInputOnlyIntervenesDuringActions() {
    let phases: [DesktopRequest?] = [nil, .observe, .resolve, .act]
    for phase in phases {
        #expect(ControlInput.escapeDown.signal(during: phase) == .stopped)
        for input: ControlInput in [.keyDown, .buttonDown] {
            #expect(input.signal(during: phase) == (phase == .act ? .intervened : nil))
        }
        for input: ControlInput in [.keyUp, .modifierChange, .pointerMotion, .scroll, .other] {
            #expect(input.signal(during: phase) == nil)
        }
    }
}

@Test func taskKeepsOneMonitorBetweenRequests() throws {
    let scope = ControlScope(), latch = StopLatch()
    var changes: [String] = []
    try scope.begin(.task, latch: latch) { changes.append("install") }
    try scope.begin(.task, latch: latch) { changes.append("install") }
    for kind: DesktopRequest in [.observe, .resolve, .act] {
        try scope.begin(.request(kind), latch: latch) { changes.append("install") }
        #expect(scope.classify(.keyDown) == (kind == .act ? .intervened : nil))
        scope.end(.request(kind)) { changes.append("remove") }
        #expect(scope.classify(.escapeDown) == .stopped)
        #expect(scope.classify(.buttonDown) == nil)
    }
    #expect(changes == ["install"])
    scope.end(.task) { changes.append("remove") }
    scope.end(.task) { changes.append("remove") }
    #expect(changes == ["install", "remove"])
    #expect(scope.classify(.escapeDown) == nil)
}

@Test func legacyRequestsMonitorOnlyTheirOwnLifetime() throws {
    let scope = ControlScope(), latch = StopLatch()
    var changes: [String] = []
    for kind: DesktopRequest in [.observe, .resolve, .act] {
        try scope.begin(.request(kind), latch: latch) { changes.append("install") }
        #expect(scope.classify(.escapeDown) == .stopped)
        scope.end(.request(kind)) { changes.append("remove") }
        #expect(scope.classify(.escapeDown) == nil)
    }
    #expect(changes == ["install", "remove", "install", "remove", "install", "remove"])
}

@Test func taskBoundariesCannotRearmAStoppedConnection() throws {
    let scope = ControlScope(), latch = StopLatch()
    try scope.begin(.task, latch: latch) {}
    latch.stop()
    #expect(throws: Failure.self) { try scope.begin(.task, latch: latch) {} }
    scope.end(.task) {}
    for use: ControlScope.Use in [.task, .request(.act)] {
        #expect(throws: Failure.self) { try scope.begin(use, latch: latch) { Issue.record("Rearmed after stop") } }
    }
    #expect(scope.classify(.escapeDown) == nil)
}

@Test func failedInstallDoesNotLeaveTaskActive() {
    let scope = ControlScope()
    #expect(throws: Failure.self) { try scope.begin(.task, latch: StopLatch()) { throw Failure("Unavailable") } }
    #expect(scope.classify(.escapeDown) == nil)
    scope.end(.task) { Issue.record("Removed a monitor that never installed") }
}

@Test func taskBoundaryRequestsDecodeWithoutChangingTheSharedFixture() throws {
    for method in ["task/begin", "task/end"] {
        for params: Wire.Object? in [nil, [:]] {
            var request: Wire.Object = ["id": "t", "method": method]
            request["params"] = params
            let operation = try Wire.operation(Wire.decode(Wire.encode(request)))
            switch (method, operation) {
            case ("task/begin", .beginTask), ("task/end", .endTask): break
            default: Issue.record("Wrong operation for \(method)")
            }
        }
        #expect(throws: Failure.self) {
            try Wire.operation(["id": "t", "method": method, "params": ["reset": true]])
        }
    }
}
