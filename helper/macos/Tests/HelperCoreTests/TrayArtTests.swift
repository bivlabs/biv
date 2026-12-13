import CryptoKit
import Foundation
import HelperCore
import Testing

@Test func trayArtIsTheShippedImages() throws {
    let expected: [String: [String]] = [
        TrayArt.idle: ["a70fae28ff9d33ea47901f4ccca4d4e6b52bd69b92446e87be7c8ec27c3d4eb0",
                       "ab6752d1fb98ae181d5b6ef827d79255b9b79b5bae923824cb37a75a569e49a5"],
        TrayArt.active: ["e53fcee433beb95a90fbd2474d718d66049519fb654dd7f77b39221934a3981e",
                         "a7b1cb6d9cfa67ea7d4932737df82f6bf6b6158810da26296da041d1a3b7b866"],
    ]
    for (name, hashes) in expected {
        let pngs = try #require(TrayArt.representations(name))
        #expect(pngs.map { SHA256.hash(data: $0).map { String(format: "%02x", $0) }.joined() } == hashes)
        for (png, side) in zip(pngs, [UInt32(18), 36]) {
            let bytes = [UInt8](png)
            #expect(Array(bytes.prefix(8)) == [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A])
            let width = bytes[16..<20].reduce(UInt32(0)) { $0 << 8 | UInt32($1) }
            let height = bytes[20..<24].reduce(UInt32(0)) { $0 << 8 | UInt32($1) }
            #expect(width == side && height == side)
        }
    }
    #expect(TrayArt.representations("biv-tray-unknown") == nil)
}
