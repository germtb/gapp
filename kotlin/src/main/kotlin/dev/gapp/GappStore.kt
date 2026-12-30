package dev.gapp

import com.google.protobuf.MessageLite
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/** Emitted immediately before a unary RPC starts on a [GappClient]. */
data class GappRpcSend(
    val method: String,
    val request: MessageLite,
)

/** Emitted when a unary RPC settles (success or non-cancelled error) or a streaming RPC receives a frame on a [GappClient]. */
data class GappRpcEvent(
    val method: String,
    val request: MessageLite?,
    val result: Result<MessageLite>,
)

/** Parser implemented by generated `<Service>RpcEvent` companions (and [RawGappRpcEventParser]) for typed store dispatch. */
interface GappRpcEventParser<Event> {
    fun handles(method: String): Boolean
    fun parse(event: GappRpcEvent): Event?
}

/** Pass-through parser for multi-service stores listening to raw [GappRpcEvent] values. */
object RawGappRpcEventParser : GappRpcEventParser<GappRpcEvent> {
    override fun handles(method: String): Boolean = true
    override fun parse(event: GappRpcEvent): GappRpcEvent = event
}

/** Listener interface registered on a [GappClient]. */
interface GappStoreListener {
    fun handleSendRpc(send: GappRpcSend)
    fun handleRpc(event: GappRpcEvent)
    fun handleCancelRpc(send: GappRpcSend)
}

/**
 * Reactive RPC-driven store matching `@gapp/client`'s `Store` model.
 * Exposes a thread-safe [StateFlow] ready for Compose or coroutines.
 */
open class GappStore<State, Event, Action>(
    initialState: State,
    private val parser: GappRpcEventParser<Event>,
) : GappStoreListener {
    private val _state = MutableStateFlow(initialState)

    val state: StateFlow<State> = _state.asStateFlow()

    val currentState: State get() = _state.value

    open fun reduceSendRpc(state: State, send: GappRpcSend): State = state

    open fun reduceRpc(state: State, event: Event): State = state

    open fun reduceCancelRpc(state: State, send: GappRpcSend): State = state

    open fun reduceAction(state: State, action: Action): State = state

    fun dispatch(action: Action) {
        _state.update { reduceAction(it, action) }
    }

    override fun handleSendRpc(send: GappRpcSend) {
        if (!parser.handles(send.method)) return
        _state.update { reduceSendRpc(it, send) }
    }

    override fun handleRpc(event: GappRpcEvent) {
        val typed = parser.parse(event) ?: return
        _state.update { reduceRpc(it, typed) }
    }

    override fun handleCancelRpc(send: GappRpcSend) {
        if (!parser.handles(send.method)) return
        _state.update { reduceCancelRpc(it, send) }
    }
}
