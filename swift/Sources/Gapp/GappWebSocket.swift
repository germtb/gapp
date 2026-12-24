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
/// Typed binary-protobuf WebSocket client using native `URLSessionWebSocketTask`.
/// Authenticates via `Authorization: Bearer <token>` on the upgrade request (never in the URL).
public final class GappWebSocket<
    In: SwiftProtobuf.Message & Sendable,
    Out: SwiftProtobuf.Message & Sendable
>: @unchecked Sendable {
    public let url: URL
    public let pingInterval: TimeInterval
    public let reconnect: Bool
    public let initialReconnectDelay: TimeInterval
    public let maxReconnectDelay: TimeInterval

    private let session: URLSession
    private let tokenProvider: (@Sendable () async -> String?)?
    private let headersProvider: (@Sendable () async -> [String: String])?

    private let lock = NSLock()
    private var task: URLSessionWebSocketTask?
    private var loopTask: Task<Void, Never>?
    private var pingTask: Task<Void, Never>?
    private var intentionalClose = false
    private var currentState: GappWebSocketState = .closed

    public init(
        url: URL,
        tokenProvider: (@Sendable () async -> String?)? = nil,
        headers: (@Sendable () async -> [String: String])? = nil,
        pingInterval: TimeInterval = 15,
        reconnect: Bool = true,
        initialReconnectDelay: TimeInterval = 0.5,
        maxReconnectDelay: TimeInterval = 15,
        session: URLSession = .shared
    ) {
        self.url = url
        self.tokenProvider = tokenProvider
        self.headersProvider = headers
        self.pingInterval = pingInterval
        self.reconnect = reconnect
        self.initialReconnectDelay = initialReconnectDelay
        self.maxReconnectDelay = maxReconnectDelay
        self.session = session
    }

    public var state: GappWebSocketState {
        lock.lock()
        defer { lock.unlock() }
        return currentState
    }

    public func connect(
        onMessage: @escaping @Sendable (In) -> Void,
        onStateChange: (@Sendable (GappWebSocketState) -> Void)? = nil,
        onError: (@Sendable (Error) -> Void)? = nil
    ) {
        close()
        lock.lock()
        intentionalClose = false
        currentState = .connecting
        lock.unlock()
        onStateChange?(.connecting)

        let runner = Task { [weak self] in
            guard let self else { return }
            var attempt = 0
            while !Task.isCancelled {
                if self.isClosedIntentionally() { break }

                var req = URLRequest(url: self.url)
                req.setValue("gapp", forHTTPHeaderField: "Sec-WebSocket-Protocol")
                if let headersProvider = self.headersProvider {
                    for (k, v) in await headersProvider() {
                        req.setValue(v, forHTTPHeaderField: k)
                    }
                }
                if let tokenProvider = self.tokenProvider, let token = await tokenProvider(), !token.isEmpty {
                    req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
                }

                if Task.isCancelled || self.isClosedIntentionally() { break }

                let ws = self.session.webSocketTask(with: req)
                self.setActiveTask(ws)
                ws.resume()

                // Verify handshake succeeded with an initial ping before marking open
                do {
                    try await self.sendPing(ws)
                } catch {
                    ws.cancel(with: .goingAway, reason: nil)
                    self.clearActiveTask(ifSameAs: ws)
                    onError?(error)
                    if !self.reconnect || self.isClosedIntentionally() { break }
                    self.updateState(.reconnecting, notify: onStateChange)
                    let delay = min(self.maxReconnectDelay, self.initialReconnectDelay * pow(2.0, Double(attempt)))
                    attempt += 1
                    try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
                    continue
                }

                attempt = 0
                self.updateState(.open, notify: onStateChange)
                self.startPinging(ws)

                while !Task.isCancelled && !self.isClosedIntentionally() {
                    do {
                        let frame = try await ws.receive()
                        switch frame {
                        case let .data(data):
                            do {
                                let msg = try In(serializedBytes: data)
                                onMessage(msg)
                            } catch {
                                onError?(error)
                            }
                        case .string:
                            continue
                        @unknown default:
                            continue
                        }
                    } catch {
                        if !self.isClosedIntentionally() {
                            onError?(error)
                        }
                        break
                    }
                }

                self.stopPinging()
                self.clearActiveTask(ifSameAs: ws)
                if !self.reconnect || self.isClosedIntentionally() { break }
                self.updateState(.reconnecting, notify: onStateChange)
                let delay = min(self.maxReconnectDelay, self.initialReconnectDelay * pow(2.0, Double(attempt)))
                attempt += 1
                try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
            }
            self.updateState(.closed, notify: onStateChange)
        }

        lock.lock()
        loopTask = runner
        lock.unlock()
    }

    public func send(_ message: Out) async throws {
        guard let ws = activeTask() else {
            throw URLError(.notConnectedToInternet)
        }
        let data = try message.serializedData()
        try await ws.send(.data(data))
    }

    public func close(code: URLSessionWebSocketTask.CloseCode = .normalClosure) {
        lock.lock()
        intentionalClose = true
        let ws = task
        task = nil
        let loop = loopTask
        loopTask = nil
        let ping = pingTask
        pingTask = nil
        currentState = .closed
        lock.unlock()

        ping?.cancel()
        loop?.cancel()
        ws?.cancel(with: code, reason: nil)
    }

    private func isClosedIntentionally() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return intentionalClose
    }

    private func activeTask() -> URLSessionWebSocketTask? {
        lock.lock()
        defer { lock.unlock() }
        return task
    }

    private func setActiveTask(_ ws: URLSessionWebSocketTask) {
        lock.lock()
        task = ws
        lock.unlock()
    }

    private func clearActiveTask(ifSameAs ws: URLSessionWebSocketTask) {
        lock.lock()
        if task === ws { task = nil }
        lock.unlock()
    }

    private func updateState(_ next: GappWebSocketState, notify: (@Sendable (GappWebSocketState) -> Void)?) {
        lock.lock()
        let changed = currentState != next
        currentState = next
        lock.unlock()
        if changed { notify?(next) }
    }

    private func startPinging(_ ws: URLSessionWebSocketTask) {
        guard pingInterval > 0 else { return }
        let intervalNs = UInt64(pingInterval * 1_000_000_000)
        let p = Task { [weak self] in
            while !Task.isCancelled {
                try? await Task.sleep(nanoseconds: intervalNs)
                guard let self, !Task.isCancelled, !self.isClosedIntentionally() else { break }
                do {
                    try await self.sendPing(ws)
                } catch {
                    ws.cancel(with: .goingAway, reason: nil)
                    break
                }
            }
        }
        lock.lock()
        pingTask?.cancel()
        pingTask = p
        lock.unlock()
    }

    private func stopPinging() {
        lock.lock()
        let p = pingTask
        pingTask = nil
        lock.unlock()
        p?.cancel()
    }

    private func sendPing(_ ws: URLSessionWebSocketTask) async throws {
        try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
            ws.sendPing { err in
                if let err {
                    cont.resume(throwing: err)
                } else {
                    cont.resume()
                }
            }
        }
    }
}
#endif
