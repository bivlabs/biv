import AppKit
import ApplicationServices
import HelperCore

extension PlanPoint {
    init(_ point: CGPoint) { self.init(x: Double(point.x), y: Double(point.y)) }
    var cg: CGPoint { CGPoint(x: x, y: y) }
}

extension Desktop {
    func press(_ steps: [PointerStep], to pid: pid_t, check: (() throws -> Void) throws -> Void) throws {
        let events = steps.map { step -> CGEvent? in
            let (type, point): (CGEventType, PlanPoint) = switch step {
            case .down(let p): (.leftMouseDown, p)
            case .move(let p): (.leftMouseDragged, p)
            case .up(let p): (.leftMouseUp, p)
            }
            return CGEvent(mouseEventSource: nil, mouseType: type, mouseCursorPosition: point.cg, mouseButton: .left)
        }
        guard events.allSatisfy({ $0 != nil }),
              let spare = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: .zero, mouseButton: .left)
        else { throw Failure("Could not create a targeted input event") }
        try PointerRun.perform(steps, on: .shared, pause: { if steps.count > 2 { usleep(15_000) } },
                               release: { point in spare.location = point.cg; spare.postToPid(pid) },
                               send: { index, posting in try check { posting(); events[index]?.postToPid(pid) } })
    }

    func dragHits(_ d: Drag) throws -> (Hit, Hit) {
        let f = try focus(d.app), o = try observation(of: f)
        func at(_ x: Int, _ y: Int) throws -> Hit {
            let p = try screenPoint(o, f, x: x, y: y)
            guard let e = elementAt(p, in: f) else { throw Failure("Pointer target has changed") }
            return try checked(e, in: f, app: d.app, point: p)
        }
        return (try at(d.x, d.y), try at(d.to_x, d.to_y))
    }

    func resolveDrag(_ d: Drag) throws -> Wire.Object {
        resolvedDrag = nil
        let (from, to) = try dragHits(d)
        resolvedDrag = (d, from, to)
        return ["from": from.target.fields(), "to": to.target.fields()]
    }

    func drag(_ d: Drag) throws -> Wire.Object {
        let previous = resolvedDrag
        resolvedDrag = nil
        try latch.whileRunning {}
        guard let (approved, from, to) = previous, approved == d else { throw Failure("Resolve the current target before acting") }
        let (nowFrom, nowTo) = try dragHits(d)
        guard nowFrom.matches(from), nowTo.matches(to), let start = from.point, let end = to.point
        else { throw Failure("Resolve the current target before acting") }
        let covered = try prepare(from.focus.app)
        defer { handBack(covered, from: from.focus.app) }
        try press(PointerPlan.drag(from: PlanPoint(start), to: PlanPoint(end)), to: from.focus.app.pid) { action in
            try guarded(from, d.app, action)
        }
        return ["applied": true]
    }
}
