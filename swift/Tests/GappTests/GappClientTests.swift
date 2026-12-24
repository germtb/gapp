import Foundation
import SwiftProtobuf
import XCTest
@testable import Gapp

final class GappClientTests: XCTestCase {
    func testErrorCodeMapping() {
        XCTAssertEqual(GappErrorCode(rawValue: "VALIDATION_ERROR"), .validationError)
        XCTAssertEqual(GappErrorCode(rawValue: "UNAUTHENTICATED"), .unauthenticated)
        XCTAssertEqual(GappErrorCode(rawValue: "CUSTOM").rawValue, "CUSTOM")

        let err = GappRpcError(
            code: .notFound,
            message: "item missing",
            httpStatus: 404,
            details: ["id": "42"]
        )
        XCTAssertTrue(err.is(.notFound))
        XCTAssertEqual(err.errorDescription, "item missing")
        XCTAssertEqual(err.details["id"], "42")
    }

    /// Runs against a live Go or Rust gapp parity server when GAPP_TEST_SERVER_URL is set.
    func testLiveServerParity() async throws {
        guard let urlStr = ProcessInfo.processInfo.environment["GAPP_TEST_SERVER_URL"],
              let baseURL = URL(string: urlStr)
        else {
            throw XCTSkip("GAPP_TEST_SERVER_URL not set")
        }

        actor UnauthorizedFlag {
            var hit = false
            func mark() { hit = true }
        }
        let unauthFlag = UnauthorizedFlag()

        let client = GappClient(
            baseURL: baseURL,
            defaultHeaders: { ["X-User": "swift-ios"] },
            onUnauthorized: { await unauthFlag.mark() }
        )

        // 1. Typed protobuf round-trip: POST /rpc/Echo
        var req = Google_Protobuf_StringValue()
        req.value = "hello-from-swift"
        let resp: Google_Protobuf_StringValue = try await client.call("Echo", request: req)
        XCTAssertEqual(resp.value, "echo:hello-from-swift")

        // 2. Authenticated RPC via header/token
        let secret: Google_Protobuf_StringValue = try await client.call(
            "Secret",
            request: Google_Protobuf_StringValue()
        )
        XCTAssertEqual(secret.value, "swift-ios")

        // 3. Unauthenticated RPC triggers GappRpcError(.unauthenticated) + onUnauthorized hook
        let unauthClient = GappClient(
            baseURL: baseURL,
            onUnauthorized: { await unauthFlag.mark() }
        )
        do {
            let _: Google_Protobuf_StringValue = try await unauthClient.call(
                "Secret",
                request: Google_Protobuf_StringValue()
            )
            XCTFail("expected 401")
        } catch let err as GappRpcError {
            XCTAssertTrue(err.is(.unauthenticated))
            XCTAssertEqual(err.httpStatus, 401)
        }
        let wasHit = await unauthFlag.hit
        XCTAssertTrue(wasHit)

        // 4. Unknown method -> 404 NOT_FOUND
        do {
            let _: Google_Protobuf_StringValue = try await client.call(
                "Nope",
                request: Google_Protobuf_StringValue()
            )
            XCTFail("expected 404")
        } catch let err as GappRpcError {
            XCTAssertTrue(err.is(.notFound))
            XCTAssertEqual(err.httpStatus, 404)
        }

        // 5. Legacy header mode (methodInPath: false)
        let headerClient = GappClient(baseURL: baseURL, methodInPath: false)
        let resp2: Google_Protobuf_StringValue = try await headerClient.call("Echo", request: req)
        XCTAssertEqual(resp2.value, "echo:hello-from-swift")
    }
}
