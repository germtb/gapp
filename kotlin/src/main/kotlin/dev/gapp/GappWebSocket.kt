package dev.gapp

import com.google.protobuf.MessageLite
import com.google.protobuf.Parser
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.withTimeout
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import java.util.concurrent.TimeUnit
import kotlin.math.min
import kotlin.random.Random

/** Connection state of [GappWebSocket]. */
enum class GappWebSocketState {
    CONNECTING,
    OPEN,
    RECONNECTING,
    CLOSED,
}

/**
 * Typed full-duplex binary-protobuf WebSocket client for Android, Desktop, and JVM.
 * Authenticates via `Authorization: Bearer <token>` (never in the URL) with a single end-to-end
 * handshake deadline, RFC 6455 keepalive pings, jittered reconnects, and generation isolation.
 */
class GappWebSocket<In : MessageLite, Out : MessageLite>(
    val url: String,
    private val parser: Parser<In>,
    private val authToken: (suspend () -> String?)? = null,
    private val headers: (suspend () -> Map<String, String>)? = null,
    private val initialMessage: Out? = null,
    val handshakeTimeoutMs: Long = 10_000L,
    val pingIntervalMs: Long = 15_000L,
    reconnect: Boolean = true,
    val maxReconnectAttempts: Int? = null,
    val backoffMs: Long = 500L,
    val maxBackoffMs: Long = 15_000L,
    val jitter: Double = 0.5,
    private val shouldReconnect: ((Int) -> Boolean)? = null,
    httpClient: OkHttpClient = GappClient.defaultHttpClient,
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.IO),
    private val onOpen: ((GappWebSocket<In, Out>, Boolean) -> Unit)? = null,
    private val onMessage: ((GappWebSocket<In, Out>, In) -> Unit)? = null,
    private val onClose: ((GappWebSocket<In, Out>, Int, String) -> Unit)? = null,
    private val onStateChange: ((GappWebSocket<In, Out>, GappWebSocketState) -> Unit)? = null,
    private val onError: ((GappWebSocket<In, Out>, Throwable) -> Unit)? = null,
    private val onUnauthorized: (suspend (GappRpcException) -> Unit)? = null,
    private val onStoreMessage: ((In) -> Unit)? = null,
) {
    val autoReconnect: Boolean = reconnect

    // Shares the caller's connection/dispatcher pool while applying WebSocket ping keepalive
    private val wsClient: OkHttpClient = if (pingIntervalMs > 0L) {
        httpClient.newBuilder().pingInterval(pingIntervalMs, TimeUnit.MILLISECONDS).build()
    } else {
        httpClient
    }

    private val lock = Any()
    private var generation = 0L
    private var socket: WebSocket? = null
    private var loopJob: Job? = null
    private var backoffWake: CompletableDeferred<Unit>? = null

    @Volatile
    var state: GappWebSocketState = GappWebSocketState.CLOSED
        private set

    /** Starts a fresh logical connection (`reconnected` resets to `false`). */
    fun connect() {
        startConnection(preserveSession = false)
    }

    /** Immediately reconnects the current logical session, preserving `reconnected == true` on the next `onOpen`. */
    fun reconnect() {
        startConnection(preserveSession = true)
    }

    private fun startConnection(preserveSession: Boolean) {
        val gen: Long
        val prevSocket: WebSocket?
        val prevJob: Job?
        synchronized(lock) {
            generation++
            gen = generation
            prevSocket = socket
            prevJob = loopJob
            socket = null
            loopJob = null
            backoffWake?.complete(Unit)
            backoffWake = null
        }
        prevJob?.cancel()
        prevSocket?.close(1000, null)

        val runner = scope.launch {
            var attempt = 0
            var hasOpenedOnce = preserveSession

            while (isCurrent(gen)) {
                transition(
                    if (attempt == 0 && !preserveSession) GappWebSocketState.CONNECTING else GappWebSocketState.RECONNECTING,
                    gen,
                    onStateChange,
                )

                val openSignal = CompletableDeferred<WebSocket>()
                val closedSignal = CompletableDeferred<Triple<Int?, String, Boolean>>()
                var retryable = true
                var unauthorizedReason: String? = null

                try {
                    // Single end-to-end handshake budget covering token/headers + HTTP 101 upgrade
                    val ws = withTimeoutOrRun(handshakeTimeoutMs) {
                        val req = buildUpgradeRequest()
                        if (!isCurrent(gen)) throw CancellationException()

                        val created = wsClient.newWebSocket(req, object : WebSocketListener() {
                            override fun onOpen(webSocket: WebSocket, response: Response) {
                                openSignal.complete(webSocket)
                            }

                            override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                                if (!isCurrent(gen)) return
                                try {
                                    val msg = parser.parseFrom(bytes.toByteArray())
                                    onStoreMessage?.invoke(msg)
                                    onMessage?.invoke(this@GappWebSocket, msg)
                                } catch (e: Throwable) {
                                    if (isCurrent(gen)) onError?.invoke(this@GappWebSocket, e)
                                }
                            }

                            override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                                webSocket.close(code, reason)
                            }

                            override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                                if (isCurrent(gen)) onClose?.invoke(this@GappWebSocket, code, reason)
                                closedSignal.complete(Triple(code, reason, true))
                            }

                            override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                                val httpCode = response?.code
                                if (httpCode == 401) {
                                    retryable = false
                                    unauthorizedReason = response.message.ifEmpty { t.message ?: "WebSocket unauthorized" }
                                } else if (httpCode == 403) {
                                    retryable = false
                                }
                                if (!openSignal.isCompleted) {
                                    openSignal.completeExceptionally(t)
                                } else {
                                    if (isCurrent(gen)) onError?.invoke(this@GappWebSocket, t)
                                    closedSignal.complete(Triple(null, "", false))
                                }
                            }
                        })
                        synchronized(lock) {
                            if (generation == gen) socket = created else created.cancel()
                        }
                        openSignal.await()
                    }
                    if (!isCurrent(gen)) {
                        ws.close(1000, null)
                        break
                    }

                    val reconnected = hasOpenedOnce
                    hasOpenedOnce = true
                    attempt = 0
                    transition(GappWebSocketState.OPEN, gen, onStateChange)
                    initialMessage?.let { ws.send(it.toByteArray().toByteString()) }
                    onOpen?.invoke(this@GappWebSocket, reconnected)

                    val (closeCode, closeReason, cleanClose) = closedSignal.await()
                    synchronized(lock) { if (socket === ws) socket = null }
                    if (!isCurrent(gen)) break

                    if (cleanClose && closeCode == 4401) {
                        onUnauthorized?.invoke(
                            GappRpcException(
                                code = GappErrorCode.UNAUTHENTICATED,
                                rawCode = "UNAUTHENTICATED",
                                message = closeReason.ifEmpty { "WebSocket unauthorized" },
                                httpStatus = 401,
                            ),
                        )
                    }

                    val allowReconnect = if (cleanClose && closeCode != null) {
                        shouldReconnect?.invoke(closeCode) ?: isDefaultRetryable(closeCode)
                    } else {
                        retryable
                    }
                    if (!allowReconnect || !canRetry(attempt)) break
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Throwable) {
                    synchronized(lock) {
                        if (generation == gen) {
                            socket?.cancel()
                            socket = null
                        }
                    }
                    if (isCurrent(gen)) {
                        onError?.invoke(this@GappWebSocket, e)
                        unauthorizedReason?.let { msg ->
                            onUnauthorized?.invoke(
                                GappRpcException(
                                    code = GappErrorCode.UNAUTHENTICATED,
                                    rawCode = "UNAUTHENTICATED",
                                    message = msg,
                                    httpStatus = 401,
                                ),
                            )
                        }
                    }
                    if (!retryable || !canRetry(attempt)) break
                }

                transition(GappWebSocketState.RECONNECTING, gen, onStateChange)
                sleepBackoff(attempt, gen)
                attempt++
            }

            transition(GappWebSocketState.CLOSED, gen, onStateChange)
        }

        synchronized(lock) {
            if (generation == gen) loopJob = runner else runner.cancel()
        }
    }

    /** Sends a binary protobuf message frame; returns false if the socket is not open. */
    fun send(message: Out): Boolean {
        val ws = synchronized(lock) { socket } ?: return false
        return ws.send(message.toByteArray().toByteString())
    }

    /**
     * Nudges connectivity on foreground resume or network switch: immediately wakes pending
     * reconnect backoff (or cancels a half-open socket when `forceReconnect` is true).
     */
    fun probe(forceReconnect: Boolean = false) {
        val wsToCancel: WebSocket?
        synchronized(lock) {
            backoffWake?.complete(Unit)
            wsToCancel = if (forceReconnect) socket else null
        }
        wsToCancel?.cancel()
    }

    fun close(code: Int = 1000, reason: String? = null) {
        val prevSocket: WebSocket?
        val prevJob: Job?
        synchronized(lock) {
            generation++
            prevSocket = socket
            prevJob = loopJob
            socket = null
            loopJob = null
            backoffWake?.complete(Unit)
            backoffWake = null
            state = GappWebSocketState.CLOSED
        }
        prevJob?.cancel()
        prevSocket?.close(code, reason)
    }

    private suspend fun buildUpgradeRequest(): Request {
        val b = Request.Builder()
            .url(url)
            .header("Sec-WebSocket-Protocol", "gapp")
        headers?.invoke()?.forEach { (k, v) -> b.header(k, v) }
        val tok = authToken?.invoke()
        if (!tok.isNullOrEmpty()) {
            b.header("Authorization", "Bearer $tok")
        }
        return b.build()
    }

    private fun isCurrent(gen: Long): Boolean = synchronized(lock) { generation == gen }

    private fun transition(next: GappWebSocketState, gen: Long, cb: ((GappWebSocket<In, Out>, GappWebSocketState) -> Unit)?) {
        val changed = synchronized(lock) {
            if (generation != gen || state == next) false
            else {
                state = next
                true
            }
        }
        if (changed) cb?.invoke(this, next)
    }

    private fun canRetry(attempt: Int): Boolean {
        if (!autoReconnect) return false
        return maxReconnectAttempts == null || attempt < maxReconnectAttempts
    }

    private suspend fun sleepBackoff(attempt: Int, gen: Long) {
        val wake = CompletableDeferred<Unit>()
        synchronized(lock) {
            if (generation == gen) backoffWake = wake else wake.complete(Unit)
        }
        val sleepMs = backoffMs(attempt)
        try {
            val timer = scope.launch { delay(sleepMs) }
            try {
                select<Unit> {
                    wake.onAwait {}
                    timer.onJoin {}
                }
            } finally {
                timer.cancel()
            }
        } finally {
            synchronized(lock) { if (backoffWake === wake) backoffWake = null }
        }
    }

    private fun backoffMs(attempt: Int): Long {
        val base = backoffMs.coerceAtLeast(1L).toDouble()
        val maxCap = maxBackoffMs.coerceAtLeast(1L).toDouble()
        var a = 1.0
        var b = 2.0
        var i = 0
        while (i < attempt && a * base < maxCap) {
            val next = a + b
            a = b
            b = next
            i++
        }
        val cap = min(maxCap, a * base)
        val j = jitter.coerceIn(0.0, 1.0)
        val mult = 1.0 - j + Random.nextDouble() * j
        return (cap * mult).toLong().coerceAtLeast(1L)
    }

    private suspend fun <T> withTimeoutOrRun(ms: Long, block: suspend () -> T): T =
        if (ms > 0L) withTimeout(ms) { block() } else block()

    companion object {
        fun isDefaultRetryable(code: Int): Boolean =
            code != 1000 && code != 1008 && code != 4400 && code != 4401 && code != 4403 && code != 4404 && code !in 4000..4099
    }
}
