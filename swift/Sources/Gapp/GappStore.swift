import Foundation
#if canImport(Observation)
import Observation
#endif
import SwiftProtobuf

/// Emitted immediately before a unary RPC starts on a `GappClient`.
public struct GappRpcSend: @unchecked Sendable {
    public let method: String
    public let request: any SwiftProtobuf.Message

    public init(method: String, request: any SwiftProtobuf.Message) {
        self.method = method
        self.request = request
    }
}

/// Emitted when a unary RPC settles (success or non-cancelled error) or a streaming RPC receives a frame on a `GappClient`.
public struct GappRpcEvent: @unchecked Sendable {
    public let method: String
    public let request: (any SwiftProtobuf.Message)?
    public let result: Result<any SwiftProtobuf.Message, Error>

    public init(
        method: String,
        request: (any SwiftProtobuf.Message)? = nil,
        result: Result<any SwiftProtobuf.Message, Error>
    ) {
        self.method = method
        self.request = request
        self.result = result
    }
}

/// Protocol implemented by generated `<Service>RpcEvent` enums (and raw `GappRpcEvent`) so stores receive typed events.
public protocol GappRpcEventConvertible {
    static func handles(method: String) -> Bool
    init?(gappEvent: GappRpcEvent)
}

extension GappRpcEvent: GappRpcEventConvertible {
    public static func handles(method: String) -> Bool { true }
    public init?(gappEvent: GappRpcEvent) { self = gappEvent }
}

/// Type-erased store listener registered on a `GappClient`.
public protocol GappStoreProtocol: AnyObject, Sendable {
    @MainActor func handleSendRpc(_ send: GappRpcSend)
    @MainActor func handleRpc(_ event: GappRpcEvent)
    @MainActor func handleCancelRpc(_ send: GappRpcSend)
}

/// Reactive RPC-driven store matching `@gapp/client`'s `Store` model, observable directly from SwiftUI views.
@MainActor
open class GappStore<State, Event: GappRpcEventConvertible, Action>: GappStoreProtocol {
    #if canImport(Observation)
    private let _$observationRegistrar = ObservationRegistrar()
    #endif

    private var _state: State

    public var state: State {
        get {
            #if canImport(Observation)
            _$observationRegistrar.access(self, keyPath: \.state)
            #endif
            return _state
        }
        set {
            #if canImport(Observation)
            _$observationRegistrar.withMutation(of: self, keyPath: \.state) {
                _state = newValue
            }
            #else
            _state = newValue
            #endif
        }
    }

    public init(initialState: State) {
        self._state = initialState
    }

    open func reduceSendRpc(_ state: State, _ send: GappRpcSend) -> State {
        state
    }

    open func reduceRpc(_ state: State, _ event: Event) -> State {
        state
    }

    open func reduceCancelRpc(_ state: State, _ send: GappRpcSend) -> State {
        state
    }

    open func reduceAction(_ state: State, _ action: Action) -> State {
        state
    }

    public func dispatch(_ action: Action) {
        state = reduceAction(state, action)
    }

    public func handleSendRpc(_ send: GappRpcSend) {
        guard Event.handles(method: send.method) else { return }
        state = reduceSendRpc(state, send)
    }

    public func handleRpc(_ event: GappRpcEvent) {
        guard let typed = Event(gappEvent: event) else { return }
        state = reduceRpc(state, typed)
    }

    public func handleCancelRpc(_ send: GappRpcSend) {
        guard Event.handles(method: send.method) else { return }
        state = reduceCancelRpc(state, send)
    }
}

#if canImport(Observation)
extension GappStore: Observable {}
#endif
