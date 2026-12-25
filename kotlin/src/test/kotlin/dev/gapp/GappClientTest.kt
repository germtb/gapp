package dev.gapp

import com.sun.net.httpserver.HttpServer
import dev.gapp.testproto.EchoMsg
import kotlinx.coroutines.TimeoutCancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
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
                gotPath.endsWith("/Echo") -> {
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
                tokenProvider = { "tok-abc" },
                onUnauthorized = { unauthorizedCalls++ },
            )

            // 1. Binary protobuf roundtrip
            val out = client.call(
                "test.echo.Echo/Echo",
                EchoMsg.newBuilder().setText("hi").build(),
                EchoMsg.parser(),
            )
            assertEquals("echo:hi", out.text)
            assertEquals("/rpc/test.echo.Echo/Echo", gotPath)
            assertEquals("application/x-protobuf", gotContentType)
            assertEquals("Bearer tok-abc", gotAuth)

            // 2. Validation error with details
            val valErr = assertFailsWith<GappRpcException> {
                client.call("test.echo.Echo/Bad", EchoMsg.getDefaultInstance(), EchoMsg.parser())
            }
            assertEquals(GappErrorCode.VALIDATION_ERROR, valErr.code)
            assertEquals("empty", valErr.details["text"])

            // 3. 401 triggers onUnauthorized unless skipAuth=true
            assertFailsWith<GappRpcException> {
                client.call("test.echo.Echo/Secret", EchoMsg.getDefaultInstance(), EchoMsg.parser())
            }
            assertEquals(1, unauthorizedCalls)

            assertFailsWith<GappRpcException> {
                client.call(
                    "test.echo.Echo/Secret",
                    EchoMsg.getDefaultInstance(),
                    EchoMsg.parser(),
                    GappCallOptions(skipAuth = true),
                )
            }
            assertEquals(1, unauthorizedCalls)
            assertEquals("", gotAuth)

            // 4. End-to-end deadline covers slow tokenProvider
            val slowClient = GappClient(
                baseUrl = "http://127.0.0.1:${server.address.port}",
                tokenProvider = {
                    delay(500)
                    "late"
                },
            )
            assertFailsWith<TimeoutCancellationException> {
                slowClient.call(
                    "test.echo.Echo/Echo",
                    EchoMsg.getDefaultInstance(),
                    EchoMsg.parser(),
                    GappCallOptions(timeoutMs = 30),
                )
            }

            // 5. Terminal WebSocket close codes
            assertFalse(GappWebSocket.isDefaultRetryable(1000))
            assertFalse(GappWebSocket.isDefaultRetryable(4401))
            assertTrue(GappWebSocket.isDefaultRetryable(1006))
        } finally {
            server.stop(0)
        }
    }
}
