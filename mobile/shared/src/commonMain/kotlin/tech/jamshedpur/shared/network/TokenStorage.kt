package tech.jamshedpur.shared.network

import kotlinx.coroutines.flow.MutableStateFlow

/** Store a complete rotation atomically. A null snapshot means signed out. */
interface TokenStorage {
    suspend fun read(): StoredTokens?
    suspend fun write(tokens: StoredTokens?)
}

class StoredTokens(
    val accessToken: String,
    val refreshToken: String,
    val accessExpiresAtMs: Long,
    val deviceId: String,
)

class InMemoryTokenStorage(initial: StoredTokens? = null) : TokenStorage {
    private val current = MutableStateFlow(initial)

    override suspend fun read(): StoredTokens? = current.value

    override suspend fun write(tokens: StoredTokens?) {
        current.value = tokens
    }
}
