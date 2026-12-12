import Foundation
import HelperCore
import Testing

private func helloParams(_ frame: Data) throws -> NSDictionary {
    try #require(Wire.decode(frame)["params"] as? NSDictionary)
}

@Test func helloCarriesHostsFromThisProgramOutward() throws {
    let hosts = [HostApp(bundleID: "example.editor", name: "Editor"), HostApp(bundleID: "example.term", name: "Term")]
    let params = try helloParams(Wire.hello("t", Permissions(accessibility: true, screenRecording: false), hosts: hosts))
    let expected: NSDictionary = [
        "token": "t", "version": 1, "permissions": ["accessibility": true, "screen_recording": false],
        "hosts": [["bundle_id": "example.editor", "name": "Editor"], ["bundle_id": "example.term", "name": "Term"]]]
    #expect(params == expected)
}

@Test func helloRefusalsCarryTheirExactValueAndNoHosts() throws {
    #expect(Refusal.allCases.map(\.rawValue) == ["remote_login", "multiplexer", "no_terminal", "stop_key"])
    for refusal in Refusal.allCases {
        let params = try helloParams(Wire.hello("t", Permissions(accessibility: true, screenRecording: true), refused: refusal))
        #expect(params["refused"] as? String == refusal.rawValue)
        #expect(params["hosts"] == nil)
        #expect(params["version"] as? Int == 1)
    }
}
