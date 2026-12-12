import HelperCore
import Testing

@Test func nothingRunsBeforeTheStopIsInPlace() async {
    let scope = ControlScope(), latch = StopLatch()
    var steps: [String] = []
    await #expect(throws: Failure.self) {
        try await StopFirst.run(begin: { try scope.begin(.request(.act), latch: latch) { throw Failure("No tap") } },
                                end: { steps.append("end") }, work: { steps.append("work") })
    }
    #expect(steps.isEmpty)
    #expect(scope.classify(.escapeDown) == nil)
}

@Test func aStoppedConnectionRunsNoMoreWork() async {
    let scope = ControlScope(), latch = StopLatch()
    latch.stop()
    var steps: [String] = []
    await #expect(throws: Failure.self) {
        try await StopFirst.run(begin: { try scope.begin(.request(.observe), latch: latch) { steps.append("install") } },
                                end: { steps.append("end") }, work: { steps.append("work") })
    }
    #expect(steps.isEmpty)
}

@Test func workEndsWhatBeganEvenWhenItFails() async throws {
    var steps: [String] = []
    let value = try await StopFirst.run(begin: { steps.append("begin") }, end: { steps.append("end") },
                                        work: { steps.append("work"); return 7 })
    #expect(value == 7)
    #expect(steps == ["begin", "work", "end"])
    steps = []
    await #expect(throws: Failure.self) {
        try await StopFirst.run(begin: { steps.append("begin") }, end: { steps.append("end") },
                                work: { steps.append("work"); throw Failure("Failed") })
    }
    #expect(steps == ["begin", "work", "end"])
}

@Test func startUpTapTestIsTheOnlyJudgeOnceTrusted() {
    var probes = 0
    #expect(StopKey.atStart(trusted: false) { probes += 1; return false } == nil)
    #expect(probes == 0)
    #expect(StopKey.atStart(trusted: true) { probes += 1; return true } == nil)
    #expect(StopKey.atStart(trusted: true) { probes += 1; return false } == .stop_key)
    #expect(probes == 2)
}

@Test func atMostOneRestartAfterAGrant() {
    #expect(StopKey.afterFailure(trustedAtStart: false, trustedNow: true) == .leave)
    #expect(StopKey.afterFailure(trustedAtStart: false, trustedNow: false) == .report)
    for now in [false, true] {
        #expect(StopKey.afterFailure(trustedAtStart: true, trustedNow: now) == .report)
    }
}
