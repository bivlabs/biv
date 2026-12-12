import Foundation
import HelperCore
import Testing

private func pointerRun(_ steps: [PointerStep], latch: StopLatch = StopLatch(), stopAfter: Int? = nil,
                        failAt: Int? = nil) -> (log: [PointerStep], threw: Bool) {
    var log: [PointerStep] = []
    do {
        try PointerRun.perform(steps, on: HeldButton(), pause: {}, release: { log.append(.up($0)) }, send: { index, posting in
            if index == failAt { throw Failure("The target is protected or is no longer in front") }
            try latch.whileRunning { posting(); log.append(steps[index]) }
            if index == stopAfter { latch.stop() }
        })
    } catch {
        return (log, true)
    }
    return (log, false)
}

private func pointAt(_ step: PointerStep) -> PlanPoint {
    switch step { case .down(let p), .move(let p), .up(let p): p }
}

@Test func pointerDragPlanPressesMovesAndLetsGo() {
    let from = PlanPoint(x: 10, y: 20), to = PlanPoint(x: 410, y: 20)
    let steps = PointerPlan.drag(from: from, to: to)
    #expect(steps.first == .down(from) && steps.last == .up(to))
    let moves = Array(steps.dropFirst().dropLast())
    #expect((8...24).contains(moves.count) && moves.last == .move(to))
    var previous = from.x
    for step in moves {
        guard case .move(let p) = step else { Issue.record("not a move: \(step)"); continue }
        #expect(p.y == 20 && p.x > previous)
        previous = p.x
    }
    #expect(PointerPlan.drag(from: from, to: PlanPoint(x: 11, y: 20)).count == 10)
    #expect(PointerPlan.drag(from: from, to: PlanPoint(x: 5000, y: 20)).count == 26)
    #expect(PointerPlan.click(at: from) == [.down(from), .up(from)])
}

@Test func pointerStopMidDragEndsInOneUp() {
    let steps = PointerPlan.drag(from: PlanPoint(x: 0, y: 0), to: PlanPoint(x: 300, y: 0))
    let run = pointerRun(steps, stopAfter: 2)
    #expect(run.threw && run.log == Array(steps[0...2]) + [.up(pointAt(steps[2]))])
}

@Test func pointerStopBetweenClickDownAndUpEndsInOneUp() {
    let point = PlanPoint(x: 7, y: 9)
    let run = pointerRun(PointerPlan.click(at: point), stopAfter: 0)
    #expect(run.threw && run.log == [.down(point), .up(point)])
}

@Test func pointerStopBeforePostsNothing() {
    let latch = StopLatch()
    latch.stop()
    let run = pointerRun(PointerPlan.drag(from: PlanPoint(x: 0, y: 0), to: PlanPoint(x: 90, y: 0)), latch: latch)
    #expect(run.threw && run.log.isEmpty)
}

@Test func pointerStopJustAfterTheUpAddsNothing() {
    let steps = PointerPlan.drag(from: PlanPoint(x: 0, y: 0), to: PlanPoint(x: 90, y: 0))
    let run = pointerRun(steps, stopAfter: steps.count - 1)
    #expect(!run.threw && run.log == steps)
}

@Test func pointerFailedCheckMidDragStillLetsGo() {
    let steps = PointerPlan.drag(from: PlanPoint(x: 0, y: 0), to: PlanPoint(x: 90, y: 0))
    let run = pointerRun(steps, failAt: 3)
    #expect(run.threw && run.log == Array(steps[0...2]) + [.up(pointAt(steps[2]))])
}

@Test func pointerExitReleaseIsOnceAndSeals() throws {
    let button = HeldButton(), point = PlanPoint(x: 4, y: 5)
    var log: [PointerStep] = []
    try button.post(.down(point), release: { log.append(.up($0)) }) { posting in posting(); log.append(.down(point)) }
    button.release(seal: true)
    button.release(seal: true)
    #expect(throws: (any Error).self) {
        try button.post(.move(point), release: { log.append(.up($0)) }) { posting in posting(); log.append(.move(point)) }
    }
    #expect(log == [.down(point), .up(point)])
}

@Test func pointerDragTranscript() throws {
    let package = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent()
    let fixture = package.appendingPathComponent("../../core/internal/desktop/testdata/contract/drag.jsonl")
    let lines = try Data(contentsOf: fixture).split(separator: 10).map { Data($0) + [10] }
    #expect(lines.count == 4)
    let want = Drag(app: "example.notes", x: 3, y: 4, toX: 40, toY: 50)
    func row(_ title: String, _ id: String) -> Wire.Object {
        Target(app: want.app, role: "row", subrole: "", title: title, description: "", identifier: id).fields()
    }
    for (index, line) in [0, 2].map({ lines[$0] }).enumerated() {
        let request = try Wire.decode(line), result: Wire.Object
        switch try Wire.operation(request) {
        case .resolveDrag(let d) where index == 0:
            #expect(d == want)
            result = ["from": row("Draft", "draft"), "to": row("Archive", "archive")]
        case .drag(let d) where index == 1:
            #expect(d == want)
            result = ["applied": true]
        default: throw Failure("Unexpected method in the drag transcript")
        }
        let sent = try Wire.decode(Wire.encode(["id": try #require(request["id"]), "result": result])) as NSDictionary
        #expect(sent == (try Wire.decode(lines[index * 2 + 1]) as NSDictionary))
    }
    var missing = try Wire.decode(lines[0])
    missing["params"] = ["app": "example.notes", "x": 3, "y": 4, "to_x": 40]
    #expect(throws: (any Error).self) { try Wire.operation(missing) }
}
