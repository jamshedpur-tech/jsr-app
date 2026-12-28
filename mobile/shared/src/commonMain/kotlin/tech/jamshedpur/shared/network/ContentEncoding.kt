package tech.jamshedpur.shared.network

import io.ktor.client.plugins.api.createClientPlugin
import io.ktor.client.statement.HttpResponse
import io.ktor.client.statement.bodyAsBytes
import io.ktor.http.HttpHeaders
import okio.Buffer
import okio.GzipSource


// The shared module includes Ktor core and Okio, without ktor-client-encoding.
internal val ContentEncoding = createClientPlugin("ContentEncoding") {
    onRequest { request, _ ->
        request.headers.append(HttpHeaders.AcceptEncoding, "zstd, gzip")
    }
}

internal suspend fun HttpResponse.protobufBytes(): ByteArray {
    val bytes = bodyAsBytes()
    return when (headers[HttpHeaders.ContentEncoding]?.lowercase()) {
        "zstd" -> ZstdFrame(bytes).decode()
        "gzip" -> GzipSource(Buffer().write(bytes)).use { source ->
            val output = Buffer()
            while (source.read(output, 8192) != -1L) {
                require(output.size <= MAX_RESPONSE)
            }
            output.readByteArray()
        }
        null, "identity" -> bytes
        else -> error("Unsupported content encoding")
    }
}

internal const val MAX_RESPONSE = 16 * 1024 * 1024
