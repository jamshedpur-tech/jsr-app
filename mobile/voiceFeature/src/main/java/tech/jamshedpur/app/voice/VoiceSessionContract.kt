package tech.jamshedpur.app.voice

/** Phase 2 boundary for one LiveKit SFU room per voice channel. */
interface VoiceSessionContract {
    companion object {
        const val SERVER_URL = "wss://rtc.jamshedpur.tech"
    }

    enum class State { DISCONNECTED, CONNECTING, CONNECTED, RECONNECTING }

    val state: State
    val channelId: Long?
    val microphoneEnabled: Boolean

    /**
     * Connect muted using a short-lived, room-scoped grant issued by core-api.
     * Never persist or log the grant. Reject a second join until leave completes.
     * Failure or cancellation must release the room and restore DISCONNECTED.
     */
    suspend fun join(channelId: Long, accessToken: String)

    /** Publishing requires a connected room and the user's microphone permission. */
    suspend fun setMicrophoneEnabled(enabled: Boolean)

    /** Idempotently stop capture, disconnect and release audio resources. */
    suspend fun leave()
}
