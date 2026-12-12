import Foundation
import HelperCore
import Testing

@Test func engineTranscript() throws {
    let package = URL(fileURLWithPath: #filePath).deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent()
    let fixture = package.appendingPathComponent("../../core/internal/desktop/testdata/contract/basic.jsonl")
    let lines = try Data(contentsOf: fixture).split(separator: 10).map { Data($0) + [10] }
    var frames = lines.makeIterator()
    func next() throws -> Wire.Object {
        guard let line = frames.next() else { throw Failure("Shared transcript ended early") }
        return try Wire.decode(line)
    }
    func expect(_ sent: Data) throws {
        let actual = try Wire.decode(sent) as NSDictionary, expected = try next() as NSDictionary
        #expect(actual == expected)
    }
    try expect(Wire.hello("$TOKEN", Permissions(accessibility: true, screenRecording: false), hosts: [HostApp(bundleID: "example.term", name: "Term")]))
    try Wire.acknowledge(next())
    let app = "example.notes"
    let button = Target(app: app, role: "button", subrole: "", title: "", description: "Format", identifier: "format")
    var resolved: Action?
    for _ in 0..<6 {
        let request = try next(), result: Wire.Object
        switch try Wire.operation(request) {
        case .list: result = ["apps": [["bundle_id": app, "name": "Notes"]]]
        case .observe(let id):
            #expect(id == app)
            let root = Target(app: app, role: "window", subrole: "", title: "", description: "", identifier: "")
            let child = Target(app: app, role: "button", subrole: "", title: "", description: "Format", identifier: "")
            let tree = Tree.node(ref: "w1", target: root, value: { "" }, children: {
                [Tree.node(ref: "b1", target: child, value: { "" }, children: { [] })]
            })
            result = ["tree": tree, "screenshot": ["path": "shots/window.png", "size": 69, "width": 1, "height": 1,
                "sha256": "4258699ba0181027db1c32e7d9360339ccf87658015a24cd1424a0a5bd1b329c"]]
        case .resolve(let action):
            #expect(action.app == app && action.action == .press && action.ref == "b1")
            resolved = action
            result = button.fields()
        case .act(let action): result = ["applied": resolved == action]
        case .open(let pane): #expect(pane == .screen_recording); result = [:]
        case .beginTask: result = [:]
        case .endTask, .resolveDrag, .drag, .unknown: throw Failure("Unexpected method in shared transcript")
        }
        try expect(Wire.encode(["id": try #require(request["id"]), "result": result]))
    }
    for change in [DesktopChange.appLaunched, .focusedWindowChanged] {
        try expect(Wire.encode(["method": change.rawValue, "params": [:] as Wire.Object]))
    }
    for name in ["stopped", "permissions_changed", "intervened"] {
        let params: Wire.Object = name == "permissions_changed"
            ? try Wire.object(Permissions(accessibility: true, screenRecording: true)) : [:]
        try expect(Wire.encode(["method": name, "params": params]))
    }
    let end = try next()
    guard case .endTask = try Wire.operation(end) else { throw Failure("Shared transcript did not end the task") }
    try expect(Wire.encode(["id": try #require(end["id"]), "result": [:] as Wire.Object]))
    let extra = frames.next()
    #expect(extra == nil)
}

@Test func frameBoundaries() throws {
    let frame = try Wire.encode(["id": "1", "result": [:]])
    let largest = Data(repeating: 32, count: Wire.limit - frame.count) + frame
    _ = try Wire.decode(largest)
    for bad in [Data([32])+largest, Data(frame.dropLast()), frame+frame,
                Data("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n".utf8)] {
        #expect(throws: (any Error).self) { try Wire.decode(bad) }
    }
}
