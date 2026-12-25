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
import kotlinx.coroutines.withTimeout
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString
import kotlin.math.min
import kotlin.math.pow
import kotlin.random.Random

/** Connection state of [GappWebSocket]. */
enum class GappWebSocketState {
    CONNECTING,
    OPEN,
    RECONNECTING,
    CLOSED,
}

/**
 * Typed full-duplex binary-protobuf WebSocket client for Android and JVM.
 * Authenticates via `Authorization: Bearer <token>` (never in the URL) with jittered reconnects and generation isolation.
 */
class GappWebSocket<In : MessageLite, Out : MessageLite>(
    val url: String,
    private val parser: Parser<In>,
    private val tokenProvider: (suspend () -> String?)? = null,
    private val headersProvider: (suspend () -> Map<String, String>)? = null,
    private val initialMessage: Out? = null,
    val handshakeTimeoutMs: Long = 10_000L,
    val reconnect: Boolean = true,
    val maxReconnectAttempts: Int? = null,
    val initialReconnectDelayMs: Long = 500L,
    val maxReconnectDelayMs: Long = 15_000L,
    private val shouldReconnect: ((Int) -> Boolean)? = null,
    private val httpClient: OkHttpClient = OkHttpClient(),
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.IO),
) {
    private val lock = Any()
    private var generation = 0L
    private var socket: WebSocket? = null
    private var loopJob: Job? = null

    @Volatile
    var state: GappWebSocketState = GappWebSocketState.CLOSED
        private set

    fun connect(
        onMessage: (In) -> Unit,
        onOpen: ((reconnected: Boolean) -> Unit)? = null,
        onClose: ((code: Int, reason: String) -> Unit)? = null,
        onStateChange: ((GappWebSocketState) -> Unit)? = null,
        onError: ((Throwable) -> Unit)? = null,
    ) {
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
        }
        prevJob?.cancel()
        prevSocket?.close(1000, null)

        val runner = scope.launch {
            var attempt = 0
            var hasOpenedOnce = false

            while (isCurrent(gen)) {
                transition(
                    if (attempt == 0) GappWebSocketState.CONNECTING else GappWebSocketState.RECONNECTING,
                    gen,
                    onStateChange,
                )

                val openSignal = CompletableDeferred<WebSocket>()
                val closedSignal = CompletableDeferred<Pair<Int?, Boolean>>()
                var retryable = true

                try {
                    val req = withTimeoutOrRun(handshakeTimeoutMs) { buildUpgradeRequest() }
                    if (!isCurrent(gen)) break

                    val ws = httpClient.newWebSocket(req, object : WebSocketListener() {
                        override fun onOpen(webSocket: WebSocket, response: Response) {
                            openSignal.complete(webSocket)
                        }

                        override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                            if (!isCurrent(gen)) return
                            try {
                                onMessage(parser.parseFrom(bytes.toByteArray()))
                            } catch (e: Throwable) {
                                if (isCurrent(gen)) onError?.invoke(e)
                            }
                        }

                        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                            webSocket.close(code, reason)
                        }

                        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                            if (isCurrent(gen)) onClose?.invoke(code, reason)
                            closedSignal.complete(code to true)
                        }

                        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                            val httpCode = response?.code
                            if (httpCode == 401 || httpCode == 403) {
                                retryable = false
                            }
                            if (!openSignal.isCompleted) {
                                openSignal.completeExceptionally(t)
                            } else {
                                if (isCurrent(gen)) onError?.invoke(t)
                                closedSignal.complete(null to false)
                            }
                        }
                    })
                    synchronized(lock) {
                        if (generation == gen) socket = ws else ws.cancel()
                    }

                    withTimeoutOrRun(handshakeTimeoutMs) { openSignal.await() }
                    if (!isCurrent(gen)) {
                        ws.close(1000, null)
                        break
                    }

                    val reconnected = hasOpenedOnce
                    hasOpenedOnce = true
                    attempt = 0
                    transition(GappWebSocketState.OPEN, gen, onStateChange)
                    initialMessage?.let { ws.send(it.toByteArray().toByteString()) }
                    onOpen?.invoke(reconnected)

                    val (closeCode, cleanClose) = closedSignal.await()
                    synchronized(lock) { if (socket === ws) socket = null }
                    if (!isCurrent(gen)) break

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
                    if (isCurrent(gen)) onError?.invoke(e)
                    if (!retryable || !canRetry(attempt)) break
                }

                transition(GappWebSocketState.RECONNECTING, gen, onStateChange)
                delay(backoffMs(attempt))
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

    fun close(code: Int = 1000, reason: String? = null) {
        val prevSocket: WebSocket?
        val prevJob: Job?
        synchronized(lock) {
            generation++
            prevSocket = socket
            prevJob = loopJob
            socket = null
            loopJob = null
            state = GappWebSocketState.CLOSED
        }
        prevJob?.cancel()
        prevSocket?.close(code, reason)
    }

    private suspend fun buildUpgradeRequest(): Request {
        val b = Request.Builder()
            .url(url)
            .header("Sec-WebSocket-Protocol", "gapp")
        headersProvider?.invoke()?.forEach { (k, v) -> b.header(k, v) }
        val tok = tokenProvider?.invoke()
        if (!tok.isNullOrEmpty()) {
            b.header("Authorization", "Bearer $tok")
        }
        return b.build()
    }

    private fun isCurrent(gen: Long): Boolean = synchronized(lock) { generation == gen }

    private fun transition(next: GappWebSocketState, gen: Long, cb: ((GappWebSocketState) -> Unit)?) {
        val changed = synchronized(lock) {
            if (generation != gen || state == next) false
            else {
                state = next
                true
            }
        }
        if (changed) cb?.invoke(next)
    }

    private fun canRetry(attempt: Int): Boolean {
        if (!reconnect) return false
        return maxReconnectAttempts == null || attempt < maxReconnectAttempts
    }

    private fun backoffMs(attempt: Int): Long {
        val base = min(
            maxReconnectDelayMs.toDouble(),
            initialReconnectDelayMs.toDouble() * 2.0.pow(attempt.toDouble()),
        )
        val jitter = 0.5 + Random.nextDouble() * 0.5
        return (base * jitter).toLong().coerceAtLeast(1L)
    }

    private suspend fun <T> withTimeoutOrRun(ms: Long, block: suspend () -> T): T =
        if (ms > 0L) withTimeout(ms) { block() } else block()

    companion object {
        fun isDefaultRetryable(code: Int): Boolean =
            code != 1000 && code != 1008 && code != 4401 && code != 4403 && code !in 4000..4099
    }
}
