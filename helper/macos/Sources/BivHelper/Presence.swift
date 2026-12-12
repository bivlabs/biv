import AppKit
import ApplicationServices
import HelperCore

func permissions() -> Permissions {
    Permissions(accessibility: AXIsProcessTrusted(), screenRecording: CGPreflightScreenCaptureAccess())
}

@MainActor
func openPermission(_ pane: Pane) throws {
    let current = permissions()
    switch pane {
    case .accessibility where !current.accessibility:
        let options = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true] as CFDictionary
        _ = AXIsProcessTrustedWithOptions(options)
    case .screen_recording where !current.screen_recording:
        _ = CGRequestScreenCaptureAccess()
    default: return
    }
    try PermissionSettings.open(pane, permissions: permissions(), using: NSWorkspace.shared.open)
}

@MainActor
final class Presence {
    private let menu: StatusMenu
    private let language: Language
    private let latch: StopLatch
    private let notify: (String) -> Void
    private var tap: CFMachPort?
    private var source: CFRunLoopSource?
    private var panel: NSPanel?
    private var scope = ControlScope()
    private(set) var tapFailed = false

    init(latch: StopLatch, language: Language, notify: @escaping (String) -> Void) {
        self.latch = latch; self.language = language; self.notify = notify
        menu = StatusMenu(language: language)
        menu.onStop = { [weak self] in self?.stop(.stopped) }
    }

    nonisolated private static func makeTap(_ callback: CGEventTapCallBack, _ info: UnsafeMutableRawPointer?) -> CFMachPort? {
        let types: [CGEventType] = [.keyDown, .leftMouseDown, .rightMouseDown, .otherMouseDown]
        let mask = types.reduce(CGEventMask(0)) { $0 | (1 << $1.rawValue) }
        return CGEvent.tapCreate(tap: .cgSessionEventTap, place: .headInsertEventTap, options: .defaultTap,
                                 eventsOfInterest: mask, callback: callback, userInfo: info)
    }

    nonisolated static func probeTap() -> Bool {
        let pass: CGEventTapCallBack = { _, _, event, _ in Unmanaged.passUnretained(event) }
        guard let tap = makeTap(pass, nil) else { return false }
        defer { CFMachPortInvalidate(tap) }
        CGEvent.tapEnable(tap: tap, enable: true)
        return CGEvent.tapIsEnabled(tap: tap)
    }

    func begin(_ use: ControlScope.Use) throws {
        try scope.begin(use, latch: latch, install: install)
    }

    func end(_ use: ControlScope.Use) {
        scope.end(use, remove: remove)
    }

    private func install() throws {
        guard tap == nil, let screen = NSScreen.main else { throw Failure("No desktop available") }
        let callback: CGEventTapCallBack = { _, type, event, context in
            guard let context else { return Unmanaged.passUnretained(event) }
            let presence = Unmanaged<Presence>.fromOpaque(context).takeUnretainedValue()
            return MainActor.assumeIsolated { presence.receive(type, event) }
        }
        guard let tap = Self.makeTap(callback, Unmanaged.passUnretained(self).toOpaque()),
              let source = CFMachPortCreateRunLoopSource(nil, tap, 0)
        else { tapFailed = true; throw Failure("Allow Accessibility access so Biv can use this Mac.") }
        self.tap = tap; self.source = source
        CFRunLoopAddSource(CFRunLoopGetMain(), source, .commonModes)
        CGEvent.tapEnable(tap: tap, enable: true)
        guard CGEvent.tapIsEnabled(tap: tap) else { tapFailed = true; remove(); throw Failure("Esc monitoring is unavailable") }
        let text = NSTextField(labelWithString: Word.banner.text(language))
        text.font = .systemFont(ofSize: 14, weight: .semibold)
        text.sizeToFit()
        let size = NSSize(width: text.frame.width + 32, height: text.frame.height + 18)
        let frame = NSRect(x: screen.visibleFrame.midX - size.width/2,
                           y: screen.visibleFrame.maxY - size.height - 12, width: size.width, height: size.height)
        let panel = NSPanel(contentRect: frame, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
        panel.level = .statusBar; panel.isFloatingPanel = true; panel.hidesOnDeactivate = false
        panel.ignoresMouseEvents = true; panel.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary]
        text.setFrameOrigin(NSPoint(x: 16, y: 9)); panel.contentView?.addSubview(text)
        self.panel = panel; panel.orderFrontRegardless()
        menu.setActive(true)
    }

    private func receive(_ type: CGEventType, _ event: CGEvent) -> Unmanaged<CGEvent>? {
        let pass = Unmanaged.passUnretained(event)
        guard tap != nil else { return pass }
        if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput { exit(1) }
        guard event.getIntegerValueField(.eventSourceUnixProcessID) != Int64(getpid()) else { return pass }
        let input: ControlInput
        switch type {
        case .keyDown: input = event.getIntegerValueField(.keyboardEventKeycode) == 53 ? .escapeDown : .keyDown
        case .leftMouseDown, .rightMouseDown, .otherMouseDown: input = .buttonDown
        default: input = .other
        }
        guard let signal = scope.classify(input) else { return pass }
        stop(signal)
        return signal == .stopped ? nil : pass
    }

    private func stop(_ signal: ControlSignal) {
        guard latch.stop() else { return }
        notify(signal.rawValue)
        scope = ControlScope()
        remove()
    }

    private func remove() {
        if let tap { CFMachPortInvalidate(tap) }
        if let source { CFRunLoopRemoveSource(CFRunLoopGetMain(), source, .commonModes) }
        menu.setActive(false)
        panel?.orderOut(nil)
        tap = nil; source = nil; panel = nil
    }
}
