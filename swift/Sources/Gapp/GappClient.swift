import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
#if canImport(Observation)
import Observation
#endif
import SwiftProtobuf

/// Typed RPC method descriptor carrying its protobuf request type for zero-cast loading predicates.
public struct GappMethod<Req: SwiftProtobuf.Message>: Sendable {
    public let wireName: String
    public init(_ wireName: String) {
        self.wireName = wireName
    }
}

/// Per-call overrides for `GappClient.call` (e.g. shorter bootstrap timeout or skipping auth on login).
public struct GappCallOptions: Sendable {
    public var timeoutMs: Int?
    public var skipAuth: Bool
    public var headers: [String: String]
    /// When true, suppresses dispatching stale out-of-order responses for the same method to registered stores.
    public var latestOnly: Bool

    public init(
        timeoutMs: Int? = nil,
        skipAuth: Bool = false,
        headers: [String: String] = [:],
        latestOnly: Bool = false
    ) {
        self.timeoutMs = timeoutMs
        self.skipAuth = skipAuth
        self.headers = headers
        self.latestOnly = latestOnly
    }
}

/// Unary protobuf RPC client for gapp servers (`POST /rpc/<Service>/<Method>`).
public final class GappClient: @unchecked Sendable {
    #if canImport(Observation)
    private let _$observationRegistrar = ObservationRegistrar()
    #endif

    public let baseURL: URL
    public let rpcPath: String
    public let timeoutMs: Int

    private let session: URLSession
    private let authToken: (@Sendable () async -> String?)?
    private let headers: (@Sendable () async -> [String: String])?
    private let onUnauthorized: (@Sendable (GappRpcError) async -> Void)?

    private let storeLock = NSLock()
    private var stores: [any GappStoreProtocol] = []
    private var latestSeq: [String: UInt64] = [:]
    private var _nextPendingID: UInt64 = 0
    private var _pendingRequests: [String: [(UInt64, any SwiftProtobuf.Message)]] = [:]

    public init(
        baseURL: URL,
        rpcPath: String = "/rpc",
        timeoutMs: Int = 30_000,
        session: URLSession? = nil,
        authToken: (@Sendable () async -> String?)? = nil,
        headers: (@Sendable () async -> [String: String])? = nil,
        onUnauthorized: (@Sendable (GappRpcError) async -> Void)? = nil
    ) {
        self.baseURL = baseURL
        self.rpcPath = rpcPath
        self.timeoutMs = timeoutMs
        if let session {
            self.session = session
        } else {
            let cfg = URLSessionConfiguration.default
            if timeoutMs > 0 {
                cfg.timeoutIntervalForRequest = TimeInterval(timeoutMs) / 1000.0
            }
            self.session = URLSession(configuration: cfg)
        }
        self.authToken = authToken
        self.headers = headers
        self.onUnauthorized = onUnauthorized
    }

    /// Registers a `GappStore` to receive RPC lifecycle events from this client and returns it.
    @discardableResult
    public func register<S: GappStoreProtocol>(_ store: S) -> S {
        storeLock.lock()
        if !stores.contains(where: { $0 === store }) {
            stores.append(store)
        }
        storeLock.unlock()
        return store
    }

    /// Unregisters a previously registered store from this client.
    public func unregister(_ store: any GappStoreProtocol) {
        storeLock.lock()
        stores.removeAll { $0 === store }
        storeLock.unlock()
    }

    private func snapshotStores() -> [any GappStoreProtocol] {
        storeLock.lock()
        let copy = stores
        storeLock.unlock()
        return copy
    }

    private func nextMethodSeq(_ method: String) -> UInt64 {
        storeLock.lock()
        let next = (latestSeq[method] ?? 0) &+ 1
        latestSeq[method] = next
        storeLock.unlock()
        return next
    }

    private func isLatestSeq(_ method: String, seq: UInt64) -> Bool {
        storeLock.lock()
        let cur = latestSeq[method]
        storeLock.unlock()
        return cur == seq
    }

    private var loadingSnapshot: [String: [(UInt64, any SwiftProtobuf.Message)]] {
        #if canImport(Observation)
        _$observationRegistrar.access(self, keyPath: \.loadingSnapshot)
        #endif
        storeLock.lock()
        let copy = _pendingRequests
        storeLock.unlock()
        return copy
    }

    private func startPending(_ method: String, request: any SwiftProtobuf.Message) -> UInt64 {
        let id: UInt64 = {
            storeLock.lock()
            defer { storeLock.unlock() }
            _nextPendingID &+= 1
            let nextID = _nextPendingID
            _pendingRequests[method, default: []].append((nextID, request))
            return nextID
        }()
        #if canImport(Observation)
        _$observationRegistrar.withMutation(of: self, keyPath: \.loadingSnapshot) {}
        #endif
        return id
    }

    private func endPending(_ method: String, id: UInt64) {
        let removed: Bool = {
            storeLock.lock()
            defer { storeLock.unlock() }
            guard var list = _pendingRequests[method] else { return false }
            let before = list.count
            list.removeAll { $0.0 == id }
            if list.isEmpty {
                _pendingRequests.removeValue(forKey: method)
            } else {
                _pendingRequests[method] = list
            }
            return list.count != before
        }()
        if removed {
            #if canImport(Observation)
            _$observationRegistrar.withMutation(of: self, keyPath: \.loadingSnapshot) {}
            #endif
        }
    }

    /// Returns true while any RPC (or a specific `Service/Method`) on this client is in flight.
    public func isLoading(_ method: String? = nil) -> Bool {
        let active = loadingSnapshot
        if let method {
            return !(active[method]?.isEmpty ?? true)
        }
        return !active.isEmpty
    }

    /// Returns true while a typed `GappMethod<Req>` is in flight (optionally matching a request predicate).
    public func isLoading<Req: SwiftProtobuf.Message>(
        _ method: GappMethod<Req>,
        where predicate: ((Req) -> Bool)? = nil
    ) -> Bool {
        guard let list = loadingSnapshot[method.wireName], !list.isEmpty else { return false }
        guard let predicate else { return true }
        return list.contains { entry in
            guard let req = entry.1 as? Req else { return false }
            return predicate(req)
        }
    }

    /// Returns true while any RPC belonging to `service` (e.g. `"Tasks"`) is in flight.
    public func isServiceLoading(_ service: String) -> Bool {
        let prefix = service + "/"
        return loadingSnapshot.keys.contains { $0.hasPrefix(prefix) }
    }

    /// Calls a typed unary protobuf RPC method (e.g. `"Decks/SaveDeck"`) and decodes the response message.
    public func call<Req: SwiftProtobuf.Message, Resp: SwiftProtobuf.Message>(
        _ method: String,
        request: Req,
        options: GappCallOptions = .init()
    ) async throws -> Resp {
        let seq = nextMethodSeq(method)
        let send = GappRpcSend(method: method, request: request)
        let pendingID = startPending(method, request: request)
        defer { endPending(method, id: pendingID) }

        let sendStores = snapshotStores()
        if !sendStores.isEmpty {
            await MainActor.run {
                for store in sendStores {
                    store.handleSendRpc(send)
                }
            }
        }

        do {
            let reqData = try request.serializedData()
            let respData = try await callRaw(method, body: reqData, options: options)
            let resp = try Resp(serializedBytes: respData)
            if !options.latestOnly || isLatestSeq(method, seq: seq) {
                let recvStores = snapshotStores()
                if !recvStores.isEmpty {
                    let event = GappRpcEvent(method: method, request: request, result: .success(resp))
                    await MainActor.run {
                        for store in recvStores {
                            store.handleRpc(event)
                        }
                    }
                }
            }
            return resp
        } catch {
            let isCancelled = (error is CancellationError) || ((error as? URLError)?.code == .cancelled)
            let recvStores = snapshotStores()
            if !recvStores.isEmpty {
                if isCancelled {
                    await MainActor.run {
                        for store in recvStores {
                            store.handleCancelRpc(send)
                        }
                    }
                } else if !options.latestOnly || isLatestSeq(method, seq: seq) {
                    let event = GappRpcEvent(method: method, request: request, result: .failure(error))
                    await MainActor.run {
                        for store in recvStores {
                            store.handleRpc(event)
                        }
                    }
                }
            }
            throw error
        }
    }

    /// Sends raw serialized protobuf bytes to an RPC method and returns raw response bytes.
    /// The timeout covers the entire call, including async `headers` and `authToken`.
    public func callRaw(
        _ method: String,
        body: Data = Data(),
        options: GappCallOptions = .init()
    ) async throws -> Data {
        let effectiveTimeoutMs = options.timeoutMs ?? timeoutMs
        let effectiveTimeout = effectiveTimeoutMs > 0 ? TimeInterval(effectiveTimeoutMs) / 1000.0 : 0
        let startedAt = effectiveTimeoutMs > 0 ? Date() : nil
        let endpoint = makeEndpointURL(method: method)

        let (data, response): (Data, URLResponse) = try await gappWithDeadline(effectiveTimeout) {
            try Task.checkCancellation()
            var req = URLRequest(url: endpoint)
            req.httpMethod = "POST"
            if effectiveTimeout > 0 {
                req.timeoutInterval = effectiveTimeout
            }
            req.httpBody = body

            if let headers = self.headers {
                for (k, v) in await headers() {
                    if options.skipAuth && k.lowercased() == "authorization" { continue }
                    req.setValue(v, forHTTPHeaderField: k)
                }
            }
            try Task.checkCancellation()

            if !options.skipAuth, let authToken = self.authToken,
               let token = await authToken(), !token.isEmpty
            {
                req.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
            }
            try Task.checkCancellation()

            for (k, v) in options.headers {
                req.setValue(v, forHTTPHeaderField: k)
            }
            req.setValue("application/x-protobuf", forHTTPHeaderField: "Content-Type")
            if let startedAt, effectiveTimeoutMs > 0, req.value(forHTTPHeaderField: "Gapp-Timeout-Ms") == nil {
                let remainingMs = max(1, Int(ceil((effectiveTimeout - Date().timeIntervalSince(startedAt)) * 1000)))
                req.setValue(String(remainingMs + 50), forHTTPHeaderField: "Gapp-Timeout-Ms")
            }

            return try await self.performRequest(req)
        }

        guard let http = response as? HTTPURLResponse else {
            throw GappRpcError(
                code: .unknown("INVALID_RESPONSE"),
                message: "Unexpected non-HTTP response",
                httpStatus: 0
            )
        }

        guard (200 ..< 300).contains(http.statusCode) else {
            let rpcErr = parseError(data: data, response: http)
            if !options.skipAuth && (http.statusCode == 401 || rpcErr.is(.unauthenticated)), let onUnauthorized {
                await onUnauthorized(rpcErr)
            }
            throw rpcErr
        }

        return data
    }

    private func performRequest(_ request: URLRequest) async throws -> (Data, URLResponse) {
        #if canImport(FoundationNetworking)
        let box = TaskBox()
        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { continuation in
                let task = session.dataTask(with: request) { data, response, error in
                    if let error {
                        continuation.resume(throwing: error)
                    } else if let data, let response {
                        continuation.resume(returning: (data, response))
                    } else {
                        continuation.resume(throwing: GappRpcError(
                            code: .unknown("INVALID_RESPONSE"),
                            message: "Empty response",
                            httpStatus: 0
                        ))
                    }
                }
                box.set(task)
                task.resume()
            }
        } onCancel: {
            box.cancel()
        }
        #else
        try await session.data(for: request)
        #endif
    }

    private func makeEndpointURL(method: String) -> URL {
        let trimmedBase = rpcPath.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        var url = baseURL
        if !trimmedBase.isEmpty {
            url = url.appendingPathComponent(trimmedBase)
        }
        for part in method.split(separator: "/") {
            url = url.appendingPathComponent(String(part))
        }
        return url
    }

    private struct ErrorEnvelope: Decodable {
        let code: String?
        let message: String?
        let details: [String: String]?
    }

    private func parseError(data: Data, response: HTTPURLResponse) -> GappRpcError {
        if let env = try? JSONDecoder().decode(ErrorEnvelope.self, from: data),
           let rawCode = env.code
        {
            return GappRpcError(
                code: GappErrorCode(rawValue: rawCode),
                message: env.message ?? "RPC failed (\(response.statusCode))",
                httpStatus: response.statusCode,
                details: env.details ?? [:]
            )
        }
        let text = String(data: data, encoding: .utf8)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return GappRpcError(
            code: .unknown("UNKNOWN"),
            message: text.isEmpty ? "HTTP \(response.statusCode)" : text,
            httpStatus: response.statusCode
        )
    }

    internal func emitStreamMessage(
        _ method: String,
        request: (any SwiftProtobuf.Message)?,
        message: any SwiftProtobuf.Message
    ) {
        let recvStores = snapshotStores()
        guard !recvStores.isEmpty else { return }
        let event = GappRpcEvent(method: method, request: request, result: .success(message))
        Task { @MainActor in
            for store in recvStores {
                store.handleRpc(event)
            }
        }
    }

    #if !canImport(FoundationNetworking)
    /// Opens a typed binary-protobuf WebSocket at `/ws/<qualifiedMethod>`, inheriting this client's `baseURL`, auth token, headers, and store dispatch.
    public func webSocket<
        In: SwiftProtobuf.Message & Sendable,
        Out: SwiftProtobuf.Message & Sendable
    >(
        _ qualifiedMethod: String,
        initialMessage: Out? = nil,
        handshakeTimeoutMs: Int = 10_000,
        pingIntervalMs: Int = 15_000,
        pingTimeoutMs: Int = 4_000,
        reconnect: Bool = true,
        maxReconnectAttempts: Int? = nil,
        backoffMs: Int = 500,
        maxBackoffMs: Int = 15_000,
        jitter: Double = 0.5,
        onOpen: (@Sendable (GappWebSocket<In, Out>, Bool) -> Void)? = nil,
        onMessage: (@Sendable (GappWebSocket<In, Out>, In) -> Void)? = nil,
        onClose: (@Sendable (GappWebSocket<In, Out>, URLSessionWebSocketTask.CloseCode, String?) -> Void)? = nil,
        onStateChange: (@Sendable (GappWebSocket<In, Out>, GappWebSocketState) -> Void)? = nil,
        onError: (@Sendable (GappWebSocket<In, Out>, Error) -> Void)? = nil
    ) -> GappWebSocket<In, Out> {
        var comps = URLComponents(url: baseURL, resolvingAgainstBaseURL: true)!
        if comps.scheme == "https" {
            comps.scheme = "wss"
        } else if comps.scheme == "http" {
            comps.scheme = "ws"
        }
        let cleanMethod = qualifiedMethod.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        var url = comps.url ?? baseURL
        url = url.appendingPathComponent("ws")
        for part in cleanMethod.split(separator: "/") {
            url = url.appendingPathComponent(String(part))
        }
        return GappWebSocket<In, Out>(
            url: url,
            authToken: authToken,
            headers: headers,
            initialMessage: initialMessage,
            handshakeTimeoutMs: handshakeTimeoutMs,
            pingIntervalMs: pingIntervalMs,
            pingTimeoutMs: pingTimeoutMs,
            reconnect: reconnect,
            maxReconnectAttempts: maxReconnectAttempts,
            backoffMs: backoffMs,
            maxBackoffMs: maxBackoffMs,
            jitter: jitter,
            session: session,
            onOpen: onOpen,
            onMessage: onMessage,
            onClose: onClose,
            onStateChange: onStateChange,
            onError: onError,
            onUnauthorized: onUnauthorized,
            onStoreMessage: { [weak self] msg in
                self?.emitStreamMessage(cleanMethod, request: initialMessage, message: msg)
            }
        )
    }
    #endif
}

#if canImport(Observation)
extension GappClient: Observable {}
#endif

#if canImport(FoundationNetworking)
private final class TaskBox: @unchecked Sendable {
    private let lock = NSLock()
    private var task: URLSessionDataTask?
    private var cancelled = false

    func set(_ t: URLSessionDataTask) {
        lock.lock()
        task = t
        let shouldCancel = cancelled
        lock.unlock()
        if shouldCancel { t.cancel() }
    }

    func cancel() {
        lock.lock()
        cancelled = true
        let t = task
        lock.unlock()
        t?.cancel()
    }
}
#endif
