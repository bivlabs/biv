import AppKit
import ApplicationServices
import HelperCore
import ScreenCaptureKit

func identity(_ app: NSRunningApplication?) -> AppIdentity? {
    guard let app, let bundle = app.bundleIdentifier else { return nil }
    return AppIdentity(bundle, app.processIdentifier)
}

func frontApp() -> AppIdentity? { identity(NSWorkspace.shared.frontmostApplication) }

func setFrontmost(_ app: AppIdentity) {
    _ = AXUIElementSetAttributeValue(AXUIElementCreateApplication(app.pid), kAXFrontmostAttribute as CFString, kCFBooleanTrue)
}

func executablePath(_ pid: pid_t) -> String? {
    var path = [CChar](repeating: 0, count: 4096)
    return proc_pidpath(pid, &path, UInt32(path.count)) > 0 ? String(cString: path) : nil
}

func hostApps(of pid: pid_t) -> [HostApp] {
    var apps = [HostApp]()
    if let running = NSRunningApplication(processIdentifier: pid), let id = running.bundleIdentifier {
        apps.append(HostApp(bundleID: id, name: running.localizedName ?? id))
    }
    if let path = executablePath(pid) {
        var url = URL(fileURLWithPath: path).deletingLastPathComponent()
        while url.path.count > 1 {
            if url.pathExtension == "app", let bundle = Bundle(url: url), let id = bundle.bundleIdentifier {
                let title = bundle.object(forInfoDictionaryKey: "CFBundleDisplayName") as? String
                    ?? bundle.object(forInfoDictionaryKey: "CFBundleName") as? String
                apps.append(HostApp(bundleID: id, name: title ?? url.deletingPathExtension().lastPathComponent))
            }
            url.deleteLastPathComponent()
        }
    }
    return apps
}

func ownAncestry() throws -> [ProcessEntry] {
    var pid = getpid(), seen = Set<pid_t>(), chain = [ProcessEntry]()
    while pid > 1 {
        guard seen.insert(pid).inserted else { throw Failure("Invalid process ancestry") }
        guard let process = processParent(of: pid) else { throw Failure("Cannot establish process ancestry") }
        chain.append(ProcessEntry(pid: pid, name: process.name, apps: hostApps(of: pid)))
        pid = process.parent
    }
    return chain
}

func responsibleProcess() -> ProcessEntry? {
    typealias Lookup = @convention(c) (pid_t) -> pid_t
    guard let symbol = dlsym(UnsafeMutableRawPointer(bitPattern: -2), "responsibility_get_pid_responsible_for_pid")
    else { return nil }
    let pid = unsafeBitCast(symbol, to: Lookup.self)(getpid())
    guard pid > 1, pid != getpid(),
          Placement.startedFirst(processStart(of: pid), before: processStart(of: getpid())),
          let process = processParent(of: pid) else { return nil }
    return ProcessEntry(pid: pid, name: process.name, apps: hostApps(of: pid))
}

func attr(_ e: AXUIElement, _ key: String) -> CFTypeRef? {
    var value: CFTypeRef?
    return AXUIElementCopyAttributeValue(e, key as CFString, &value) == .success ? value : nil
}

func element(_ e: AXUIElement, _ key: String) -> AXUIElement? {
    guard let value = attr(e, key), CFGetTypeID(value) == AXUIElementGetTypeID() else { return nil }
    return (value as! AXUIElement)
}

func label(_ e: AXUIElement, _ key: String) -> String {
    attr(e, key) as? String ?? ""
}

func metadata(_ e: AXUIElement, _ id: String) -> Target {
    Target(app: id, role: label(e, kAXRoleAttribute), subrole: label(e, kAXSubroleAttribute),
           title: label(e, kAXTitleAttribute), description: label(e, kAXDescriptionAttribute),
           identifier: label(e, kAXIdentifierAttribute))
}

func bounds(_ e: AXUIElement) throws -> CGRect {
    var origin = CGPoint.zero, size = CGSize.zero
    guard let p = attr(e, kAXPositionAttribute), CFGetTypeID(p) == AXValueGetTypeID(),
          AXValueGetValue(p as! AXValue, .cgPoint, &origin),
          let s = attr(e, kAXSizeAttribute), CFGetTypeID(s) == AXValueGetTypeID(),
          AXValueGetValue(s as! AXValue, .cgSize, &size),
          size.width > 0, size.height > 0 else { throw Failure("Missing window geometry") }
    return CGRect(origin: origin, size: size)
}

struct Focus {
    let app: AppIdentity
    let root, window: AXUIElement
}

struct Observation {
    let focus: Focus
    let frame: CGRect
    let width, height: Int
    let refs: [String: AXUIElement]
}

struct Hit {
    let focus: Focus
    let element: AXUIElement
    let target: Target
    let point: CGPoint?

    func matches(_ other: Hit) -> Bool {
        focus.app == other.focus.app && CFEqual(focus.window, other.focus.window) &&
            CFEqual(element, other.element) && target == other.target && point == other.point
    }
}

final class Desktop {
    let rules: DenyRules
    let latch: StopLatch
    let language: Language
    var observed: Observation?
    var resolved: (Action, Hit)?
    var resolvedDrag: (Drag, Hit, Hit)?

    init(_ rules: DenyRules, _ latch: StopLatch, _ language: Language) {
        self.rules = rules; self.latch = latch; self.language = language
    }

    func focus(_ id: String) throws -> Focus {
        guard AXIsProcessTrusted() else { throw Failure("Allow Accessibility access so Biv can use this Mac.") }
        let apps = NSRunningApplication.runningApplications(withBundleIdentifier: id)
        guard !apps.isEmpty else { throw Failure("That app is not running.") }
        guard apps.count == 1, let app = identity(apps[0]), !rules.denies(app)
        else { throw Failure("App is protected or not uniquely available") }
        let root = AXUIElementCreateApplication(app.pid)
        AXUIElementSetMessagingTimeout(root, 0.5)
        guard let window = element(root, kAXFocusedWindowAttribute) else { throw Failure("That window has closed.") }
        return Focus(app: app, root: root, window: window)
    }

    func observe(_ id: String, peer: LocalPeer) async throws -> Wire.Object {
        observed = nil; resolved = nil; resolvedDrag = nil
        guard CGPreflightScreenCaptureAccess() else { throw Failure("Allow Screen Recording so Biv can see the window.") }
        let focus = try self.focus(id)
        let frame = try bounds(focus.window), title = label(focus.window, kAXTitleAttribute)
        let content = try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true)
        let candidates = content.windows.filter {
            $0.owningApplication?.processID == focus.app.pid && $0.frame.integral == frame.integral &&
                (title.isEmpty || $0.title == nil || $0.title == title)
        }
        guard content.windows.contains(where: { $0.owningApplication?.processID == focus.app.pid })
        else { throw Failure("That window has closed.") }
        guard candidates.count == 1 else { throw Failure("Biv couldn’t identify that window safely.") }
        let filter = SCContentFilter(desktopIndependentWindow: candidates[0])
        let rect = filter.contentRect
        guard rect.width > 0, rect.height > 0, filter.pointPixelScale > 0 else { throw Failure("Invalid capture geometry") }
        let scale = min(CGFloat(filter.pointPixelScale), 1568 / max(rect.width, rect.height))
        let config = SCStreamConfiguration()
        config.width = max(1, Int(rect.width * scale)); config.height = max(1, Int(rect.height * scale))
        config.ignoreShadowsSingleWindow = true
        config.showsCursor = false
        let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
        guard let png = NSBitmapImageRep(cgImage: image).representation(using: .png, properties: [:])
        else { throw Failure("Cannot encode screenshot") }
        let generation = UUID().uuidString
        var refs: [String: AXUIElement] = [:], visited = Set<AXUIElement>()
        func visit(_ e: AXUIElement, depth: Int) throws -> Wire.Object? {
            try latch.whileRunning {}
            guard depth < 32, refs.count < 512, visited.insert(e).inserted else { return nil }
            var pid: pid_t = 0
            guard AXUIElementGetPid(e, &pid) == .success, pid == focus.app.pid else { return nil }
            let ref = "\(generation):\(refs.count+1)"
            refs[ref] = e
            return try Tree.node(ref: ref, target: metadata(e, id), value: {
                let v = attr(e, kAXValueAttribute)
                return String(((v as? String) ?? (v as? NSNumber)?.stringValue ?? "").prefix(1024))
            }, children: {
                var children: CFArray?
                guard AXUIElementCopyAttributeValues(e, kAXChildrenAttribute as CFString, 0, 512, &children) == .success
                else { return [] }
                return try (children as? [AXUIElement] ?? []).compactMap { try visit($0, depth: depth+1) }
            })
        }
        guard let tree = try visit(focus.window, depth: 0),
              CFEqual(try self.focus(id).window, focus.window), try bounds(focus.window) == frame
        else { throw Failure("Window changed during observation") }
        let encoded = try JSONSerialization.data(withJSONObject: tree)
        guard encoded.count < Wire.limit - 2048 else { throw Failure("Accessibility tree exceeds message limit") }
        try latch.whileRunning {}
        let shot = try peer.savePNG(png, width: image.width, height: image.height)
        observed = Observation(focus: focus, frame: frame, width: image.width, height: image.height, refs: refs)
        return ["tree": tree, "screenshot": shot]
    }
}
