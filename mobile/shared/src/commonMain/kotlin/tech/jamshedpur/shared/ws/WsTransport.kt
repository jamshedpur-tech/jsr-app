package tech.jamshedpur.shared.ws

import io.ktor.client.HttpClient
import io.ktor.client.plugins.timeout
import io.ktor.client.plugins.websocket.webSocketSession
import io.ktor.client.request.url
import io.ktor.websocket.Frame
import io.ktor.websocket.close
import io.ktor.websocket.readBytes
import jsr.v1.ClientFrame
import jsr.v1.ServerFrame
import kotlinx.coroutines.cancel

fun interface WsTransport {
    suspend fun open(): Connection

    interface Connection {
        suspend fun send(frame: ClientFrame)
        /** Throws [Closed] when the peer closes the connection. */
        suspend fun receive(): ServerFrame
        suspend fun close()
    }

    class Closed(val code: Int?, val reason: String = "") : Exception("WebSocket closed ($code)")
}

/** Borrows a WebSockets-enabled client (e.g. JsrApiClient.httpClient). */
class KtorWsTransport(private val client: HttpClient, private val url: String) : WsTransport {
    override suspend fun open(): WsTransport.Connection {
        val session = client.webSocketSession {
            url(this@KtorWsTransport.url)
            // The session watchdog owns idle detection, independent of HTTP request timeouts.
            timeout { socketTimeoutMillis = Long.MAX_VALUE }
        }
        return object : WsTransport.Connection {
            override suspend fun send(frame: ClientFrame) {
                session.send(Frame.Binary(true, frame.encode()))
            }

            override suspend fun receive(): ServerFrame {
                val result = session.incoming.receiveCatching()
                val frame = result.getOrNull() ?: run {
                    val reason = session.closeReason.await()
                    if (reason == null) result.exceptionOrNull()?.let { throw it }
                    throw WsTransport.Closed(reason?.code?.toInt(), reason?.message.orEmpty())
                }
                check(frame is Frame.Binary) { "Expected a binary WebSocket frame" }
                return ServerFrame.ADAPTER.decode(frame.readBytes())
            }

            override suspend fun close() {
                try {
                    session.close()
                } finally {
                    runCatching { session.cancel() }.getOrDefault(Unit)
                }
            }
        }
    }
}
