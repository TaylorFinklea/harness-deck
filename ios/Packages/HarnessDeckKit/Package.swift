// swift-tools-version: 6.0
//
// HarnessDeckKit holds everything in the iPhone companion that is not a view:
// the remote API v1 models, host validation and identity pinning, the hardened
// URLSession client, and the on-device stores. It has no dependencies and its
// tests run on the Mac with `swift test` — no simulator required.
import PackageDescription

let package = Package(
    name: "HarnessDeckKit",
    platforms: [.iOS(.v17), .macOS(.v14)],
    products: [
        .library(name: "HarnessDeckKit", targets: ["HarnessDeckKit"]),
    ],
    targets: [
        .target(name: "HarnessDeckKit"),
        .testTarget(name: "HarnessDeckKitTests", dependencies: ["HarnessDeckKit"]),
    ]
)
