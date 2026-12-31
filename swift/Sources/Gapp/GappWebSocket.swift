import Foundation
import SwiftProtobuf

/// Connection state of `GappWebSocket`.
public enum GappWebSocketState: Sendable, Equatable {
    case connecting
    case open
    case reconnecting
    case closed
}

#if !canImport(FoundationNetworking)
/// Typed binary-protobuf WebSocket client over `URLSessionWebSocketTask`.
/// Authenticates via `Authorization: Bearer <token>` on the upgrade request (never in the URL),
/// enforces handshake + heartbeat deadlines, jittered reconnect budgets, and strict generation isolation.
public final class GappWebSocket<
    In: SwiftProtobuf.Message & Sendable,
    Out: SwiftProtobuf.Message & Sendable
>: @unchecked Sendable {
    public let url: URL
    public let handshakeTimeoutMs: Int
    public let pingIntervalMs: Int
    public let pingTimeoutMs: Int
    public let autoReconnect: Bool
    public let maxReconnectAttempts: Int?
    public let backoffMs: Int
    public let maxBackoffMs: Int
    public let jitter: Double

    private let session: URLSession
    private let authToken: (@Sendable () async throws -> String?)?
    private let headersProvider: (@Sendable () async throws -> [String: String])?
    private let shouldReconnectClose: (@Sendable (URLSessionWebSocketTask.CloseCode) -> Bool)?
    private let initialMessage: Out?
    private let onOpenCallback: (@Sendable (GappWebSocket<In, Out>, Bool) -> Void)?
    private let onMessageCallback: (@Sendable (GappWebSocket<In, Out>, In) -> Void)?
    private let onCloseCallback: (@Sendable (GappWebSocket<In, Out>, URLSessionWebSocketTask.CloseCode, String?) -> Void)?
    private let onStateChangeCallback: (@Sendable (GappWebSocket<In, Out>, GappWebSocketState) -> Void)?
    private let onErrorCallback: (@Sendable (GappWebSocket<In, Out>, Error) -> Void)?
    private let onUnauthorized: (@Sendable (GappRpcError) async -> Void)?
    private let onStoreMessage: (@Sendable (In) -> Void)?

    private struct State {
        var generation: UInt64 = 0
        var task: URLSessionWebSocketTask?
        var loopTask: Task<Void, Never>?
        var pingTask: Task<Void, Never>?
        var pingTaskGen: UInt64 = 0
        var status: GappWebSocketState = .closed

        mutating func reset(status next: GappWebSocketState) -> (UInt64, URLSessionWebSocketTask?, Task<Void, Never>?, Task<Void, Never>?) {
            generation &+= 1
            let old = (generation, task, loopTask, pingTask)
            task = nil
            loopTask = nil
            pingTask = nil
            pingTaskGen = 0
            status = next
            return old
        }
    }

    private let lock = NSLock()
    private var inner = State()

    public init(
        url: URL,
        authToken: (@Sendable () async throws -> String?)? = nil,
        headers: (@Sendable () async throws -> [String: String])? = nil,
        initialMessage: Out? = nil,
        handshakeTimeoutMs: Int = 10_000,
        pingIntervalMs: Int = 15_000,
        pingTimeoutMs: Int = 4_000,
        reconnect: Bool = true,
        maxReconnectAttempts: Int? = nil,
        backoffMs: Int = 500,
        maxBackoffMs: Int = 15_000,
        jitter: Double = 0.5,
        shouldReconnect: (@Sendable (URLSessionWebSocketTask.CloseCode) -> Bool)? = nil,
        session: URLSession = .shared,
        onOpen: (@Sendable (GappWebSocket<In, Out>, Bool) -> Void)? = nil,
        onMessage: (@Sendable (GappWebSocket<In, Out>, In) -> Void)? = nil,
        onClose: (@Sendable (GappWebSocket<In, Out>, URLSessionWebSocketTask.CloseCode, String?) -> Void)? = nil,
        onStateChange: (@Sendable (GappWebSocket<In, Out>, GappWebSocketState) -> Void)? = nil,
        onError: (@Sendable (GappWebSocket<In, Out>, Error) -> Void)? = nil,
        onUnauthorized: (@Sendable (GappRpcError) async -> Void)? = nil,
        onStoreMessage: (@Sendable (In) -> Void)? = nil
    ) {
        self.url = url
        self.authToken = authToken
        self.headersProvider = headers
        self.initialMessage = initialMessage
        self.handshakeTimeoutMs = handshakeTimeoutMs
        self.pingIntervalMs = pingIntervalMs
        self.pingTimeoutMs = pingTimeoutMs
        self.autoReconnect = reconnect
        self.maxReconnectAttempts = maxReconnectAttempts
        self.backoffMs = backoffMs
        self.maxBackoffMs = maxBackoffMs
        self.jitter = min(1.0, max(0.0, jitter))
        self.shouldReconnectClose = shouldReconnect
        self.session = session
        self.onOpenCallback = onOpen
        self.onMessageCallback = onMessage
        self.onCloseCallback = onClose
        self.onStateChangeCallback = onStateChange
        self.onErrorCallback = onError
        self.onUnauthorized = onUnauthorized
        self.onStoreMessage = onStoreMessage
    }

    public var state: GappWebSocketState { withLock { $0.status } }

    /// Starts a fresh logical connection (`reconnected` resets to `false`).
    public func connect() {
        startConnection(preserveSession: false)
    }

    /// Immediately reconnects the current logical session, preserving `reconnected == true` on the next `onOpen`.
    public func reconnect() {
        startConnection(preserveSession: true)
    }

    private func startConnection(preserveSession: Bool) {
        let onOpen = self.onOpenCallback
        let onMessage = self.onMessageCallback
        let onClose = self.onCloseCallback
        let onStateChange = self.onStateChangeCallback
        let onError = self.onErrorCallback
        let initialStatus: GappWebSocketState = preserveSession ? .reconnecting : .connecting
        let (gen, oldWs, oldLoop, oldPing, changed) = withLock { s -> (UInt64, URLSessionWebSocketTask?, Task<Void, Never>?, Task<Void, Never>?, Bool) in
            let prevStatus = s.status
            let (g, w, l, p) = s.reset(status: initialStatus)
            return (g, w, l, p, prevStatus != initialStatus)
        }
        oldPing?.cancel()
        oldLoop?.cancel()
        oldWs?.cancel(with: .normalClosure, reason: nil)
        if changed { onStateChange?(self, initialStatus) }

        let runner = Task { [weak self] in
            guard let self else { return }
            var attempt = 0
            var hasOpenedOnce = preserveSession

            while !Task.isCancelled && self.isCurrent(gen) {
                let ws: URLSessionWebSocketTask
                do {
                    ws = try await gappWithDeadline(TimeInterval(self.handshakeTimeoutMs) / 1000.0) {
                        try Task.checkCancellation()
                        var r = URLRequest(url: self.url)
                        r.setValue("gapp", forHTTPHeaderField: "Sec-WebSocket-Protocol")
                        if let headersProvider = self.headersProvider {
                            for (k, v) in try await headersProvider() {
                                r.setValue(v, forHTTPHeaderField: k)
                            }
                        }
                        try Task.checkCancellation()
                        if let authToken = self.authToken,
                           let token = try await authToken(), !token.isEmpty
                        {
                            r.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
                        }
                        try Task.checkCancellation()
                        guard self.isCurrent(gen) else { throw CancellationError() }

                        let socket = self.session.webSocketTask(with: r)
                        let openDelegate = WebSocketOpenDelegate()
                        socket.delegate = openDelegate
                        self.withLock { if $0.generation == gen { $0.task = socket } }
                        socket.resume()
                        do {
                            try await withTaskCancellationHandler {
                                try await openDelegate.wait()
                            } onCancel: {
                                socket.cancel(with: .goingAway, reason: nil)
                                openDelegate.finish(.failure(CancellationError()))
                            }
                            return socket
                        } catch {
                            let httpStatus = (error as? HandshakeFailure)?.httpStatus
                                ?? (socket.response as? HTTPURLResponse)?.statusCode
                            socket.cancel(with: .goingAway, reason: nil)
                            self.withLock { if $0.task === socket { $0.task = nil } }
                            throw (error as? HandshakeFailure) ?? HandshakeFailure(underlying: error, httpStatus: httpStatus)
                        }
                    }
                } catch {
                    let failure = error as? HandshakeFailure
                    if self.isCurrent(gen) { onError?(self, failure?.underlying ?? error) }
                    if failure?.httpStatus == 401, self.isCurrent(gen), let onUnauthorized = self.onUnauthorized {
                        let err = GappRpcError(
                            code: .unauthenticated,
                            message: (failure?.underlying ?? error).localizedDescription,
                            httpStatus: 401
                        )
                        await onUnauthorized(err)
                    }
                    if failure?.httpStatus == 401 || failure?.httpStatus == 403 || !self.canRetry(attempt: attempt, gen: gen) {
                        break
                    }
                    self.transition(.reconnecting, gen: gen, notify: onStateChange)
                    await self.sleepBackoff(attempt: attempt)
                    attempt += 1
                    continue
                }

                guard self.isCurrent(gen) else {
                    ws.cancel(with: .normalClosure, reason: nil)
                    self.withLock { if $0.task === ws { $0.task = nil } }
                    break
                }

                let reconnected = hasOpenedOnce
                hasOpenedOnce = true
                attempt = 0
                self.transition(.open, gen: gen, notify: onStateChange)
                if let initial = self.initialMessage {
                    do {
                        try await ws.send(.data(try initial.serializedData()))
                    } catch {
                        if self.isCurrent(gen) { onError?(self, error) }
                        ws.cancel(with: .goingAway, reason: nil)
                        continue
                    }
                }
                onOpen?(self, reconnected)
                self.startPinging(ws, gen: gen)

                var receivedClose = false
                while !Task.isCancelled && self.isCurrent(gen) {
                    do {
                        let frame = try await ws.receive()
                        guard self.isCurrent(gen) else { break }
                        if case let .data(data) = frame {
                            do {
                                let msg = try In(serializedBytes: data)
                                if self.isCurrent(gen) {
                                    self.onStoreMessage?(msg)
                                    onMessage?(self, msg)
                                }
                            } catch {
                                if self.isCurrent(gen) { onError?(self, error) }
                            }
                        }
                    } catch {
                        if self.isCurrent(gen) {
                            let code = ws.closeCode
                            if code != .invalid {
                                receivedClose = true
                                let reason = ws.closeReason.flatMap { String(data: $0, encoding: .utf8) }
                                onClose?(self, code, reason)
                                if code.rawValue == 4401, let onUnauthorized = self.onUnauthorized {
                                    let err = GappRpcError(
                                        code: .unauthenticated,
                                        message: reason?.isEmpty == false ? reason! : "WebSocket unauthorized",
                                        httpStatus: 401
                                    )
                                    await onUnauthorized(err)
                                }
                            } else {
                                onError?(self, error)
                            }
                        }
                        break
                    }
                }

                self.stopPinging(gen: gen)
                let closeCode = ws.closeCode
                self.withLock { if $0.task === ws { $0.task = nil } }

                guard self.isCurrent(gen) else { break }
                let allowReconnect = receivedClose
                    ? (self.shouldReconnectClose?(closeCode) ?? Self.isDefaultRetryable(closeCode))
                    : true
                if !allowReconnect || !self.canRetry(attempt: attempt, gen: gen) {
                    break
                }
                self.transition(.reconnecting, gen: gen, notify: onStateChange)
                await self.sleepBackoff(attempt: attempt)
                attempt += 1
            }

            self.transition(.closed, gen: gen, notify: onStateChange)
        }

        let cancelRunner = withLock { s -> Bool in
            if s.generation == gen { s.loopTask = runner; return false }
            return true
        }
        if cancelRunner { runner.cancel() }
    }

    public func send(_ message: Out) async throws {
        guard let ws = withLock({ $0.task }) else {
            throw URLError(.notConnectedToInternet)
        }
        try await ws.send(.data(try message.serializedData()))
    }

    /// Probes the active connection with a `pingTimeoutMs` deadline (useful on foreground resume or network change).
    public func probe() {
        guard let ws = withLock({ $0.task }) else { return }
        let timeoutSec = TimeInterval(pingTimeoutMs > 0 ? pingTimeoutMs : 4_000) / 1000.0
        Task { [weak self] in
            guard let self else { return }
            do { try await self.sendPingWithDeadline(ws, timeout: timeoutSec) }
            catch { ws.cancel(with: .goingAway, reason: nil) }
        }
    }

    public func close(code: URLSessionWebSocketTask.CloseCode = .normalClosure) {
        let (_, ws, loop, ping) = withLock { $0.reset(status: .closed) }
        ping?.cancel()
        loop?.cancel()
        ws?.cancel(with: code, reason: nil)
    }

    private func withLock<R>(_ body: (inout State) -> R) -> R {
        lock.lock()
        defer { lock.unlock() }
        return body(&inner)
    }

    private func isCurrent(_ gen: UInt64) -> Bool { withLock { $0.generation == gen } }

    private func transition(_ next: GappWebSocketState, gen: UInt64, notify: (@Sendable (GappWebSocket<In, Out>, GappWebSocketState) -> Void)?) {
        let changed = withLock { s -> Bool in
            guard s.generation == gen, s.status != next else { return false }
            s.status = next
            return true
        }
        if changed { notify?(self, next) }
    }

    private func canRetry(attempt: Int, gen: UInt64) -> Bool {
        guard autoReconnect && isCurrent(gen) else { return false }
        return maxReconnectAttempts.map { attempt < $0 } ?? true
    }

    private func sleepBackoff(attempt: Int) async {
        var a = 1.0
        var b = 2.0
        let base = Double(max(1, backoffMs))
        let maxCap = Double(max(1, maxBackoffMs))
        for _ in 0 ..< attempt where a * base < maxCap {
            let next = a + b
            a = b
            b = next
        }
        let capMs = min(maxCap, a * base)
        let delayMs = max(1.0, capMs * (1.0 - jitter + Double.random(in: 0.0 ... 1.0) * jitter))
        try? await Task.sleep(nanoseconds: UInt64(delayMs * 1_000_000))
    }

    private static func isDefaultRetryable(_ code: URLSessionWebSocketTask.CloseCode) -> Bool {
        if code == .normalClosure || code == .policyViolation { return false }
        let raw = code.rawValue
        return raw != 4400 && raw != 4401 && raw != 4403 && raw != 4404 && !(4000 ... 4099).contains(raw)
    }

    private func startPinging(_ ws: URLSessionWebSocketTask, gen: UInt64) {
        guard pingIntervalMs > 0 else { return }
        let intervalNs = UInt64(pingIntervalMs) * 1_000_000
        let deadlineSec = TimeInterval(pingTimeoutMs > 0 ? pingTimeoutMs : 4_000) / 1000.0
        let p = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: intervalNs)
                guard let self, !Task.isCancelled, self.isCurrent(gen) else { break }
                do { try await self.sendPingWithDeadline(ws, timeout: deadlineSec) }
                catch { ws.cancel(with: .goingAway, reason: nil); break }
            }
        }
        let old = withLock { s -> Task<Void, Never>? in
            guard s.generation == gen else { return p }
            let prev = s.pingTask
            s.pingTask = p
            s.pingTaskGen = gen
            return prev
        }
        old?.cancel()
    }

    private func stopPinging(gen: UInt64) {
        let old = withLock { s -> Task<Void, Never>? in
            guard s.pingTaskGen == gen else { return nil }
            let prev = s.pingTask
            s.pingTask = nil
            s.pingTaskGen = 0
            return prev
        }
        old?.cancel()
    }

    private func sendPingWithDeadline(_ ws: URLSessionWebSocketTask, timeout: TimeInterval) async throws {
        try await gappWithDeadline(timeout) {
            try await withTaskCancellationHandler {
                try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                    ws.sendPing { err in
                        if let err { cont.resume(throwing: err) }
                        else { cont.resume() }
                    }
                }
            } onCancel: {
                ws.cancel(with: .goingAway, reason: nil)
            }
        }
    }
}

private struct HandshakeFailure: Error {
    let underlying: Error
    let httpStatus: Int?
}

private final class WebSocketOpenDelegate: NSObject, URLSessionWebSocketDelegate, @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<Void, Error>?
    private var earlyResult: Result<Void, Error>?
    private var settled = false

    func wait() async throws {
        try await withCheckedThrowingContinuation { cont in
            lock.lock()
            if let early = earlyResult {
                earlyResult = nil
                settled = true
                lock.unlock()
                cont.resume(with: early)
                return
            }
            continuation = cont
            lock.unlock()
        }
    }

    func finish(_ result: Result<Void, Error>) {
        lock.lock()
        if settled { lock.unlock(); return }
        settled = true
        let cont = continuation
        continuation = nil
        if cont == nil { earlyResult = result }
        lock.unlock()
        cont?.resume(with: result)
    }

    func urlSession(_ session: URLSession, webSocketTask: URLSessionWebSocketTask, didOpenWithProtocol protocol: String?) {
        finish(.success(()))
    }

    func urlSession(_ session: URLSession, task: URLSessionTask, didCompleteWithError error: Error?) {
        let status = (task.response as? HTTPURLResponse)?.statusCode
        finish(.failure(HandshakeFailure(underlying: error ?? URLError(.badServerResponse), httpStatus: status)))
    }
}
#endif
