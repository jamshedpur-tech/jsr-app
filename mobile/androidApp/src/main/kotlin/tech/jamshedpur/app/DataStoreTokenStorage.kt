package tech.jamshedpur.app

import android.content.Context
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.longPreferencesKey
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.preferencesDataStore
import java.util.UUID
import kotlinx.coroutines.flow.first
import tech.jamshedpur.shared.network.StoredTokens
import tech.jamshedpur.shared.network.TokenStorage

private val Context.session by preferencesDataStore("jsr_session")

class DataStoreTokenStorage(context: Context, profile: String = "") : TokenStorage {
    private val store = context.applicationContext.session
    private val access = stringPreferencesKey("${profile}accessToken")
    private val refresh = stringPreferencesKey("${profile}refreshToken")
    private val expiry = longPreferencesKey("${profile}accessExpiresAtMs")
    private val login = stringPreferencesKey("${profile}login")
    private val device = stringPreferencesKey("deviceId")

    // A queued upload must never run under a later login, even on the same device.
    suspend fun loginId(): String? = store.data.first()[login]

    suspend fun deviceId(): String = checkNotNull(store.edit {
        if (it[device] == null) it[device] = UUID.randomUUID().toString()
    }[device])

    override suspend fun read(): StoredTokens? {
        val data = store.data.first()
        return StoredTokens(
            data[access] ?: return null,
            data[refresh] ?: return null,
            data[expiry] ?: return null,
            data[device] ?: return null,
        )
    }

    override suspend fun write(tokens: StoredTokens?) {
        store.edit {
            if (tokens == null) {
                it.remove(login)
                it.remove(access)
                it.remove(refresh)
                it.remove(expiry)
            } else {
                if (it[login] == null) it[login] = UUID.randomUUID().toString()
                it[device] = tokens.deviceId
                it[access] = tokens.accessToken
                it[refresh] = tokens.refreshToken
                it[expiry] = tokens.accessExpiresAtMs
            }
        }
    }
}
