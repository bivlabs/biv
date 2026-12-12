import Foundation
import HelperCore
import Testing

private let placementEditor = HostApp(bundleID: "example.editor", name: "Editor")
private let placementTerm = HostApp(bundleID: "example.term", name: "Term")

private func placementChain(names: [String] = ["biv-computer", "biv", "zsh", "login"], apps: Bool = true) -> [ProcessEntry] {
    var chain = names.enumerated().map { ProcessEntry(pid: Int32(50 - $0.offset), name: $0.element) }
    if apps {
        chain.append(ProcessEntry(pid: 20, name: "editor", apps: [placementEditor]))
        chain.append(ProcessEntry(pid: 10, name: "term", apps: [placementTerm, HostApp(bundleID: "EXAMPLE.TERM", name: "Term")]))
    }
    return chain
}

@Test func ancestryReadsAProcessThatBelongsToAnotherUser() {
    let launchd = processParent(of: 1)
    #expect(launchd?.name == "launchd")
    #expect(launchd?.parent == 0)
    #expect(processParent(of: getpid())?.parent == getppid())
    #expect(processParent(of: -1) == nil)
}

@Test func placementTrustsOnlyAResponsibleProcessThatStartedFirst() {
    let launchd = processStart(of: 1), own = processStart(of: getpid())
    #expect(launchd != nil && own != nil)
    #expect(processStart(of: -1) == nil)
    #expect(Placement.startedFirst(launchd, before: own))
    #expect(!Placement.startedFirst(own, before: launchd))
    #expect(!Placement.startedFirst(own, before: own))
    #expect(!Placement.startedFirst(nil, before: own))
    #expect(!Placement.startedFirst(launchd, before: nil))
}

@Test func placementListsAppsFromThisProgramOutwardAndDeniesThem() {
    let chain = placementChain()
    let placement = Placement.decide(environment: ["TMUX": ""], ancestry: chain)
    #expect(placement.refusal == nil)
    #expect(placement.hosts == [placementEditor, placementTerm])
    let rules = DenyRules(hosts: placement.ancestors)
    for host in placement.hosts {
        #expect(rules.denies(AppIdentity(host.bundle_id, 999)))
    }
    for entry in chain {
        #expect(rules.denies(AppIdentity("example.notes", entry.pid)))
    }
    #expect(!rules.denies(AppIdentity("example.notes", 999)))
}

@Test func placementRefusesWhereBivCannotSeeThePerson() {
    let cases: [([String: String], [ProcessEntry], Refusal)] = [
        (["TMUX": "/tmp/s,1,0"], placementChain(), .multiplexer),
        (["STY": "1.s"], placementChain(), .multiplexer),
        ([:], placementChain(names: ["biv-computer", "biv", "zsh", "tmux"]), .multiplexer),
        (["SSH_TTY": "/dev/ttys001"], placementChain(), .remote_login),
        (["SSH_CONNECTION": "a b c d"], placementChain(), .remote_login),
        ([:], placementChain(names: ["biv-computer", "biv", "zsh", "sshd-session"]), .remote_login),
        (["SSH_CLIENT": "a b c", "TMUX": "/tmp/s,1,0"], placementChain(), .remote_login),
        ([:], placementChain(apps: false), .no_terminal),
    ]
    for (environment, chain, refusal) in cases {
        let placement = Placement.decide(environment: environment, ancestry: chain)
        #expect(placement.refusal == refusal)
        #expect(placement.hosts.isEmpty)
    }
}

@Test func placementTakesTheResponsibleAppWhenTheWalkFindsNone() {
    let walk = placementChain(names: ["biv-computer", "biv", "zsh", "login", "term-server"], apps: false)
    let responsible = ProcessEntry(pid: 10, name: "term", apps: [placementTerm])
    let placement = Placement.decide(environment: [:], ancestry: walk, responsible: responsible)
    #expect(placement.refusal == nil)
    #expect(placement.hosts == [placementTerm])
    let rules = DenyRules(hosts: placement.ancestors)
    #expect(rules.denies(AppIdentity(placementTerm.bundle_id, 999)))
    #expect(rules.denies(AppIdentity("example.notes", 10)))
    #expect(!rules.denies(AppIdentity("example.notes", 999)))

    let unnamed = ProcessEntry(pid: 10, name: "term")
    #expect(Placement.decide(environment: [:], ancestry: walk, responsible: unnamed).refusal == .no_terminal)
    #expect(Placement.decide(environment: ["TMUX": "/tmp/s,1,0"], ancestry: walk, responsible: responsible).refusal == .multiplexer)

    let other = HostApp(bundleID: "example.launcher", name: "Launcher")
    let found = Placement.decide(environment: [:], ancestry: placementChain(), responsible: ProcessEntry(pid: 5, name: "launcher", apps: [other]))
    #expect(found.hosts == [placementEditor, placementTerm])
    #expect(DenyRules(hosts: found.ancestors).denies(AppIdentity(other.bundle_id, 999)))
}

@Test func placementReportIsOneJSONLine() throws {
    for (environment, expected, beside) in [([String: String](), "ok", true), (["TMUX": "/tmp/s,1,0"], "multiplexer", false)] {
        let line = try Placement.decide(environment: environment, ancestry: placementChain()).report(coreBeside: beside)
        #expect(line.last == 10)
        #expect(!line.dropLast().contains(10))
        let fields = try #require(JSONSerialization.jsonObject(with: line) as? NSDictionary)
        let hosts: [[String: String]] = expected == "ok"
            ? [["bundle_id": "example.editor", "name": "Editor"], ["bundle_id": "example.term", "name": "Term"]] : []
        #expect(fields == ["placement": expected, "hosts": hosts, "core_beside": beside] as NSDictionary)
    }
}
