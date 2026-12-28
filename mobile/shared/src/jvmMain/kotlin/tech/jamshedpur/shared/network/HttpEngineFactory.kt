package tech.jamshedpur.shared.network

import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.okhttp.OkHttp

actual object HttpEngineFactory {
    actual fun create(): HttpClientEngine = OkHttp.create()
}
