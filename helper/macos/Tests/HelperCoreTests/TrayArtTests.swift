import CryptoKit
import Foundation
import HelperCore
import Testing

@Test func trayArtIsTheShippedImages() throws {
    let expected: [String: [String]] = [
        TrayArt.idle: ["489ebe9344fb8f17c401d5df5dfcb006bf885a21df0a28c950c31a11619789ca",
                       "7a18c7252a6a52140b4d14ab6d3c578a7e95c28e27d4bbcc7cf225aee109dff7"],
        TrayArt.active: ["ef4222518ff468768ac4c13f3a9f62dcecc8d0eaf08af885e0128ba808b5b5b3",
                         "b57b31b743f01ebfe87823b331dfa5c948224cce53b9e65d8a8a6b3c4544151b"],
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
