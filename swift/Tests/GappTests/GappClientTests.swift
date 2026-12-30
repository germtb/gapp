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

    func testEndToEndDeadlineCoversNonCooperativeCallbackProvider() async throws {
        // Non-cooperative DispatchQueue continuation (400ms) must settle at ~50ms on BOTH timeout AND cancel
        let callbackProvider: @Sendable () async -> String? = {
            await withCheckedContinuation { continuation in
                DispatchQueue.global().asyncAfter(deadline: .now() + 0.40) {
                    continuation.resume(returning: "late-token")
                }
            }
        }
        let client = GappClient(
            baseURL: URL(string: "http://127.0.0.1:1")!,
            tokenProvider: callbackProvider
        )
        let start = Date()
        do {
            let _: Google_Protobuf_StringValue = try await client.call(
                "Echo",
                request: Google_Protobuf_StringValue(),
                options: .init(timeoutMs: 50)
            )
            XCTFail("expected timeout")
        } catch let urlErr as URLError {
            XCTAssertEqual(urlErr.code, .timedOut)
            XCTAssertLessThan(Date().timeIntervalSince(start), 0.20)
        } catch {
            XCTFail("expected URLError(.timedOut), got \(error)")
        }

        // Caller Task cancellation settles immediately against non-cooperative callback provider
        let cancelStart = Date()
        let task = Task {
            let _: Google_Protobuf_StringValue = try await client.call(
                "Echo",
                request: Google_Protobuf_StringValue(),
                options: .init(timeoutMs: 5_000)
            )
        }
        try await Task.sleep(nanoseconds: 25_000_000)
        task.cancel()
        do {
            _ = try await task.value
            XCTFail("expected cancellation")
        } catch is CancellationError {
            XCTAssertLessThan(Date().timeIntervalSince(cancelStart), 0.20)
        } catch let urlErr as URLError where urlErr.code == .cancelled {
            XCTAssertLessThan(Date().timeIntervalSince(cancelStart), 0.20)
        } catch {
            XCTFail("expected cancellation error, got \(error)")
        }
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
            onUnauthorized: { _ in await unauthFlag.mark() }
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
            onUnauthorized: { _ in await unauthFlag.mark() }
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
    }
}

#if !canImport(FoundationNetworking)
private final class LockedList<T>: @unchecked Sendable {
    private let lock = NSLock()
    private var items: [T] = []
    func append(_ item: T) -> Int {
        lock.lock(); defer { lock.unlock() }
        items.append(item)
        return items.count
    }
    func all() -> [T] {
        lock.lock(); defer { lock.unlock() }
        return items
    }
}

final class GappWebSocketTests: XCTestCase {
    func testHandshakeTimeoutOnNonCooperativeTokenProvider() async throws {
        let errs = LockedList<Error>()
        let states = LockedList<GappWebSocketState>()
        let closedExp = expectation(description: "closed after handshake timeout")

        let start = Date()
        let ws = GappWebSocket<Google_Protobuf_StringValue, Google_Protobuf_StringValue>(
            url: URL(string: "ws://127.0.0.1:1/ws")!,
            tokenProvider: {
                await withCheckedContinuation { continuation in
                    DispatchQueue.global().asyncAfter(deadline: .now() + 0.40) {
                        continuation.resume(returning: "late-token")
                    }
                }
            },
            handshakeTimeoutMs: 50,
            reconnect: false
        )
        ws.connect(
            onMessage: { _ in },
            onStateChange: { st in
                _ = states.append(st)
                if st == .closed { closedExp.fulfill() }
            },
            onError: { err in _ = errs.append(err) }
        )
        await fulfillment(of: [closedExp], timeout: 1.5)
        XCTAssertLessThan(Date().timeIntervalSince(start), 0.20)
        XCTAssertEqual(ws.state, .closed)
        XCTAssertFalse(errs.all().isEmpty)
        ws.close()
    }

    /// Runs full native Apple WebSocket lifecycle against a live gapp WS server when GAPP_TEST_WS_URL is set.
    func testNativeAppleWebSocketLifecycle() async throws {
        guard let wsURLStr = ProcessInfo.processInfo.environment["GAPP_TEST_WS_URL"],
              let wsURL = URL(string: wsURLStr)
        else {
            throw XCTSkip("GAPP_TEST_WS_URL not set")
        }

        // 1. Failed authentication -> terminal closed, never opens, fires onUnauthorized
        do {
            let opened = LockedList<Bool>()
            let unauthErrors = LockedList<GappRpcError>()
            let closedExp = expectation(description: "unauth closed")
            let ws = GappWebSocket<Google_Protobuf_StringValue, Google_Protobuf_StringValue>(
                url: wsURL,
                tokenProvider: { "bad-token" },
                handshakeTimeoutMs: 2_000,
                reconnect: true,
                maxReconnectAttempts: 3,
                backoffMs: 50,
                onUnauthorized: { err in _ = unauthErrors.append(err) }
            )
            ws.connect(
                onMessage: { _ in },
                onOpen: { r in _ = opened.append(r) },
                onStateChange: { st in
                    if st == .closed { closedExp.fulfill() }
                }
            )
            await fulfillment(of: [closedExp], timeout: 3.0)
            XCTAssertTrue(opened.all().isEmpty, "unauthenticated WS must never open")
            XCTAssertEqual(unauthErrors.all().first?.code, .unauthenticated)
            ws.close()
        }

        // 2. Authenticated handshake + bidirectional protobuf + forced server drop -> auto-reconnect (reconnected == true) + intentional shutdown
        do {
            let openFlags = LockedList<Bool>()
            let received = LockedList<String>()
            let reconnectedExp = expectation(description: "reconnected and received post-drop reply")

            let ws = GappWebSocket<Google_Protobuf_StringValue, Google_Protobuf_StringValue>(
                url: wsURL,
                tokenProvider: { "valid-tok" },
                handshakeTimeoutMs: 3_000,
                pingIntervalMs: 10_000,
                pingTimeoutMs: 2_000,
                reconnect: true,
                maxReconnectAttempts: 5,
                backoffMs: 50,
                maxBackoffMs: 150,
                jitter: 0.5
            )
            ws.connect(
                onMessage: { msg in
                    _ = received.append(msg.value)
                    if msg.value == "echo:after-reconnect" {
                        reconnectedExp.fulfill()
                    }
                },
                onOpen: { reconnected in
                    _ = openFlags.append(reconnected)
                    Task {
                        if !reconnected {
                            // First connection: echo then ask server to drop socket abruptly
                            try? await ws.send(.with { $0.value = "hello-1" })
                            try? await ws.send(.with { $0.value = "drop-now" })
                        } else {
                            // Reconnected session: prove new frames deliver cleanly
                            try? await ws.send(.with { $0.value = "after-reconnect" })
                        }
                    }
                }
            )
            await fulfillment(of: [reconnectedExp], timeout: 5.0)
            ws.close()
            XCTAssertEqual(ws.state, .closed)
            XCTAssertEqual(openFlags.all(), [false, true])
            XCTAssertEqual(
                received.all(),
                [
                    "server-first:authenticated",
                    "echo:hello-1",
                    "server-first:authenticated",
                    "echo:after-reconnect",
                ]
            )
        }

        // 3. Rapid connect / close / connect sequences suppress all stale callbacks
        do {
            let staleHits = LockedList<String>()
            let finalExp = expectation(description: "final generation received reply")
            let ws = GappWebSocket<Google_Protobuf_StringValue, Google_Protobuf_StringValue>(
                url: wsURL,
                tokenProvider: { "valid-tok" },
                reconnect: false
            )

            for i in 0 ..< 4 {
                ws.connect(
                    onMessage: { msg in _ = staleHits.append("stale-\(i):\(msg.value)") },
                    onOpen: { _ in _ = staleHits.append("stale-open-\(i)") }
                )
                ws.close()
            }

            ws.connect(
                onMessage: { msg in
                    if msg.value == "echo:final-gen" {
                        finalExp.fulfill()
                    }
                },
                onOpen: { _ in
                    Task { try? await ws.send(.with { $0.value = "final-gen" }) }
                }
            )
            await fulfillment(of: [finalExp], timeout: 4.0)
            ws.close()
            XCTAssertTrue(staleHits.all().isEmpty, "stale callbacks leaked: \(staleHits.all())")
        }
    }
}
#endif
