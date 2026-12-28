package tech.jamshedpur.shared.network

import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.engine.darwin.Darwin

actual object HttpEngineFactory {
    actual fun create(): HttpClientEngine = Darwin.create()
}
