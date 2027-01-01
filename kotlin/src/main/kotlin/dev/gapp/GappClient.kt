package dev.gapp

import com.google.protobuf.MessageLite
import com.google.protobuf.Parser
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeout
import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicLong
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** Typed RPC method descriptor carrying its protobuf request type for zero-cast loading predicates. */
class GappMethod<Req : MessageLite>(
    val wireName: String,
    internal val reqClass: Class<Req>,
)

/** Reactive snapshot of currently in-flight RPC requests exposed by [GappClient.loading]. */
class GappLoadingState internal constructor(
    private val active: Map<String, List<MessageLite>>,
) {
    fun isEmpty(): Boolean = active.isEmpty()
    fun isNotEmpty(): Boolean = active.isNotEmpty()
    operator fun contains(method: String): Boolean = active[method]?.isNotEmpty() == true
    operator fun contains(method: GappMethod<*>): Boolean = active[method.wireName]?.isNotEmpty() == true

    fun <Req : MessageLite> isLoading(
        method: GappMethod<Req>,
        predicate: ((Req) -> Boolean)? = null,
    ): Boolean {
        val reqs = active[method.wireName] ?: return false
        if (predicate == null) return reqs.isNotEmpty()
        return reqs.any { method.reqClass.isInstance(it) && predicate(method.reqClass.cast(it)) }
    }

    fun isServiceLoading(service: String): Boolean {
        val prefix = "$service/"
        return active.keys.any { it.startsWith(prefix) }
    }
}

/** Per-call overrides for [GappClient.call]. */
data class GappCallOptions(
    val timeoutMs: Long? = null,
    val skipAuth: Boolean = false,
    val headers: Map<String, String> = emptyMap(),
    val latestOnly: Boolean = false,
)

/**
 * Unary protobuf RPC client for gapp servers (`POST /rpc/<Service>/<Method>`).
 * Works on Android (API 26+), Compose Desktop, and JVM 17+ with end-to-end coroutine deadlines and cancellation.
 */
class GappClient(
    val baseUrl: String,
    val rpcPath: String = "/rpc",
    val timeoutMs: Long = 30_000L,
    private val authToken: (suspend () -> String?)? = null,
    private val headers: (suspend () -> Map<String, String>)? = null,
    private val onUnauthorized: (suspend (GappRpcException) -> Unit)? = null,
    val httpClient: OkHttpClient = defaultHttpClient,
) {
    private val protobufMediaType = "application/x-protobuf".toMediaType()
    private val stores = CopyOnWriteArrayList<GappStoreListener>()
    private val latestSeq = ConcurrentHashMap<String, AtomicLong>()
    private val pendingLock = Any()
    private var nextPendingId = 0L
    private val pendingRequests = HashMap<String, MutableList<Pair<Long, MessageLite>>>()
    private val _loading = MutableStateFlow(GappLoadingState(emptyMap()))

    /** Reactive snapshot of currently in-flight RPC requests on this client. */
    val loading: StateFlow<GappLoadingState> = _loading.asStateFlow()

    /** Returns true while any RPC (or a specific `Service/Method`) on this client is in flight. */
    fun isLoading(method: String? = null): Boolean {
        val active = _loading.value
        return if (method == null) active.isNotEmpty() else method in active
    }

    /** Returns true while a typed [GappMethod] is in flight (optionally matching a request predicate). */
    fun <Req : MessageLite> isLoading(
        method: GappMethod<Req>,
        predicate: ((Req) -> Boolean)? = null,
    ): Boolean = _loading.value.isLoading(method, predicate)

    /** Returns true while any RPC belonging to `service` (e.g. `"Tasks"`) is in flight. */
    fun isServiceLoading(service: String): Boolean = _loading.value.isServiceLoading(service)

    private fun startPending(method: String, request: MessageLite): Long {
        synchronized(pendingLock) {
            val id = ++nextPendingId
            pendingRequests.getOrPut(method) { ArrayList() }.add(id to request)
            publishLoadingLocked()
            return id
        }
    }

    private fun endPending(method: String, id: Long) {
        synchronized(pendingLock) {
            val list = pendingRequests[method] ?: return
            if (!list.removeAll { it.first == id }) return
            if (list.isEmpty()) pendingRequests.remove(method)
            publishLoadingLocked()
        }
    }

    private fun publishLoadingLocked() {
        val snap = HashMap<String, List<MessageLite>>(pendingRequests.size)
        for ((k, v) in pendingRequests) {
            snap[k] = v.map { it.second }
        }
        _loading.value = GappLoadingState(snap)
    }

    /** Registers a [GappStore] to receive RPC lifecycle events from this client and returns it. */
    fun <S : GappStoreListener> register(store: S): S {
        if (!stores.contains(store)) {
            stores.add(store)
        }
        return store
    }

    /** Unregisters a previously registered store from this client. */
    fun unregister(store: GappStoreListener) {
        stores.remove(store)
    }

    /** Invokes a unary protobuf RPC with a single end-to-end deadline covering headers, auth, and HTTP I/O. */
    suspend fun <Req : MessageLite, Resp : MessageLite> call(
        method: String,
        request: Req,
        parser: Parser<Resp>,
        options: GappCallOptions = GappCallOptions(),
    ): Resp {
        val seqCounter = latestSeq.computeIfAbsent(method) { AtomicLong(0L) }
        val seq = seqCounter.incrementAndGet()
        val send = GappRpcSend(method, request)
        val pendingId = startPending(method, request)
        if (stores.isNotEmpty()) {
            for (store in stores) {
                store.handleSendRpc(send)
            }
        }

        val timeout = options.timeoutMs ?: timeoutMs
        val startedAtNs = if (timeout > 0L) System.nanoTime() else 0L
        val run: suspend () -> Resp = { executeCall(method, request, parser, options, timeout, startedAtNs) }
        return try {
            val resp = if (timeout > 0L) withTimeout(timeout) { run() } else run()
            if (stores.isNotEmpty() && (!options.latestOnly || seqCounter.get() == seq)) {
                val event = GappRpcEvent(method, request, Result.success(resp))
                for (store in stores) {
                    store.handleRpc(event)
                }
            }
            resp
        } catch (err: Throwable) {
            val isCallerCancel = err is CancellationException && err !is TimeoutCancellationException
            if (stores.isNotEmpty()) {
                if (isCallerCancel) {
                    for (store in stores) {
                        store.handleCancelRpc(send)
                    }
                } else if (!options.latestOnly || seqCounter.get() == seq) {
                    val event = GappRpcEvent(method, request, Result.failure(err))
                    for (store in stores) {
                        store.handleRpc(event)
                    }
                }
            }
            throw err
        } finally {
            endPending(method, pendingId)
        }
    }

    internal fun emitStreamMessage(method: String, request: MessageLite?, message: MessageLite) {
        if (stores.isEmpty()) return
        val event = GappRpcEvent(method, request, Result.success(message))
        for (store in stores) {
            store.handleRpc(event)
        }
    }

    /** Creates a typed binary-protobuf [GappWebSocket] at `/ws/<qualifiedMethod>` inheriting auth, headers, and store dispatch. */
    fun <In : MessageLite, Out : MessageLite> webSocket(
        qualifiedMethod: String,
        parser: Parser<In>,
        initialMessage: Out? = null,
        handshakeTimeoutMs: Long = 10_000L,
        pingIntervalMs: Long = 15_000L,
        reconnect: Boolean = true,
        maxReconnectAttempts: Int? = null,
        backoffMs: Long = 500L,
        maxBackoffMs: Long = 15_000L,
        jitter: Double = 0.5,
        onOpen: ((GappWebSocket<In, Out>, Boolean) -> Unit)? = null,
        onMessage: ((GappWebSocket<In, Out>, In) -> Unit)? = null,
        onClose: ((GappWebSocket<In, Out>, Int, String) -> Unit)? = null,
        onStateChange: ((GappWebSocket<In, Out>, GappWebSocketState) -> Unit)? = null,
        onError: ((GappWebSocket<In, Out>, Throwable) -> Unit)? = null,
    ): GappWebSocket<In, Out> {
        val trimmed = baseUrl.trimEnd('/')
        val wsBase = when {
            trimmed.startsWith("https://") -> "wss://" + trimmed.removePrefix("https://")
            trimmed.startsWith("http://") -> "ws://" + trimmed.removePrefix("http://")
            else -> trimmed
        }
        val cleanMethod = qualifiedMethod.trimStart('/')
        return GappWebSocket(
            url = "$wsBase/ws/$cleanMethod",
            parser = parser,
            authToken = authToken,
            headers = headers,
            initialMessage = initialMessage,
            handshakeTimeoutMs = handshakeTimeoutMs,
            pingIntervalMs = pingIntervalMs,
            reconnect = reconnect,
            maxReconnectAttempts = maxReconnectAttempts,
            backoffMs = backoffMs,
            maxBackoffMs = maxBackoffMs,
            jitter = jitter,
            httpClient = httpClient,
            onOpen = onOpen,
            onMessage = onMessage,
            onClose = onClose,
            onStateChange = onStateChange,
            onError = onError,
            onUnauthorized = onUnauthorized,
            onStoreMessage = { msg -> emitStreamMessage(cleanMethod, initialMessage, msg) },
        )
    }

    private suspend fun <Req : MessageLite, Resp : MessageLite> executeCall(
        method: String,
        request: Req,
        parser: Parser<Resp>,
        options: GappCallOptions,
        timeoutMs: Long,
        startedAtNs: Long,
    ): Resp {
        val reqBuilder = Request.Builder()
            .url(buildEndpointUrl(method))
            .post(request.toByteArray().toRequestBody(protobufMediaType))
            .header("Content-Type", "application/x-protobuf")

        var hasTimeoutHeader = false
        headers?.invoke()?.forEach { (k, v) ->
            if (!options.skipAuth || !k.equals("Authorization", ignoreCase = true)) {
                if (k.equals("Gapp-Timeout-Ms", ignoreCase = true)) hasTimeoutHeader = true
                reqBuilder.header(k, v)
            }
        }
        if (!options.skipAuth) {
            val token = authToken?.invoke()
            if (!token.isNullOrEmpty()) {
                reqBuilder.header("Authorization", "Bearer $token")
            }
        }
        options.headers.forEach { (k, v) ->
            if (k.equals("Gapp-Timeout-Ms", ignoreCase = true)) hasTimeoutHeader = true
            reqBuilder.header(k, v)
        }
        if (timeoutMs > 0L && !hasTimeoutHeader) {
            val elapsedMs = (System.nanoTime() - startedAtNs) / 1_000_000L
            val remainingMs = (timeoutMs - elapsedMs).coerceAtLeast(1L)
            reqBuilder.header("Gapp-Timeout-Ms", (remainingMs + 50L).toString())
        }

        val call = httpClient.newCall(reqBuilder.build())
        val (statusCode, bodyBytes) = awaitCall(call)

        if (statusCode !in 200..299) {
            val rpcErr = GappErrorParser.parse(bodyBytes.decodeToString(), statusCode)
            if (!options.skipAuth && (statusCode == 401 || rpcErr.code == GappErrorCode.UNAUTHENTICATED)) {
                onUnauthorized?.invoke(rpcErr)
            }
            throw rpcErr
        }

        return parser.parseFrom(bodyBytes)
    }

    private fun buildEndpointUrl(method: String): String {
        val base = baseUrl.trimEnd('/')
        val rpc = rpcPath.trim('/')
        val cleanMethod = method.trimStart('/')
        return if (rpc.isEmpty()) "$base/$cleanMethod" else "$base/$rpc/$cleanMethod"
    }

    private suspend fun awaitCall(call: Call): Pair<Int, ByteArray> =
        suspendCancellableCoroutine { cont ->
            cont.invokeOnCancellation { call.cancel() }
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) {
                    if (cont.isActive) cont.resumeWithException(e)
                }

                override fun onResponse(call: Call, response: Response) {
                    response.use { res ->
                        try {
                            val bytes = res.body?.bytes() ?: ByteArray(0)
                            if (cont.isActive) cont.resume(res.code to bytes)
                        } catch (e: Throwable) {
                            if (cont.isActive) cont.resumeWithException(e)
                        }
                    }
                }
            })
        }

    companion object {
        /** Shared lazy default OkHttpClient so injected clients never allocate unused pools. */
        val defaultHttpClient: OkHttpClient by lazy { OkHttpClient() }
    }
}
