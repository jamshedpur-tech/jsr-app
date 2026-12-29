package tech.jamshedpur.shared.network

import com.squareup.wire.ProtoAdapter
import io.ktor.client.HttpClient
import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.client.request.accept
import io.ktor.client.request.bearerAuth
import io.ktor.client.request.prepareRequest
import io.ktor.client.request.setBody
import io.ktor.http.ContentType
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.contentType
import io.ktor.http.isSuccess
import jsr.v1.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

class ApiException(val status: HttpStatusCode) : Exception("API returned HTTP ${status.value}")

private val protobuf = ContentType("application", "x-protobuf")

/** One client per session store. The caller retains ownership of an injected engine. */
class JsrApiClient(
    baseUrl: String,
    private val tokenStorage: TokenStorage = InMemoryTokenStorage(),
    engine: HttpClientEngine? = null,
    private val onSessionExpired: () -> Unit = {},
) : AutoCloseable {
    private val root = baseUrl.trimEnd('/') + "/v1"
    private val ownedEngine = if (engine == null) HttpEngineFactory.create() else null
    val httpClient = HttpClient(engine ?: checkNotNull(ownedEngine)) {
        followRedirects = false
        install(WebSockets)
        install(HttpTimeout) {
            connectTimeoutMillis = 10_000
            socketTimeoutMillis = 30_000
            requestTimeoutMillis = 45_000
        }
        install(ContentEncoding)
    }

    override fun close() {
        httpClient.close()
        ownedEngine?.close()
    }

    private val sessionLock = Mutex()
    // Never replay an outstanding mutation under a subsequent login.
    private var login = 0L
    // Only requests that started together retain the result of a failed rotation.
    private class Rotation(val login: Long) {
        var result: Result<AuthTokens>? = null
    }
    private var rotation = Rotation(login)

    private suspend fun store(tokens: AuthTokens, deviceId: String) {
        check(tokens.access_token.isNotBlank() && tokens.refresh_token.isNotBlank()) {
            "Incomplete authentication response"
        }
        tokenStorage.write(StoredTokens(tokens.access_token, tokens.refresh_token, tokens.access_expires_at_ms, deviceId))
    }

    private suspend fun signIn(path: String, body: ByteArray, deviceId: String): AuthTokens {
        val tokens = post(path, body, AuthTokens.ADAPTER, authenticated = false)
        sessionLock.withLock {
            store(tokens, deviceId)
            login++
            rotation = Rotation(login)
        }
        return tokens
    }

    suspend fun authGoogle(request: GoogleAuthRequest) =
        signIn("/auth/google", request.encode(), request.device_id)

    suspend fun requestOtp(request: OtpRequest) =
        post("/auth/otp/request", request.encode(), OtpRequestResponse.ADAPTER, authenticated = false)

    suspend fun verifyOtp(request: OtpVerifyRequest) =
        signIn("/auth/otp/verify", request.encode(), request.device_id)

    suspend fun refreshTokens(): AuthTokens {
        val (attempt, current) = snapshot()
        return rotate(attempt, checkNotNull(current) { "No active session" })
    }

    private suspend fun snapshot() = sessionLock.withLock { rotation to tokenStorage.read() }

    private suspend fun rotate(attempt: Rotation, previous: StoredTokens): AuthTokens {
        var expired = false
        try {
            return sessionLock.withLock {
                if (attempt.login != login) throw ApiException(HttpStatusCode.Unauthorized)
                attempt.result?.let { return@withLock it.getOrThrow() }
                val current = tokenStorage.read()
                if (current == null || current.refreshToken != previous.refreshToken ||
                    current.deviceId != previous.deviceId
                ) throw ApiException(HttpStatusCode.Unauthorized)

                val request = RefreshTokenRequest(current.refreshToken, current.deviceId)
                val result = try {
                    val tokens = post("/auth/refresh", request.encode(), AuthTokens.ADAPTER, authenticated = false)
                    store(tokens, current.deviceId)
                    Result.success(tokens)
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (failure: Exception) {
                    // Preserve credentials on network failures and temporary server errors.
                    if (failure is ApiException && failure.status.value in listOf(400, 401, 403)) {
                        clearSession()
                        expired = true
                    }
                    Result.failure(failure)
                }
                attempt.result = result
                rotation = Rotation(login)
                result.getOrThrow()
            }
        } finally {
            if (expired) onSessionExpired()
        }
    }

    private suspend fun clearSession() {
        tokenStorage.write(null)
        login++
        rotation = Rotation(login)
    }

    suspend fun logout() {
        val current = sessionLock.withLock {
            val tokens = tokenStorage.read() ?: return
            clearSession()
            tokens
        }
        try {
            val body = LogoutRequest(current.refreshToken, current.deviceId).encode()
            exchange(HttpMethod.Post, "/auth/logout", body, current.accessToken)
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            // Remote revocation is best effort. Local logout is already complete.
        }
    }

    suspend fun bootstrap() = get("/bootstrap", BootstrapResponse.ADAPTER)

    suspend fun sync(request: SyncRequest) = post("/sync", request.encode(), SyncResponse.ADAPTER)

    suspend fun sendMessage(request: SendMessageRequest) =
        post("/messages", request.encode(), Message.ADAPTER)

    suspend fun editMessage(request: EditMessageRequest) =
        call(HttpMethod.Patch, "/messages/${request.message_id}", request.encode(), Message.ADAPTER)

    suspend fun deleteMessage(request: DeleteMessageRequest) {
        send(HttpMethod.Delete, "/messages/${request.message_id}", request.encode(), true)
    }

    suspend fun toggleReaction(request: ToggleReactionRequest) =
        post("/messages/${request.message_id}/reactions", request.encode(), ReactionUpdated.ADAPTER)

    suspend fun getChannelHistory(channelId: Long, before: Long? = null, limit: Int? = null): HistoryResponse {
        val query = listOfNotNull(before?.let { "before=$it" }, limit?.let { "limit=$it" })
        val suffix = if (query.isEmpty()) "" else query.joinToString("&", prefix = "?")
        return get("/channels/$channelId/history$suffix", HistoryResponse.ADAPTER)
    }

    suspend fun discoverCommunities() = get("/communities/discover", DiscoverCommunitiesResponse.ADAPTER)

    suspend fun createCommunity(request: CreateCommunityRequest) =
        post("/communities", request.encode(), Community.ADAPTER)

    suspend fun joinCommunity(request: JoinCommunityRequest) =
        post("/communities/join", request.encode(), Community.ADAPTER)

    suspend fun createChannel(request: CreateChannelRequest) =
        post("/communities/${request.community_id}/channels", request.encode(), Channel.ADAPTER)

    suspend fun getMembers(communityId: Long) = get("/communities/$communityId/members", MembersResponse.ADAPTER)

    suspend fun updateProfile(request: UpdateProfileRequest) =
        call(HttpMethod.Patch, "/me", request.encode(), UserProfile.ADAPTER)

    suspend fun registerDevice(request: RegisterDeviceRequest) {
        send(HttpMethod.Post, "/devices/push-token", request.encode(), true)
    }

    /** A non-zero [mapPinId] reports a Radar pin and overrides `request.map_pin_id`. */
    suspend fun createReport(request: CreateReportRequest, mapPinId: Long = 0L): ReportResponse {
        val body = if (mapPinId != 0L) request.copy(map_pin_id = mapPinId) else request
        return post("/reports", body.encode(), ReportResponse.ADAPTER)
    }

    /** [sinceMs] is the previous `next_since_ms`; 0 requests a full snapshot. */
    suspend fun getMapPins(sinceMs: Long = 0L): ListMapPinsResponse {
        require(sinceMs >= 0)
        return get("/map/pins?since=$sinceMs", ListMapPinsResponse.ADAPTER)
    }

    suspend fun createMapPin(request: CreateMapPinRequest): MapPin =
        post("/map/pins", request.encode(), MapPin.ADAPTER)

    /** [value] is +1 (confirm) or -1 (clear). */
    suspend fun voteMapPin(pinId: Long, value: Int): VoteMapPinResponse =
        post("/map/pins/$pinId/vote", VoteMapPinRequest(pin_id = pinId, value_ = value).encode(),
            VoteMapPinResponse.ADAPTER)

    suspend fun deleteMapPin(pinId: Long) {
        send(HttpMethod.Delete, "/map/pins/$pinId", null, true)
    }

    suspend fun presignMedia(request: PresignMediaRequest) =
        post("/media/presign", request.encode(), PresignMediaResponse.ADAPTER)

    private suspend fun <T> get(path: String, adapter: ProtoAdapter<T>) =
        call(HttpMethod.Get, path, null, adapter)

    private suspend fun <T> post(path: String, body: ByteArray, adapter: ProtoAdapter<T>, authenticated: Boolean = true) =
        call(HttpMethod.Post, path, body, adapter, authenticated)

    private suspend fun <T> call(
        method: HttpMethod,
        path: String,
        body: ByteArray?,
        adapter: ProtoAdapter<T>,
        authenticated: Boolean = true,
    ): T = adapter.decode(send(method, path, body, authenticated))

    private suspend fun send(method: HttpMethod, path: String, body: ByteArray?, authenticated: Boolean): ByteArray {
        if (!authenticated) return exchange(method, path, body, null).requireSuccess()
        val (attempt, tokens) = snapshot()
        val response = exchange(method, path, body, tokens?.accessToken)
        if (response.status != HttpStatusCode.Unauthorized || tokens == null) return response.requireSuccess()

        val refreshed = rotate(attempt, tokens)
        return exchange(method, path, body, refreshed.access_token).requireSuccess()
    }

    private suspend fun exchange(method: HttpMethod, path: String, body: ByteArray?, access: String?) =
        httpClient.prepareRequest(root + path) {
            this.method = method
            accept(protobuf)
            if (access != null) bearerAuth(access)
            if (body != null) {
                contentType(protobuf)
                setBody(body)
            }
        }.execute { response ->
            // Consume the channel here, before Ktor can buffer an unbounded body.
            val bytes = if (response.status.isSuccess()) response.protobufBytes() else null
            Reply(response.status, bytes)
        }

    private class Reply(val status: HttpStatusCode, val bytes: ByteArray?) {
        fun requireSuccess(): ByteArray = bytes ?: throw ApiException(status)
    }
}
