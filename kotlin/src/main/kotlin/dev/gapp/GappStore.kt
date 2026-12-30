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
    fun handleDropRpc(send: GappRpcSend)
}

private fun shortMethodName(method: String): String =
    method.substringAfterLast('/')

/**
 * Reactive RPC-driven store matching `@gapp/client`'s `Store` model.
 * Exposes thread-safe [state] and per-method in-flight [loading] [StateFlow]s ready for Compose or coroutines.
 */
open class GappStore<State, Event, Action>(
    initialState: State,
    private val parser: GappRpcEventParser<Event>,
) : GappStoreListener {
    private val _state = MutableStateFlow(initialState)
    private val pendingLock = Any()
    private val pendingCounts = HashMap<String, Int>()
    private val _loading = MutableStateFlow<Set<String>>(emptySet())

    val state: StateFlow<State> = _state.asStateFlow()

    /** Set of currently in-flight short RPC method names on this store. */
    val loading: StateFlow<Set<String>> = _loading.asStateFlow()

    val currentState: State get() = _state.value

    /** Returns true while any RPC (or a specific RPC method) on this store is in flight. */
    fun isLoading(method: String? = null): Boolean {
        val active = _loading.value
        return if (method == null) active.isNotEmpty() else shortMethodName(method) in active
    }

    open fun reduceSendRpc(state: State, send: GappRpcSend): State = state

    open fun reduceRpc(state: State, event: Event): State = state

    open fun reduceCancelRpc(state: State, send: GappRpcSend): State = state

    open fun reduceAction(state: State, action: Action): State = state

    fun dispatch(action: Action) {
        _state.update { reduceAction(it, action) }
    }

    private fun adjustPending(method: String, delta: Int) {
        val key = shortMethodName(method)
        synchronized(pendingLock) {
            val prev = pendingCounts[key] ?: 0
            val next = (prev + delta).coerceAtLeast(0)
            if (prev == next) return
            if (next == 0) pendingCounts.remove(key) else pendingCounts[key] = next
            if ((prev > 0) != (next > 0)) {
                _loading.value = pendingCounts.keys.toSet()
            }
        }
    }

    override fun handleSendRpc(send: GappRpcSend) {
        if (!parser.handles(send.method)) return
        adjustPending(send.method, 1)
        _state.update { reduceSendRpc(it, send) }
    }

    override fun handleRpc(event: GappRpcEvent) {
        val typed = parser.parse(event) ?: return
        adjustPending(event.method, -1)
        _state.update { reduceRpc(it, typed) }
    }

    override fun handleCancelRpc(send: GappRpcSend) {
        if (!parser.handles(send.method)) return
        adjustPending(send.method, -1)
        _state.update { reduceCancelRpc(it, send) }
    }

    override fun handleDropRpc(send: GappRpcSend) {
        if (!parser.handles(send.method)) return
        adjustPending(send.method, -1)
    }
}
