import Foundation
import HelperCore
import Testing

@Test func resolvedTargetBindsOnlyItsDocumentOrigin() {
    var target = Target(app: "example.reader", role: "button", subrole: "", title: "", description: "", identifier: "pay")
    target.bindDocumentURL(URL(string: "https://ACCOUNT.example:443/billing?private=code#fragment"))
    #expect(target.fields()["origin"] as? String == "https://account.example")
    let approved = target
    target.bindDocumentURL(URL(string: "https://account.example:8443/other"))
    #expect(target != approved)
    #expect(target.fields()["origin"] as? String == "https://account.example:8443")
    target.bindDocumentURL(URL(string: "https://user@account.example/"))
    #expect(target.fields()["origin"] == nil)
}

@Test func protectedAndChangedTargetsCannotReceiveInput() throws {
    let rules = DenyRules(hosts: [AppIdentity("example.host", 42)])
    let app = AppIdentity("example.notes", 99)
    try rules.check(app.bundle, actual: app, front: app)
    for id in ["com.apple.systempreferences", "com.apple.keychainaccess", "com.apple.Passwords",
               "com.apple.ActivityMonitor", "com.apple.ScriptEditor2", "com.apple.Automator", "com.apple.shortcuts",
               "com.apple.Terminal", "com.googlecode.iterm2", "com.mitchellh.ghostty", "com.github.wez.wezterm",
               "net.kovidgoyal.kitty", "net.kovidgoyal.kitty-quick-access", "org.alacritty", "co.zeit.hyper", "org.tabby",
               "com.microsoft.VSCode", "com.microsoft.VSCodeInsiders", "EXAMPLE.HOST", ""] {
        let denied = AppIdentity(id, 100)
        #expect(throws: Failure.self) { try rules.check(id, actual: denied, front: denied) }
    }
    let ancestor = AppIdentity("example.changed", 42)
    #expect(throws: Failure.self) { try rules.check(ancestor.bundle, actual: ancestor, front: ancestor) }
    #expect(throws: Failure.self) { try rules.check("example.other", actual: app, front: app) }
    for front in [nil, AppIdentity(app.bundle, 100), AppIdentity("example.other", 99)] {
        #expect(throws: Failure.self) { try rules.check(app.bundle, actual: app, front: front) }
    }
}

@Test func theAppAHostServerBelongsToIsDeniedToo() {
    let rules = DenyRules(hosts: [AppIdentity("example.term.server", 42), AppIdentity("", 41)])
    for id in ["example.term", "EXAMPLE.Term", "example", "example.term.server"] {
        #expect(rules.denies(AppIdentity(id, 100)))
        #expect(rules.isHost(AppIdentity(id, 100)))
    }
    for id in ["example.ter", "example.terminal", "example.term.server.helper", "other.term", "term.server"] {
        #expect(!rules.denies(AppIdentity(id, 100)))
        #expect(!rules.isHost(AppIdentity(id, 100)))
    }
    #expect(rules.isHost(AppIdentity("example.notes", 41)))
    #expect(!rules.isHost(AppIdentity("com.apple.Terminal", 100)))
}

@Test func stopSurvivesEveryLaterActionOnConnection() throws {
    let latch = StopLatch()
    var delivered = 0
    try latch.whileRunning { delivered += 1 }
    #expect(latch.stop())
    #expect(!latch.stop())
    for _ in 0..<2 {
        #expect(throws: Failure.self) { try latch.whileRunning { delivered += 1 } }
    }
    #expect(delivered == 1)
    try StopLatch().whileRunning { delivered += 1 }
    #expect(delivered == 2)
}

@Test func secureFieldsNeverReadValuesOrChildren() {
    for (role, subrole) in [("AXTextField", "AXSecureTextField"), ("AXSecureTextField", "")] {
        let target = Target(app: "example.notes", role: role, subrole: subrole, title: "", description: "", identifier: "")
        let node = Tree.node(ref: "field", target: target, value: { Issue.record("Read secure value"); return "" },
                             children: { Issue.record("Traversed secure descendants"); return [] })
        #expect(node["value"] as? String == "[redacted]")
        #expect(node["children"] == nil)
        #expect(target.fields()["secure_field"] as? Bool == true)
    }
}
