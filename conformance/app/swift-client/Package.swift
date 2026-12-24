// swift-tools-version: 5.10

import PackageDescription

let package = Package(
    name: "E2EClient",
    platforms: [
        .macOS(.v13),
    ],
    dependencies: [
        .package(name: "Gapp", path: "../../.."),
        .package(url: "https://github.com/apple/swift-protobuf.git", from: "1.28.0"),
    ],
    targets: [
        .executableTarget(
            name: "E2EClient",
            dependencies: [
                .product(name: "Gapp", package: "Gapp"),
                .product(name: "SwiftProtobuf", package: "swift-protobuf"),
            ],
            path: "Sources/E2EClient"
        ),
    ]
)
