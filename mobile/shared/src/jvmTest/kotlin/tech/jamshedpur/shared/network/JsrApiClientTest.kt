package tech.jamshedpur.shared.network

import io.ktor.client.engine.mock.*
import io.ktor.http.*
import io.ktor.utils.io.ByteChannel
import io.ktor.utils.io.ByteReadChannel
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.util.concurrent.atomic.AtomicInteger
import java.util.zip.GZIPOutputStream
import jsr.v1.*
import kotlin.test.*
import kotlinx.coroutines.*

class JsrApiClientTest {
    private val initial = StoredTokens("old", "refresh", 1, "device")
    private val storage = InMemoryTokenStorage(initial)
    private val expired = AtomicInteger()
    private val rotated = AuthTokens("new", "next", 2)
    private val otp = OtpRequest("user@example.test")
    private val result = OtpRequestResponse(30, "12345678".repeat(8))

    private fun withClient(handler: MockRequestHandler, test: suspend CoroutineScope.(JsrApiClient) -> Unit) {
        MockEngine(handler).use { engine ->
            JsrApiClient("https://api.example.test", storage, engine) { expired.incrementAndGet() }.use { api ->
                runBlocking { withTimeout(10_000) { test(api) } }
            }
        }
    }

    @Test
    fun binaryProtobufRoundTrip() = withClient({ request ->
        assertEquals(HttpMethod.Post, request.method)
        assertEquals("/v1/auth/otp/request", request.url.encodedPath)
        assertNull(request.headers[HttpHeaders.Authorization])
        assertEquals("application/x-protobuf", request.body.contentType.toString())
        assertEquals("application/x-protobuf", request.headers[HttpHeaders.Accept])
        assertContentEquals(otp.encode(), request.body.toByteArray())
        respond(result.encode(), headers = headersOf(HttpHeaders.ContentType, "application/x-protobuf"))
    }) { api ->
        assertEquals(result, api.requestOtp(otp))
    }

    @Test
    fun concurrentUnauthorizedRequestsShareOneRefresh() = concurrentRefresh(HttpStatusCode.OK)

    @Test
    fun rejectedRefreshClearsStorageAndExpiresSessionOnce() = concurrentRefresh(HttpStatusCode.Unauthorized)

    private fun concurrentRefresh(status: HttpStatusCode) {
        val count = 12
        val originals = AtomicInteger()
        val refreshes = AtomicInteger()
        val replays = AtomicInteger()
        val ready = CompletableDeferred<Unit>()
        withClient({ request ->
            val auth = request.headers[HttpHeaders.Authorization]
            when (request.url.encodedPath) {
                "/v1/auth/refresh" -> {
                    assertNull(auth)
                    assertEquals(RefreshTokenRequest("refresh", "device"),
                        RefreshTokenRequest.ADAPTER.decode(request.body.toByteArray()))
                    refreshes.incrementAndGet()
                    respond(rotated.encode(), status)
                }
                "/v1/bootstrap" -> when (auth) {
                    "Bearer old" -> {
                        // Every caller must have captured the same session before the first 401.
                        if (originals.incrementAndGet() == count) ready.complete(Unit)
                        ready.await()
                        respondError(HttpStatusCode.Unauthorized)
                    }
                    "Bearer new" -> {
                        replays.incrementAndGet()
                        respond(BootstrapResponse(server_time_ms = 42).encode())
                    }
                    else -> fail("Unexpected bearer")
                }
                else -> fail("Unexpected path")
            }
        }) { api ->
            List(count) {
                async {
                    if (status == HttpStatusCode.OK) {
                        assertEquals(42L, api.bootstrap().server_time_ms)
                    } else {
                        assertEquals(status, assertFailsWith<ApiException> { api.bootstrap() }.status)
                    }
                }
            }.awaitAll()
            assertEquals(count, originals.get())
            assertEquals(1, refreshes.get())
            if (status == HttpStatusCode.OK) {
                assertEquals(count, replays.get())
                assertEquals("next", storage.read()?.refreshToken)
                assertEquals(0, expired.get())
            } else {
                assertEquals(0, replays.get())
                assertNull(storage.read())
                assertEquals(1, expired.get())
            }
        }
    }

    @Test
    fun unavailableRefreshPreservesTokens() = withClient({ request ->
        if (request.url.encodedPath == "/v1/auth/refresh") respondError(HttpStatusCode.ServiceUnavailable)
        else respondError(HttpStatusCode.Unauthorized)
    }) { api ->
        assertEquals(HttpStatusCode.ServiceUnavailable, assertFailsWith<ApiException> { api.bootstrap() }.status)
        assertSame(initial, storage.read())
        assertEquals(0, expired.get())
    }

    @Test
    fun replayUnauthorizedStopsAfterOneRetry() {
        val calls = AtomicInteger()
        withClient({ request ->
            when (calls.incrementAndGet()) {
                1, 3 -> respondError(HttpStatusCode.Unauthorized)
                2 -> {
                    assertEquals("/v1/auth/refresh", request.url.encodedPath)
                    respond(rotated.encode())
                }
                else -> fail("Retried a replay")
            }
        }) { api ->
            assertEquals(HttpStatusCode.Unauthorized, assertFailsWith<ApiException> { api.bootstrap() }.status)
            assertEquals(3, calls.get())
        }
    }

    @Test
    fun slowFailingLogoutDoesNotBlockSignedOutRequests() {
        val started = CompletableDeferred<Unit>()
        val release = CompletableDeferred<Unit>()
        withClient({ request ->
            if (request.url.encodedPath == "/v1/auth/logout") {
                assertEquals("Bearer old", request.headers[HttpHeaders.Authorization])
                assertEquals(LogoutRequest("refresh", "device"), LogoutRequest.ADAPTER.decode(request.body.toByteArray()))
                started.complete(Unit)
                release.await()
                throw IOException("offline")
            }
            assertNull(request.headers[HttpHeaders.Authorization])
            respond(BootstrapResponse().encode())
        }) { api ->
            val logout = async { api.logout() }
            started.await()
            assertNull(storage.read())
            api.bootstrap()
            release.complete(Unit)
            logout.await()
        }
    }

    // Independent gzip and libzstd encodings of result. The latter uses a sequence match.
    private val frames = mapOf(
        "gzip" to "1f8b08000000000002ffe390137230343236313533b7209706003799b52d44000000".hexToByteArray(),
        "zstd" to "28b52ffd204495000060081e124031323334353637380100dd5992".hexToByteArray(),
    )

    private fun encoded(encoding: String, data: ByteArray, test: suspend (JsrApiClient) -> Unit) =
        withClient({
            respond(ByteReadChannel(data), headers = headersOf(HttpHeaders.ContentEncoding, encoding))
        }) { api -> test(api) }

    @Test
    fun decodesGoldenFrames() {
        for ((encoding, frame) in frames) encoded(encoding, frame) { api ->
            assertEquals(result, api.requestOtp(otp))
        }
    }

    @Test
    fun rejectsTruncatedFrames() {
        for ((encoding, frame) in frames) {
            for (length in 0 until frame.size) {
                encoded(encoding, frame.copyOf(length)) { api ->
                    val error = assertFails { api.requestOtp(otp) }
                    assertTrue(error is IOException || error is IllegalArgumentException, error.toString())
                }
            }
        }
    }

    @Test
    fun rejectsOversizedContentLengthBeforeReading() = withClient({
        // The channel never produces bytes. A buffering implementation would time out.
        respond(ByteChannel(), headers = headersOf(
            HttpHeaders.ContentEncoding to listOf("gzip"),
            HttpHeaders.ContentLength to listOf("16777217"),
        ))
    }) { api ->
        assertFailsWith<IllegalArgumentException> { api.requestOtp(otp) }
    }

    @Test
    fun rejectsExpansionPast16MiB() {
        val block = ByteArray(128 * 1024)
        val gzip = ByteArrayOutputStream().apply {
            GZIPOutputStream(this).use { stream ->
                repeat(128) { stream.write(block) }
                stream.write(0)
            }
        }
        // Unknown frame size, 128 RLE blocks of 128 KiB and one final byte.
        val zstd = ByteArrayOutputStream().apply {
            write("28b52ffd0038".hexToByteArray())
            repeat(128) { write(byteArrayOf(2, 0, 16, 0)) }
            write(byteArrayOf(11, 0, 0, 0))
        }
        for ((encoding, stream) in listOf("gzip" to gzip, "zstd" to zstd)) {
            encoded(encoding, stream.toByteArray()) { api ->
                assertFailsWith<IllegalArgumentException> { api.requestOtp(otp) }
            }
        }
    }

    @Test
    fun capsInputWithoutContentLength() = encoded("gzip", ByteArray(16 * 1024 * 1024 + 1)) { api ->
        assertEquals("Response exceeds 16 MiB", assertFailsWith<IllegalArgumentException> { api.requestOtp(otp) }.message)
    }
}
