import AppKit
import ApplicationServices
import Carbon.HIToolbox
import HelperCore

extension Desktop {
    func hit(_ a: Action) throws -> Hit {
        let f = try focus(a.app)
        var selected: AXUIElement?, point: CGPoint?
        if a.ref != nil || a.x != nil {
            let o = try observation(of: f)
            if let ref = a.ref {
                guard let e = o.refs[ref] else { throw Failure("Stale accessibility reference") }
                selected = e
            } else if let x = a.x, let y = a.y {
                point = try screenPoint(o, f, x: x, y: y)
            }
        }
        if point != nil || a.action == .click || a.action == .scroll {
            if point == nil, let selected {
                let rect = try bounds(selected)
                point = CGPoint(x: rect.midX, y: rect.midY)
            }
            guard let p = point else { throw Failure("Click and scroll need a ref or screenshot coordinates") }
            guard let e = elementAt(p, in: f), selected == nil || CFEqual(selected, e)
            else { throw Failure("Pointer target has changed") }
            selected = e
        }
        if a.action == .key || a.action == .type {
            guard let focused = element(f.root, kAXFocusedUIElementAttribute),
                  selected == nil || CFEqual(selected, focused)
            else { throw Failure("Keyboard target is not focused") }
            selected = focused
            if a.action == .key, ["return", "enter"].contains(a.key?.lowercased() ?? ""),
               !metadata(focused, a.app).secure_field, let button = element(f.window, kAXDefaultButtonAttribute) {
                selected = button
            }
        }
        guard let e = selected else { throw Failure("Target does not belong to the observed window") }
        return try checked(e, in: f, app: a.app, point: point)
    }

    func observation(of f: Focus) throws -> Observation {
        guard let o = observed, f.app == o.focus.app, CFEqual(f.window, o.focus.window)
        else { throw Failure("Observe the window again before using its references or pixels") }
        return o
    }

    func screenPoint(_ o: Observation, _ f: Focus, x: Int, y: Int) throws -> CGPoint {
        guard (0..<o.width).contains(x), (0..<o.height).contains(y), try bounds(f.window) == o.frame
        else { throw Failure("Screenshot coordinates are stale or out of bounds") }
        return CGPoint(x: o.frame.minX + (CGFloat(x)+0.5)*o.frame.width/CGFloat(o.width),
                       y: o.frame.minY + (CGFloat(y)+0.5)*o.frame.height/CGFloat(o.height))
    }

    func elementAt(_ p: CGPoint, in f: Focus) -> AXUIElement? {
        var e: AXUIElement?
        return AXUIElementCopyElementAtPosition(f.root, Float(p.x), Float(p.y), &e) == .success ? e : nil
    }

    func checked(_ e: AXUIElement, in f: Focus, app: String, point: CGPoint?) throws -> Hit {
        guard belongs(e, to: f.window) else { throw Failure("Target does not belong to the observed window") }
        var pid: pid_t = 0
        guard AXUIElementGetPid(e, &pid) == .success, pid == f.app.pid
        else { throw Failure("Target process changed") }
        var target = metadata(e, app)
        target.bindDocumentURL(documentURL(of: e, in: f.window))
        guard !target.role.isEmpty else { throw Failure("Cannot identify the accessibility target") }
        return Hit(focus: f, element: e, target: target, point: point)
    }

    func prepare(_ target: AppIdentity) throws -> AppIdentity? {
        let previous = frontApp()
        guard Activation.step(target: target, front: previous, rules: rules) == .bringForward else { return nil }
        let arrived = DispatchSemaphore(value: 0)
        let center = NSWorkspace.shared.notificationCenter
        let watch = center.addObserver(forName: NSWorkspace.didActivateApplicationNotification, object: nil, queue: nil) { note in
            if identity(note.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication) == target {
                arrived.signal()
            }
        }
        defer { center.removeObserver(watch) }
        try Activation.bringForward(inFront: { frontApp() == target }, setFrontmost: { setFrontmost(target) },
                                    activate: { NSRunningApplication(processIdentifier: target.pid)?.activate() },
                                    wait: { _ = arrived.wait(timeout: .now() + Activation.wait) }, language: language)
        return previous
    }

    func handBack(_ previous: AppIdentity?, from target: AppIdentity) {
        guard let app = Activation.handBack(previous: previous, target: target, front: frontApp(), rules: rules)
        else { return }
        setFrontmost(app)
        if frontApp() != app { NSRunningApplication(processIdentifier: app.pid)?.activate() }
    }

    func guarded(_ h: Hit, _ app: String, _ action: () throws -> Void) throws {
        try latch.whileRunning {
            try SecureInput.check(enabled: IsSecureEventInputEnabled(), language: language)
            let actual = identity(NSRunningApplication(processIdentifier: h.focus.app.pid))
            guard actual == h.focus.app else { throw Failure("Target process changed") }
            try rules.check(app, actual: h.focus.app, front: frontApp())
            try action()
        }
    }

    private func documentURL(of target: AXUIElement, in window: AXUIElement) -> URL? {
        var elementOnPath = target
        for _ in 0..<64 {
            let webArea = label(elementOnPath, kAXRoleAttribute) == "AXWebArea"
            if webArea || CFEqual(elementOnPath, window) {
                let value = attr(elementOnPath, webArea ? kAXURLAttribute : kAXDocumentAttribute)
                return (value as? URL) ?? (value as? String).flatMap(URL.init(string:))
            }
            guard let parent = element(elementOnPath, kAXParentAttribute) else { return nil }
            elementOnPath = parent
        }
        return nil
    }

    func belongs(_ e: AXUIElement, to window: AXUIElement) -> Bool {
        if CFEqual(e, window) || element(e, kAXWindowAttribute).map({ CFEqual($0, window) }) == true { return true }
        var current = e
        for _ in 0..<64 {
            guard let parent = element(current, kAXParentAttribute) else { return false }
            if CFEqual(parent, window) { return true }
            current = parent
        }
        return false
    }

    func resolve(_ a: Action) throws -> Wire.Object {
        resolved = nil
        let h = try hit(a)
        resolved = (a, h)
        return h.target.fields()
    }

    func apply(_ a: Action) throws -> Wire.Object {
        let previous = resolved
        resolved = nil
        try latch.whileRunning {}
        guard let (approved, h) = previous, approved == a, try hit(a).matches(h)
        else { throw Failure("Resolve the current target before acting") }
        let covered = try prepare(h.focus.app)
        defer { handBack(covered, from: h.focus.app) }

        func post(_ action: () throws -> Void) throws { try guarded(h, a.app, action) }
        func emit(_ event: CGEvent?) throws {
            guard let event else { throw Failure("Could not create a targeted input event") }
            try post { event.postToPid(h.focus.app.pid) }
        }
        func keyPair(_ code: CGKeyCode, units: [UniChar]? = nil) throws {
            for down in [true, false] {
                guard let event = CGEvent(keyboardEventSource: nil, virtualKey: code, keyDown: down)
                else { throw Failure("Could not create keyboard event") }
                if let units { event.keyboardSetUnicodeString(stringLength: units.count, unicodeString: units) }
                try emit(event)
            }
        }
        switch a.action {
        case .press, .set_value, .focus:
            try post {
                AXUIElementSetMessagingTimeout(h.element, ActingCall.timeout)
                defer { AXUIElementSetMessagingTimeout(h.element, 0) }
                let status: AXError
                switch a.action {
                case .press: status = AXUIElementPerformAction(h.element, kAXPressAction as CFString)
                case .focus: status = AXUIElementSetAttributeValue(h.element, kAXFocusedAttribute as CFString, kCFBooleanTrue)
                case .set_value:
                    guard let value = a.text else { throw Failure("Missing value") }
                    status = AXUIElementSetAttributeValue(h.element, kAXValueAttribute as CFString, value as CFString)
                default: throw Failure("Unsupported accessibility action")
                }
                try ActingCall.check(status.rawValue)
            }
        case .click:
            guard let point = h.point else { throw Failure("Missing click position") }
            try press(PointerPlan.click(at: PlanPoint(point)), to: h.focus.app.pid, check: post)
        case .scroll:
            guard let point = h.point, let dx = Int32(exactly: a.delta_x ?? 0), let dy = Int32(exactly: a.delta_y ?? 0),
                  dx != 0 || dy != 0, let event = CGEvent(scrollWheelEvent2Source: nil, units: .pixel,
                      wheelCount: 2, wheel1: dy, wheel2: dx, wheel3: 0) else { throw Failure("Invalid scroll") }
            event.location = point
            try emit(event)
        case .key:
            let keys: [String: CGKeyCode] = ["return": 36, "enter": 36, "tab": 48, "space": 49, "delete": 51,
                "backspace": 51, "escape": 53, "esc": 53, "forwarddelete": 117, "home": 115, "end": 119,
                "pageup": 116, "pagedown": 121, "left": 123, "right": 124, "down": 125, "up": 126]
            guard let name = a.key?.lowercased(), let code = keys[name] else { throw Failure("Unsupported key") }
            try keyPair(code)
        case .type:
            guard let text = a.text, !text.isEmpty else { throw Failure("Missing text") }
            for scalar in text.unicodeScalars {
                guard try hit(a).matches(h) else { throw Failure("Keyboard target changed while typing") }
                try keyPair(0, units: Array(String(scalar).utf16))
            }
        }
        return ["applied": true]
    }
}
