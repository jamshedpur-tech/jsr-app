package tech.jamshedpur.shared.network

import io.ktor.client.engine.HttpClientEngine

expect object HttpEngineFactory {
    fun create(): HttpClientEngine
}
