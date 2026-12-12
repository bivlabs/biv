import Foundation

public struct ProcessEntry: Equatable {
    public let pid: Int32
    public let name: String
    public let apps: [HostApp]
    public init(pid: Int32, name: String, apps: [HostApp] = []) {
        self.pid = pid; self.name = name; self.apps = apps
    }
}

public func processParent(of pid: Int32) -> (name: String, parent: Int32)? {
    var info = proc_bsdshortinfo()
    let size = Int32(MemoryLayout.size(ofValue: info))
    guard proc_pidinfo(pid, PROC_PIDT_SHORTBSDINFO, 0, &info, size) == size else { return nil }
    let name = withUnsafeBytes(of: info.pbsi_comm) { String(decoding: $0.prefix { $0 != 0 }, as: UTF8.self) }
    return (name, Int32(info.pbsi_ppid))
}

public func processStart(of pid: Int32) -> Int64? {
    var info = kinfo_proc(), size = MemoryLayout<kinfo_proc>.size
    var name: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, pid]
    guard pid >= 0, sysctl(&name, 4, &info, &size, nil, 0) == 0, size == MemoryLayout<kinfo_proc>.size,
          info.kp_proc.p_pid == pid else { return nil }
    let start = info.kp_proc.p_un.__p_starttime
    return Int64(start.tv_sec) * 1_000_000 + Int64(start.tv_usec)
}

public struct Placement: Equatable {
    public let refusal: Refusal?
    public let hosts: [HostApp]
    public let ancestors: [AppIdentity]

    static let remoteVariables = ["SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"]
    static let remoteProcesses: Set = ["sshd", "sshd-session", "mosh-server"]
    static let multiplexerVariables = ["TMUX", "STY", "ZELLIJ"]
    static let multiplexerProcesses: Set = ["tmux", "screen", "zellij"]

    public static func decide(environment: [String: String], ancestry: [ProcessEntry],
                              responsible: ProcessEntry? = nil) -> Placement {
        let names = Set(ancestry.map { $0.name.lowercased() })
        func anySet(_ keys: [String]) -> Bool { keys.contains { !(environment[$0] ?? "").isEmpty } }
        var seen = Set<String>(), hosts = [HostApp]()
        func add(_ apps: [HostApp]) {
            for app in apps where !app.bundle_id.isEmpty && seen.insert(app.bundle_id.lowercased()).inserted {
                hosts.append(app)
            }
        }
        add(ancestry.flatMap(\.apps))
        if hosts.isEmpty, let responsible { add(responsible.apps) }
        let ancestors = (ancestry + (responsible.map { [$0] } ?? [])).flatMap { entry in
            entry.apps.isEmpty ? [AppIdentity("", entry.pid)] : entry.apps.map { AppIdentity($0.bundle_id, entry.pid) }
        }
        let refusal: Refusal?
        if anySet(remoteVariables) || !names.isDisjoint(with: remoteProcesses) {
            refusal = .remote_login
        } else if anySet(multiplexerVariables) || !names.isDisjoint(with: multiplexerProcesses) {
            refusal = .multiplexer
        } else if hosts.isEmpty {
            refusal = .no_terminal
        } else {
            refusal = nil
        }
        return Placement(refusal: refusal, hosts: refusal == nil ? hosts : [], ancestors: ancestors)
    }

    public static func startedFirst(_ start: Int64?, before own: Int64?) -> Bool {
        guard let start, let own else { return false }
        return start < own
    }

    public func report(coreBeside: Bool) throws -> Data {
        let fields: Wire.Object = ["placement": refusal?.rawValue ?? "ok", "hosts": try hosts.map { try Wire.object($0) },
                                   "core_beside": coreBeside]
        var line = try JSONSerialization.data(withJSONObject: fields, options: [.sortedKeys, .withoutEscapingSlashes])
        line.append(10)
        return line
    }
}
