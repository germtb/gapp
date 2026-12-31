package dev.gapp

import com.sun.net.httpserver.HttpServer
import dev.gapp.testproto.EchoClient
import dev.gapp.testproto.EchoMsg
import dev.gapp.testproto.EchoRpcEvent
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import java.net.InetSocketAddress
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertFalse
import kotlin.test.assertTrue

class GappClientTest {
    @Test
    fun parsesStructuredErrorEnvelopeAndFallback() {
        val err = GappErrorParser.parse(
            """{"code":"VALIDATION_ERROR","message":"invalid title","details":{"title":"required","tag":"too \"long\""}}""",
            400,
        )
        assertEquals(GappErrorCode.VALIDATION_ERROR, err.code)
        assertEquals("invalid title", err.message)
        assertEquals(400, err.httpStatus)
        assertEquals(mapOf("title" to "required", "tag" to "too \"long\""), err.details)

        val fallback = GappErrorParser.parse("upstream gateway error", 502)
        assertEquals(GappErrorCode.UNKNOWN, fallback.code)
        assertEquals("upstream gateway error", fallback.message)
        assertEquals(502, fallback.httpStatus)
    }

    @Test
    fun unaryRpcRoundtripAuthErrorsAndTimeout() = runBlocking {
        var gotPath = ""
        var gotContentType = ""
        var gotAuth = ""
        val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
        server.createContext("/rpc/") { ex ->
            gotPath = ex.requestURI.path
            gotContentType = ex.requestHeaders.getFirst("Content-Type") ?: ""
            gotAuth = ex.requestHeaders.getFirst("Authorization") ?: ""
            val body = ex.requestBody.readBytes()
            when {
                gotPath.endsWith("/Say") -> {
                    val req = EchoMsg.parseFrom(body)
                    val resp = EchoMsg.newBuilder().setText("echo:${req.text}").build().toByteArray()
                    ex.responseHeaders.add("Content-Type", "application/x-protobuf")
                    ex.sendResponseHeaders(200, resp.size.toLong())
                    ex.responseBody.use { it.write(resp) }
                }
                gotPath.endsWith("/Bad") -> {
                    val json = """{"code":"VALIDATION_ERROR","message":"bad input","details":{"text":"empty"}}""".toByteArray()
                    ex.responseHeaders.add("Content-Type", "application/json")
                    ex.sendResponseHeaders(400, json.size.toLong())
                    ex.responseBody.use { it.write(json) }
                }
                else -> {
                    val json = """{"code":"UNAUTHENTICATED","message":"expired"}""".toByteArray()
                    ex.responseHeaders.add("Content-Type", "application/json")
                    ex.sendResponseHeaders(401, json.size.toLong())
                    ex.responseBody.use { it.write(json) }
                }
            }
        }
        server.start()
        try {
            var unauthorizedCalls = 0
            val client = GappClient(
                baseUrl = "http://127.0.0.1:${server.address.port}",
                authToken = { "tok-abc" },
                onUnauthorized = { unauthorizedCalls++ },
            )
            val api = EchoClient(client)

            // 1. Binary protobuf roundtrip through generated EchoClient
            val out = api.say(EchoMsg.newBuilder().setText("hi").build())
            assertEquals("echo:hi", out.text)
            assertEquals("/rpc/Echo/Say", gotPath)
            assertEquals("application/x-protobuf", gotContentType)
            assertEquals("Bearer tok-abc", gotAuth)

            // 2. Validation error with details
            val valErr = assertFailsWith<GappRpcException> {
                api.bad()
            }
            assertEquals(GappErrorCode.VALIDATION_ERROR, valErr.code)
            assertEquals("empty", valErr.details["text"])

            // 3. 401 triggers onUnauthorized unless skipAuth=true
            assertFailsWith<GappRpcException> {
                api.secret()
            }
            assertEquals(1, unauthorizedCalls)

            assertFailsWith<GappRpcException> {
                api.secret(options = GappCallOptions(skipAuth = true))
            }
            assertEquals(1, unauthorizedCalls)
            assertEquals("", gotAuth)

            // 4. End-to-end deadline covers slow authToken
            val slowClient = GappClient(
                baseUrl = "http://127.0.0.1:${server.address.port}",
                authToken = {
                    delay(500)
                    "late"
                },
            )
            assertFailsWith<TimeoutCancellationException> {
                EchoClient(slowClient).say(options = GappCallOptions(timeoutMs = 30))
            }

            // 5. Terminal WebSocket close codes & shared default OkHttpClient
            assertFalse(GappWebSocket.isDefaultRetryable(1000))
            assertFalse(GappWebSocket.isDefaultRetryable(4400))
            assertFalse(GappWebSocket.isDefaultRetryable(4401))
            assertFalse(GappWebSocket.isDefaultRetryable(4403))
            assertFalse(GappWebSocket.isDefaultRetryable(4404))
            assertTrue(GappWebSocket.isDefaultRetryable(1006))
            assertTrue(GappWebSocket.isDefaultRetryable(4429))
            assertTrue(client.httpClient === slowClient.httpClient)

            // 6. GappStore + generated EchoRpcEvent dispatch, timeout delivery, caller cancel suppression, and actions
            data class EchoState(
                val sends: Int = 0,
                val cancels: Int = 0,
                val lastText: String = "",
                val errors: List<String> = emptyList(),
                val note: String = "",
            )
            class EchoStore : GappStore<EchoState, EchoRpcEvent, String>(EchoState(), EchoRpcEvent) {
                override fun reduceSendRpc(state: EchoState, send: GappRpcSend) =
                    state.copy(sends = state.sends + 1)

                override fun reduceCancelRpc(state: EchoState, send: GappRpcSend) =
                    state.copy(cancels = state.cancels + 1)

                override fun reduceRpc(state: EchoState, event: EchoRpcEvent): EchoState = when (event) {
                    is EchoRpcEvent.Say -> event.result.fold(
                        onSuccess = { state.copy(lastText = it.text) },
                        onFailure = { state.copy(errors = state.errors + it::class.simpleName.orEmpty()) },
                    )
                    is EchoRpcEvent.Bad -> event.result.fold(
                        onSuccess = { state },
                        onFailure = { state.copy(errors = state.errors + ((it as? GappRpcException)?.code?.name ?: "ERR")) },
                    )
                    is EchoRpcEvent.Secret, is EchoRpcEvent.Connect, is EchoRpcEvent.Watch -> state
                }

                override fun reduceAction(state: EchoState, action: String) = state.copy(note = action)
            }

            val store = client.register(EchoStore())
            api.say(EchoMsg.newBuilder().setText("stored").build())
            assertEquals("echo:stored", store.state.value.lastText)
            assertEquals(1, store.state.value.sends)

            assertFailsWith<GappRpcException> { api.bad() }
            assertEquals(listOf("VALIDATION_ERROR"), store.state.value.errors)

            store.dispatch("local-action")
            assertEquals("local-action", store.state.value.note)

            // Timeout reaches store; caller cancellation is suppressed
            val slowStore = slowClient.register(EchoStore())
            assertFailsWith<TimeoutCancellationException> {
                EchoClient(slowClient).say(options = GappCallOptions(timeoutMs = 30))
            }
            assertEquals(listOf("TimeoutCancellationException"), slowStore.state.value.errors)

            val slowApi = EchoClient(slowClient)
            val cancelJob = launch {
                slowApi.say(
                    request = EchoMsg.newBuilder().setText("target-1").build(),
                    options = GappCallOptions(timeoutMs = 5_000),
                )
            }
            delay(20)
            assertTrue(slowApi.isLoading(EchoClient.Method.Say))
            assertTrue(slowApi.isLoading(EchoClient.Method.Say) { it.text == "target-1" })
            assertFalse(slowApi.isLoading(EchoClient.Method.Say) { it.text == "other" })
            assertTrue(EchoClient.Method.Say in slowClient.loading.value)
            assertTrue(slowClient.loading.value.isLoading(EchoClient.Method.Say) { it.text == "target-1" })
            cancelJob.cancel()
            cancelJob.join()
            assertEquals(listOf("TimeoutCancellationException"), slowStore.state.value.errors)
            assertEquals(1, slowStore.state.value.cancels)
            assertFalse(slowApi.isLoading())
            assertFalse(slowClient.isLoading())

            client.unregister(store)
            api.say(EchoMsg.newBuilder().setText("after-unregister").build())
            assertEquals("echo:stored", store.state.value.lastText)
        } finally {
            server.stop(0)
        }
    }

    @Test
    fun liveServerUnaryAndWebSocketE2E() = runBlocking {
        val baseUrl = System.getenv("GAPP_TEST_SERVER_URL")
        if (baseUrl.isNullOrBlank()) return@runBlocking
        val serverName = System.getenv("GAPP_TEST_SERVER_NAME")?.ifBlank { null } ?: "go"

        var wsUnauthorized = 0
        val client = GappClient(
            baseUrl = baseUrl,
            authToken = { "valid-tok" },
            onUnauthorized = { wsUnauthorized++ },
        )
        val api = EchoClient(client)

        // 1. Live unary RPC + auth + validation details
        val say = api.say(EchoMsg.newBuilder().setText("kotlin").build())
        assertEquals("$serverName:kotlin:valid-tok", say.text)

        val valErr = assertFailsWith<GappRpcException> { api.bad() }
        assertEquals(GappErrorCode.VALIDATION_ERROR, valErr.code)
        assertEquals("required", valErr.details["text"])

        // 2. Live Go bidirectional WebSocket: server-first frame + echo + terminal 4401 close
        val gotWelcome = CompletableDeferred<String>()
        val gotEcho = CompletableDeferred<String>()
        val gotClosed = CompletableDeferred<Int>()
        val ws = api.connect(
            pingIntervalMs = 5_000L,
            maxReconnectAttempts = 1,
            onOpen = { socket, _ ->
                socket.send(EchoMsg.newBuilder().setText("ping-kt").build())
            },
            onMessage = { socket, msg ->
                when {
                    msg.text.startsWith("welcome:") -> gotWelcome.complete(msg.text)
                    msg.text.startsWith("echo:") -> {
                        gotEcho.complete(msg.text)
                        socket.send(EchoMsg.newBuilder().setText("kick").build())
                    }
                }
            },
            onClose = { _, code, _ -> gotClosed.complete(code) },
        )
        ws.connect()

        assertEquals("welcome:valid-tok", withTimeout(5_000) { gotWelcome.await() })
        assertEquals("echo:ping-kt", withTimeout(5_000) { gotEcho.await() })
        assertEquals(4401, withTimeout(5_000) { gotClosed.await() })
        delay(50)
        assertEquals(GappWebSocketState.CLOSED, ws.state)
        assertEquals(1, wsUnauthorized)
        ws.close()

        // 3. Live server-streaming WebSocket -> GappStore dispatch automatically (no onMessage callback!)
        class WatchStore : GappStore<List<String>, EchoRpcEvent, Nothing>(emptyList(), EchoRpcEvent) {
            override fun reduceRpc(state: List<String>, event: EchoRpcEvent): List<String> = when (event) {
                is EchoRpcEvent.Watch -> state + event.message.text
                else -> state
            }
        }
        val watchStore = client.register(WatchStore())
        val sub = api.watch(
            request = EchoMsg.newBuilder().setText("room-7").build(),
            reconnect = false,
        )
        sub.connect()
        withTimeout(5_000) {
            while (watchStore.state.value.size < 2) {
                delay(10)
            }
        }
        assertEquals(listOf("room-7:1", "room-7:2"), watchStore.state.value)
        sub.close()
    }
}
