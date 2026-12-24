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
    public let handshakeTimeout: TimeInterval
    public let pingInterval: TimeInterval
    public let pingTimeout: TimeInterval
    public let reconnect: Bool
    public let maxReconnectAttempts: Int?
    public let initialReconnectDelay: TimeInterval
    public let maxReconnectDelay: TimeInterval

    private let session: URLSession
    private let tokenProvider: (@Sendable () async throws -> String?)?
    private let headersProvider: (@Sendable () async throws -> [String: String])?
    private let shouldReconnectClose: (@Sendable (URLSessionWebSocketTask.CloseCode) -> Bool)?

    private let lock = NSLock()
    private var generation: UInt64 = 0
    private var task: URLSessionWebSocketTask?
    private var loopTask: Task<Void, Never>?
    private var pingTask: Task<Void, Never>?
    private var pingTaskGen: UInt64 = 0
    private var currentState: GappWebSocketState = .closed

    public init(
        url: URL,
        tokenProvider: (@Sendable () async throws -> String?)? = nil,
        headers: (@Sendable () async throws -> [String: String])? = nil,
        handshakeTimeout: TimeInterval = 10,
        pingInterval: TimeInterval = 15,
        pingTimeout: TimeInterval = 4,
        reconnect: Bool = true,
        maxReconnectAttempts: Int? = nil,
        initialReconnectDelay: TimeInterval = 0.5,
        maxReconnectDelay: TimeInterval = 15,
        shouldReconnect: (@Sendable (URLSessionWebSocketTask.CloseCode) -> Bool)? = nil,
        session: URLSession = .shared
    ) {
        self.url = url
        self.tokenProvider = tokenProvider
        self.headersProvider = headers
        self.handshakeTimeout = handshakeTimeout
        self.pingInterval = pingInterval
        self.pingTimeout = pingTimeout
        self.reconnect = reconnect
        self.maxReconnectAttempts = maxReconnectAttempts
        self.initialReconnectDelay = initialReconnectDelay
        self.maxReconnectDelay = maxReconnectDelay
        self.shouldReconnectClose = shouldReconnect
        self.session = session
    }

    public var state: GappWebSocketState {
        lock.lock()
        defer { lock.unlock() }
        return currentState
    }

    public func connect(
        onMessage: @escaping @Sendable (In) -> Void,
        onOpen: (@Sendable (Bool) -> Void)? = nil,
        onClose: (@Sendable (URLSessionWebSocketTask.CloseCode, String?) -> Void)? = nil,
        onStateChange: (@Sendable (GappWebSocketState) -> Void)? = nil,
        onError: (@Sendable (Error) -> Void)? = nil
    ) {
        let gen = beginGeneration()
        updateState(.connecting, gen: gen, notify: onStateChange)

        let runner = Task { [weak self] in
            guard let self else { return }
            var attempt = 0
            var hasOpenedOnce = false

            while !Task.isCancelled && self.isCurrent(gen) {
                // Single absolute handshake deadline covering headers, tokenProvider, upgrade, and initial ping
                let ws: URLSessionWebSocketTask
                do {
                    ws = try await gappWithDeadline(self.handshakeTimeout) {
                        try Task.checkCancellation()
                        var r = URLRequest(url: self.url)
                        r.setValue("gapp", forHTTPHeaderField: "Sec-WebSocket-Protocol")
                        if let headersProvider = self.headersProvider {
                            for (k, v) in try await headersProvider() {
                                r.setValue(v, forHTTPHeaderField: k)
                            }
                        }
                        try Task.checkCancellation()
                        if let tokenProvider = self.tokenProvider,
                           let token = try await tokenProvider(), !token.isEmpty
                        {
                            r.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
                        }
                        try Task.checkCancellation()
                        guard self.isCurrent(gen) else { throw CancellationError() }

                        let socket = self.session.webSocketTask(with: r)
                        let openDelegate = WebSocketOpenDelegate()
                        socket.delegate = openDelegate
                        self.setActiveTask(socket, gen: gen)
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
                            self.clearActiveTask(socket)
                            if let hf = error as? HandshakeFailure {
                                throw hf
                            }
                            throw HandshakeFailure(underlying: error, httpStatus: httpStatus)
                        }
                    }
                } catch {
                    let failure = error as? HandshakeFailure
                    let underlying = failure?.underlying ?? error
                    let httpStatus = failure?.httpStatus
                    if self.isCurrent(gen) { onError?(underlying) }
                    // Auth rejections (401/403) during upgrade are terminal — do not spin forever
                    if httpStatus == 401 || httpStatus == 403 || !self.canRetry(attempt: attempt, gen: gen) {
                        break
                    }
                    self.updateState(.reconnecting, gen: gen, notify: onStateChange)
                    await self.sleepBackoff(attempt: attempt)
                    attempt += 1
                    continue
                }

                guard self.isCurrent(gen) else {
                    ws.cancel(with: .normalClosure, reason: nil)
                    self.clearActiveTask(ws)
                    break
                }

                let reconnected = hasOpenedOnce
                hasOpenedOnce = true
                attempt = 0
                self.updateState(.open, gen: gen, notify: onStateChange)
                onOpen?(reconnected)
                self.startPinging(ws, gen: gen)

                var receivedClose = false
                while !Task.isCancelled && self.isCurrent(gen) {
                    do {
                        let frame = try await ws.receive()
                        guard self.isCurrent(gen) else { break }
                        switch frame {
                        case let .data(data):
                            do {
                                let msg = try In(serializedBytes: data)
                                if self.isCurrent(gen) { onMessage(msg) }
                            } catch {
                                if self.isCurrent(gen) { onError?(error) }
                            }
                        case .string:
                            continue
                        @unknown default:
                            continue
                        }
                    } catch {
                        if self.isCurrent(gen) {
                            let code = ws.closeCode
                            let reason = ws.closeReason.flatMap { String(data: $0, encoding: .utf8) }
                            if code != .invalid {
                                receivedClose = true
                                onClose?(code, reason)
                            } else {
                                onError?(error)
                            }
                        }
                        break
                    }
                }

                self.stopPinging(gen: gen)
                let closeCode = ws.closeCode
                self.clearActiveTask(ws)

                guard self.isCurrent(gen) else { break }
                let allowReconnect = receivedClose
                    ? (self.shouldReconnectClose?(closeCode) ?? Self.isDefaultRetryable(closeCode))
                    : true
                if !allowReconnect || !self.canRetry(attempt: attempt, gen: gen) {
                    break
                }
                self.updateState(.reconnecting, gen: gen, notify: onStateChange)
                await self.sleepBackoff(attempt: attempt)
                attempt += 1
            }

            self.updateState(.closed, gen: gen, notify: onStateChange)
        }

        lock.lock()
        if generation == gen {
            loopTask = runner
        } else {
            runner.cancel()
        }
        lock.unlock()
    }

    public func send(_ message: Out) async throws {
        guard let ws = activeTask() else {
            throw URLError(.notConnectedToInternet)
        }
        let data = try message.serializedData()
        try await ws.send(.data(data))
    }

    /// Probes the active connection with a `pingTimeout` deadline (useful on foreground resume or network change).
    public func probe() {
        guard let ws = activeTask() else { return }
        let timeout = pingTimeout > 0 ? pingTimeout : 4
        Task { [weak self] in
            guard let self else { return }
            do {
                try await self.sendPingWithDeadline(ws, timeout: timeout)
            } catch {
                ws.cancel(with: .goingAway, reason: nil)
            }
        }
    }

    public func close(code: URLSessionWebSocketTask.CloseCode = .normalClosure) {
        lock.lock()
        generation &+= 1
        let ws = task
        task = nil
        let loop = loopTask
        loopTask = nil
        let ping = pingTask
        pingTask = nil
        pingTaskGen = 0
        currentState = .closed
        lock.unlock()

        ping?.cancel()
        loop?.cancel()
        ws?.cancel(with: code, reason: nil)
    }

    private static func isDefaultRetryable(_ code: URLSessionWebSocketTask.CloseCode) -> Bool {
        switch code {
        case .normalClosure, .policyViolation:
            return false
        default:
            let raw = code.rawValue
            if raw == 4401 || raw == 4403 || (4000 ... 4099).contains(raw) {
                return false
            }
            return true
        }
    }

    private func beginGeneration() -> UInt64 {
        lock.lock()
        generation &+= 1
        let gen = generation
        let oldWs = task
        task = nil
        let oldLoop = loopTask
        loopTask = nil
        let oldPing = pingTask
        pingTask = nil
        pingTaskGen = 0
        lock.unlock()

        oldPing?.cancel()
        oldLoop?.cancel()
        oldWs?.cancel(with: .normalClosure, reason: nil)
        return gen
    }

    private func isCurrent(_ gen: UInt64) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return generation == gen
    }

    private func canRetry(attempt: Int, gen: UInt64) -> Bool {
        guard reconnect && isCurrent(gen) else { return false }
        if let max = maxReconnectAttempts, attempt >= max { return false }
        return true
    }

    private func sleepBackoff(attempt: Int) async {
        let cap = min(maxReconnectDelay, initialReconnectDelay * pow(2.0, Double(attempt)))
        let jittered = max(0.01, cap * (0.5 + Double.random(in: 0.0 ... 0.5)))
        try? await Task.sleep(nanoseconds: UInt64(jittered * 1_000_000_000))
    }

    private func activeTask() -> URLSessionWebSocketTask? {
        lock.lock()
        defer { lock.unlock() }
        return task
    }

    private func setActiveTask(_ ws: URLSessionWebSocketTask, gen: UInt64) {
        lock.lock()
        if generation == gen { task = ws }
        lock.unlock()
    }

    private func clearActiveTask(_ ws: URLSessionWebSocketTask) {
        lock.lock()
        if task === ws { task = nil }
        lock.unlock()
    }

    private func updateState(
        _ next: GappWebSocketState,
        gen: UInt64,
        notify: (@Sendable (GappWebSocketState) -> Void)?
    ) {
        lock.lock()
        guard generation == gen else {
            lock.unlock()
            return
        }
        let changed = currentState != next
        currentState = next
        lock.unlock()
        if changed { notify?(next) }
    }

    private func startPinging(_ ws: URLSessionWebSocketTask, gen: UInt64) {
        guard pingInterval > 0 else { return }
        let intervalNs = UInt64(pingInterval * 1_000_000_000)
        let deadline = pingTimeout > 0 ? pingTimeout : 4
        let p = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: intervalNs)
                guard let self, !Task.isCancelled, self.isCurrent(gen) else { break }
                do {
                    try await self.sendPingWithDeadline(ws, timeout: deadline)
                } catch {
                    ws.cancel(with: .goingAway, reason: nil)
                    break
                }
            }
        }
        lock.lock()
        if generation == gen {
            let old = pingTask
            pingTask = p
            pingTaskGen = gen
            lock.unlock()
            old?.cancel()
        } else {
            lock.unlock()
            p.cancel()
        }
    }

    private func stopPinging(gen: UInt64) {
        lock.lock()
        guard pingTaskGen == gen else {
            lock.unlock()
            return
        }
        let p = pingTask
        pingTask = nil
        pingTaskGen = 0
        lock.unlock()
        p?.cancel()
    }

    private func sendPingWithDeadline(_ ws: URLSessionWebSocketTask, timeout: TimeInterval) async throws {
        try await gappWithDeadline(timeout) {
            try await withTaskCancellationHandler {
                try await Self.rawSendPing(ws)
            } onCancel: {
                ws.cancel(with: .goingAway, reason: nil)
            }
        }
    }

    private static func rawSendPing(_ ws: URLSessionWebSocketTask) async throws {
        try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
            ws.sendPing { err in
                if let err { cont.resume(throwing: err) }
                else { cont.resume() }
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
        if settled {
            lock.unlock()
            return
        }
        settled = true
        let cont = continuation
        continuation = nil
        if cont == nil {
            earlyResult = result
        }
        lock.unlock()
        cont?.resume(with: result)
    }

    func urlSession(
        _ session: URLSession,
        webSocketTask: URLSessionWebSocketTask,
        didOpenWithProtocol protocol: String?
    ) {
        finish(.success(()))
    }

    func urlSession(
        _ session: URLSession,
        task: URLSessionTask,
        didCompleteWithError error: Error?
    ) {
        let httpStatus = (task.response as? HTTPURLResponse)?.statusCode
        let err = error ?? URLError(.badServerResponse)
        finish(.failure(HandshakeFailure(underlying: err, httpStatus: httpStatus)))
    }
}
#endif
