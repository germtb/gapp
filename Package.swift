// swift-tools-version: 5.10

import PackageDescription

let package = Package(
    name: "Gapp",
    platforms: [
        .iOS(.v16),
        .macOS(.v13),
    ],
    products: [
        .library(name: "Gapp", targets: ["Gapp"]),
    ],
    dependencies: [
        .package(url: "https://github.com/apple/swift-protobuf.git", from: "1.28.0"),
    ],
    targets: [
        .target(
            name: "Gapp",
            dependencies: [
                .product(name: "SwiftProtobuf", package: "swift-protobuf"),
            ],
            path: "swift/Sources/Gapp"
        ),
        .testTarget(
            name: "GappTests",
            dependencies: [
                "Gapp",
                .product(name: "SwiftProtobuf", package: "swift-protobuf"),
            ],
            path: "swift/Tests/GappTests"
        ),
    ]
)
