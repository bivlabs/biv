import Foundation

public struct AppIdentity: Equatable {
    public let bundle: String
    public let pid: Int32
    public init(_ bundle: String, _ pid: Int32) { self.bundle = bundle; self.pid = pid }
}

public struct DenyRules {
    private let fixedBundles: Set<String>
    private let hostBundles: Set<String>
    private let ancestors: Set<Int32>

    public static let fixed = [
        "com.apple.systempreferences", "com.apple.keychainaccess",
        "com.apple.Passwords", "com.apple.ActivityMonitor", "com.apple.ScriptEditor2",
        "com.apple.Automator", "com.apple.shortcuts",
        "com.apple.Terminal", "com.googlecode.iterm2", "com.mitchellh.ghostty", "com.github.wez.wezterm",
        "net.kovidgoyal.kitty", "net.kovidgoyal.kitty-quick-access", "org.alacritty", "co.zeit.hyper", "org.tabby",
        "com.microsoft.VSCode", "com.microsoft.VSCodeInsiders"
    ]

    public init(hosts: [AppIdentity]) {
        ancestors = Set(hosts.map(\.pid))
        hostBundles = Set(hosts.map { $0.bundle.lowercased() }.filter { !$0.isEmpty })
        fixedBundles = Set(Self.fixed.map { $0.lowercased() })
    }

    public func denies(_ app: AppIdentity) -> Bool {
        app.pid <= 1 || app.bundle.isEmpty || fixedBundles.contains(app.bundle.lowercased()) || isHost(app)
    }

    public func isHost(_ app: AppIdentity) -> Bool {
        let bundle = app.bundle.lowercased()
        return ancestors.contains(app.pid) || hostBundles.contains(bundle) ||
            (!bundle.isEmpty && hostBundles.contains { $0.hasPrefix(bundle + ".") })
    }

    public func check(_ request: String, actual: AppIdentity, front: AppIdentity?) throws {
        guard !denies(actual), request == actual.bundle, front == actual
        else { throw Failure("The target is protected or is no longer in front") }
    }
}

public final class StopLatch {
    private let lock = NSLock()
    private var stopped = false
    public init() {}

    @discardableResult public func stop() -> Bool {
        lock.lock(); defer { lock.unlock() }
        let first = !stopped
        stopped = true
        return first
    }

    public func whileRunning<T>(_ action: () throws -> T) throws -> T {
        lock.lock(); defer { lock.unlock() }
        guard !stopped else { throw Failure("Stopped by you. Start a new task to resume.") }
        return try action()
    }
}

public struct Target: Equatable {
    public let bundle_id, role, subrole, title, description, identifier: String
    public private(set) var origin: String?
    public var secure_field: Bool { role == "AXSecureTextField" || subrole == "AXSecureTextField" }
    public init(app: String, role: String, subrole: String, title: String, description: String, identifier: String) {
        self.bundle_id = app; self.role = role; self.subrole = subrole
        self.title = title; self.description = description; self.identifier = identifier
    }

    public func fields() -> Wire.Object {
        var result: Wire.Object = ["bundle_id": bundle_id, "role": role, "subrole": subrole, "title": title,
         "description": description, "identifier": identifier, "secure_field": secure_field]
        if let origin { result["origin"] = origin }
        return result
    }

    public mutating func bindDocumentURL(_ url: URL?) {
        origin = nil
        guard let url, url.scheme?.lowercased() == "https", url.user == nil,
              url.password == nil, let host = url.host?.lowercased(), !host.isEmpty else { return }
        var parts = URLComponents()
        parts.scheme = "https"; parts.host = host
        if let port = url.port, port != 443 { parts.port = port }
        origin = parts.string
    }
}

public enum Tree {
    public static func node(ref: String, target: Target, value: () -> String,
                            children: () throws -> [Wire.Object]) rethrows -> Wire.Object {
        var result: Wire.Object = ["ref": ref, "role": target.role]
        for (key, field) in [("subrole", target.subrole), ("title", target.title),
                             ("description", target.description), ("identifier", target.identifier)] where !field.isEmpty {
            result[key] = field
        }
        if target.secure_field { result["value"] = "[redacted]"; return result }
        let field = value()
        if !field.isEmpty { result["value"] = field }
        let nodes = try children()
        if !nodes.isEmpty { result["children"] = nodes }
        return result
    }
}
