// swift-tools-version: 5.10
import PackageDescription
import Foundation

let tools = "/Library/Developer/CommandLineTools"
let plugins = tools + "/usr/lib/swift/host/plugins/testing"
let standalone = (Context.environment["SDKROOT"] ?? tools).hasPrefix(tools)
    && (Context.environment["DEVELOPER_DIR"] ?? tools).hasPrefix(tools)
    && FileManager.default.fileExists(atPath: plugins + "/libTestingMacros.dylib")

let package = Package(
    name: "BivHelper",
    platforms: [.macOS(.v14)],
    products: [.executable(name: "biv-computer", targets: ["BivHelper"]),
               .executable(name: "biv-video", targets: ["BivVideo"])],
    targets: [
        .target(name: "HelperCore"),
        .executableTarget(name: "BivHelper", dependencies: ["HelperCore"]),
        .executableTarget(name: "BivVideo", dependencies: ["HelperCore"]),
        .testTarget(name: "HelperCoreTests", dependencies: ["HelperCore", "BivVideo"],
                    swiftSettings: standalone ? [.unsafeFlags(["-plugin-path", plugins])] : [])
    ]
)
