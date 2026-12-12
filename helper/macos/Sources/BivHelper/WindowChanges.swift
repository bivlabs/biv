import AppKit
import ApplicationServices
import HelperCore

@MainActor
final class WindowChanges {
    private let emit: (DesktopChange) -> Void
    private var launch: NSObjectProtocol?
    private var observer: AXObserver?
    private var watched: String?
    private var pid: pid_t?

    init(emit: @escaping (DesktopChange) -> Void) { self.emit = emit }

    func start() {
        launch = NSWorkspace.shared.notificationCenter.addObserver(forName: NSWorkspace.didLaunchApplicationNotification,
            object: nil, queue: .main) { [weak self] note in
            MainActor.assumeIsolated {
                guard let self, let app = note.userInfo?[NSWorkspace.applicationUserInfoKey] as? NSRunningApplication,
                      app.activationPolicy == .regular else { return }
                if let watched = self.watched, watched == app.bundleIdentifier { self.watch(watched) }
                self.emit(.appLaunched)
            }
        }
    }

    func watch(_ id: String) {
        watched = id
        let apps = NSRunningApplication.runningApplications(withBundleIdentifier: id)
        let next = apps.count == 1 ? apps[0].processIdentifier : nil
        if let next, next == pid { return }
        if let observer { CFRunLoopRemoveSource(CFRunLoopGetMain(), AXObserverGetRunLoopSource(observer), .commonModes) }
        pid = nil; observer = nil
        guard let next else { return }
        var newObserver: AXObserver?
        let callback: AXObserverCallback = { _, _, _, ptr in
            guard let ptr else { return }
            let changes = Unmanaged<WindowChanges>.fromOpaque(ptr).takeUnretainedValue()
            MainActor.assumeIsolated { changes.emit(.focusedWindowChanged) }
        }
        guard AXObserverCreate(next, callback, &newObserver) == .success, let newObserver else { return }
        let root = AXUIElementCreateApplication(next)
        let ref = Unmanaged.passUnretained(self).toOpaque()
        let notifications = [kAXFocusedWindowChangedNotification, kAXWindowCreatedNotification, kAXSheetCreatedNotification]
        let installed = notifications.map { AXObserverAddNotification(newObserver, root, $0 as CFString, ref) }
        guard installed.contains(.success) else { return }
        observer = newObserver; pid = next
        CFRunLoopAddSource(CFRunLoopGetMain(), AXObserverGetRunLoopSource(newObserver), .commonModes)
    }
}
