package tech.jamshedpur.app

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import coil3.network.ktor3.KtorNetworkFetcherFactory
import jsr.v1.Attachment
import jsr.v1.CommunityMember
import jsr.v1.UserProfile
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.auth.*
import tech.jamshedpur.app.ui.chat.*
import tech.jamshedpur.app.ui.discover.DiscoverCommunitiesScreen
import tech.jamshedpur.app.ui.intro.IntroSplashScreen
import tech.jamshedpur.app.ui.media.*
import tech.jamshedpur.app.ui.members.MemberDrawerSheet
import tech.jamshedpur.app.ui.members.MemberProfileDialog
import tech.jamshedpur.app.ui.members.publicHandle
import tech.jamshedpur.app.ui.moderation.ReportModerationSheet
import tech.jamshedpur.app.ui.moderation.ReportTarget
import tech.jamshedpur.app.ui.profile.ProfileSettingsScreen
import tech.jamshedpur.app.ui.radar.GeoFix
import tech.jamshedpur.app.ui.radar.LocationOutcome
import tech.jamshedpur.app.ui.radar.OneShotLocation
import tech.jamshedpur.app.ui.radar.RadarActions
import tech.jamshedpur.app.ui.radar.RadarScreen
import tech.jamshedpur.app.ui.radar.failureMessage
import tech.jamshedpur.app.ui.shell.*
import tech.jamshedpur.app.ui.theme.*
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.LatLng
import tech.jamshedpur.map.tiles.RasterTileSource
import tech.jamshedpur.map.tiles.TileSource
import tech.jamshedpur.shared.db.JsrQueries
import tech.jamshedpur.shared.db.Pending_upload
import tech.jamshedpur.shared.state.*
import kotlin.time.Clock
import kotlin.uuid.Uuid

@Composable
fun JsrApp(
    container: JsrAppContainer,
    skipIntroInitially: Boolean = false,
    showDevQuickLogin: Boolean = false,
    onPickImageAttachment: ((onPicked: (localUri: String, fileName: String, sizeBytes: Long) -> Unit) -> Unit)? = null,
    onGoogleSignInRequested: ((onIdToken: (String) -> Unit) -> Unit)? = null,
    mediaBaseUrl: String = "https://cdn.jamshedpur.tech",
    tileBaseUrl: String = "",
    location: OneShotLocation? = null,
    onRegisterBackHandler: ((onBack: (() -> Unit)?) -> Unit)? = null,
) {
    JsrTheme {
        InstallJsrImageLoader { add(KtorNetworkFetcherFactory()) }
        var intro by rememberSaveable { mutableStateOf(!skipIntroInitially) }
        AnimatedContent(
            targetState = intro,
            modifier = Modifier.fillMaxSize().background(CanvasBlack),
            transitionSpec = { fadeIn(tween(180)) togetherWith fadeOut(tween(120)) },
            label = "Intro",
        ) { showingIntro ->
            if (showingIntro) {
                IntroSplashScreen(skipImmediately = false, onFinished = { intro = false })
            } else key(container) {
                val auth by container.authStore.state.collectAsState()
                if (!auth.isAuthenticated || auth.needsOnboarding) {
                    SignIn(container.authStore, auth, showDevQuickLogin, onGoogleSignInRequested)
                } else key(container.workspaceStore) {
                    Workspace(container, auth, onPickImageAttachment, mediaBaseUrl, tileBaseUrl, location,
                        onRegisterBackHandler)
                }
            }
        }
    }
}

@Composable
private fun SignIn(store: AuthStore, auth: AuthStoreState, showDev: Boolean, google: (((String) -> Unit) -> Unit)?) {
    val user = auth.currentUser
    var draft by remember(user?.id) {
        mutableStateOf(AuthUiState(
            step = if (auth.otpSent) AuthStep.OTP_VERIFY else AuthStep.LANDING,
            email = auth.email,
            displayName = user?.display_name.orEmpty(),
            handle = user?.handle.orEmpty().takeUnless { it == "u_${user?.id}" }.orEmpty(),
        ))
    }
    val scope = rememberCoroutineScope()
    AuthScreen(auth.toAuthUiState(draft, showDev), showDevQuickLogin = showDev, onAction = { action ->
        store.clearError()
        draft = draft.copy(error = null)
        when (action) {
            is AuthAction.EmailChanged -> draft = draft.copy(email = action.value)
            AuthAction.RequestOtp, AuthAction.Resend -> {
                draft = draft.copy(step = AuthStep.OTP_VERIFY, email = draft.email.trim(), otp = "",
                    otpRequestId = draft.otpRequestId + 1)
                store.requestOtp(draft.email)
            }
            AuthAction.ChangeEmail -> draft = draft.copy(step = AuthStep.LANDING, otp = "")
            is AuthAction.OtpChanged -> draft = draft.copy(otp = action.value)
            AuthAction.Verify -> store.verifyOtp(draft.email, draft.otp)
            AuthAction.GoogleSignIn -> if (google == null) {
                draft = draft.copy(error = "Google sign-in is unavailable on this device.")
            } else google { token -> scope.launch { store.signInWithGoogle(token) } }
            AuthAction.DevQuickLogin -> if (showDev) store.devQuickSignIn("bistupur@example.test", "Bistupur Dev")
            is AuthAction.NameChanged -> draft = draft.copy(displayName = action.value)
            is AuthAction.HandleChanged -> draft = draft.copy(handle = action.value)
            is AuthAction.LocalityChanged -> draft = draft.copy(locality = action.value)
            AuthAction.ToggleBuilder -> draft = draft.copy(builder = !draft.builder)
            AuthAction.Enter -> store.completeOnboarding(draft.displayName, draft.handle)
        }
    })
}

private typealias ImagePicker = ((String, String, Long) -> Unit) -> Unit

private enum class Panel { Discover, Profile, Members }

@Suppress("DEPRECATION") // Common Compose text clipboard API.
@Composable
private fun Workspace(
    container: JsrAppContainer,
    auth: AuthStoreState,
    picker: ImagePicker?,
    mediaBaseUrl: String,
    tileBaseUrl: String,
    location: OneShotLocation?,
    registerBack: ((onBack: (() -> Unit)?) -> Unit)?,
) {
    val store = container.workspaceStore
    val workspace by store.state.collectAsState()
    val shell = remember(workspace, auth.currentUser) { workspace.toShellUiState(auth.currentUser) }
    val clipboard = LocalClipboardManager.current
    val copy: (String) -> Unit = { clipboard.setText(AnnotatedString(it)) }
    val notices = remember { SnackbarHostState() }
    val scope = rememberCoroutineScope()
    val notify: (String) -> Unit = { scope.launch { notices.showSnackbar(it) } }
    var panel by remember { mutableStateOf<Panel?>(null) }
    var report by remember { mutableStateOf<ReportTarget?>(null) }
    var member by remember { mutableStateOf<CommunityMember?>(null) }
    var image by remember { mutableStateOf<MediaAttachmentUi?>(null) }
    val chatListStates = remember { mutableMapOf<Long, LazyListState>() }
    val close = { panel = null }
    val reportMember: (CommunityMember) -> Unit = {
        member = null
        close()
        report = ReportTarget.User(it.user_id, publicHandle(it.handle) ?: it.display_name)
    }

    var radarOpen by rememberSaveable { mutableStateOf(false) }
    val radar = container.mapRadarStore
    val tileSource = remember(tileBaseUrl) {
        tileBaseUrl.takeIf { it.isNotBlank() }?.let {
            if ("{z}" in it) {
                RasterTileSource(baseUrl = it.substringBefore("/{z}"), urlTemplate = it)
            } else {
                RasterTileSource(it)
            }
        }
    }
    val currentRegisterBack by rememberUpdatedState(registerBack)
    DisposableEffect(radar, radarOpen) {
        if (!radarOpen) return@DisposableEffect onDispose {}
        radar.enter()
        currentRegisterBack?.invoke { radarOpen = false }
        onDispose {
            currentRegisterBack?.invoke(null)
            radar.exit()
        }
    }

    LaunchedEffect(workspace.error, auth.errorMessage) {
        (workspace.error ?: auth.errorMessage)?.let { notices.showSnackbar(it) }
    }
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val permanentPane = maxWidth >= ExpandedShellMinWidth
        MainShellScreen(
            state = shell,
            onSelectCommunity = store::selectCommunity,
            onSelectChannel = {
                radarOpen = false
                store.selectChannel(it)
            },
            onCreateCommunity = { store.createCommunity(it.name, it.description, it.category, it.isPublic) },
            onJoinCommunity = store::joinCommunity,
            onCopyInviteCode = copy,
            onShareInvite = {
                copy("Join ${it.name} on jamshedpur.tech with invite code ${it.inviteCode}")
                notify("Invitation copied")
            },
            onDiscover = { panel = Panel.Discover },
            onOpenProfile = { panel = Panel.Profile },
            onOpenSettings = { panel = Panel.Profile },
            onOpenMembers = { panel = Panel.Members },
            isRadarActive = radarOpen,
            onOpenRadar = { radarOpen = true },
            drawerGesturesEnabled = !radarOpen,
        ) { menu, members ->
            val channel = shell.channels.find { it.id == shell.selectedChannelId }
            if (radarOpen) {
                RadarRoute(
                    store = radar,
                    workspace = workspace,
                    userId = auth.currentUser?.id,
                    tileSource = tileSource,
                    location = location,
                    onMenu = if (permanentPane) null else menu,
                    onClose = { radarOpen = false },
                    onOpenChannel = { communityId, channelId ->
                        radarOpen = false
                        store.openChannel(communityId, channelId)
                    },
                    onDiscover = { panel = Panel.Discover },
                    onReport = { report = it },
                    notify = notify,
                )
            } else if (channel == null) {
                Column {
                    ChatTopBar("Channels", shell.selectedCommunity?.name, menu, members, onRadar = { radarOpen = true })
                    OledPrimaryButton("Discover communities", { panel = Panel.Discover }, Modifier.padding(Lg))
                    TextButton(store::refreshBootstrap, Modifier.padding(horizontal = Lg)) { Text("Refresh") }
                }
            } else key(channel.id) {
                val listState = remember(channel.id) { chatListStates.getOrPut(channel.id) { LazyListState() } }
                ChannelChat(container, channel, workspace, auth.currentUser?.id, picker, mediaBaseUrl, listState,
                    menu, members, { radarOpen = true }, copy, notify, { report = it }, { image = it })
            }
        }
        SnackbarHost(notices, Modifier.align(Alignment.BottomCenter).safeDrawingPadding().imePadding())
    }

    when (panel) {
        Panel.Discover -> FullScreenPanel("Discover", close) { Discover(container.discoverStore, shell) }
        Panel.Profile -> FullScreenPanel("Settings", close) {
            Profile(container.profileStore, auth.currentUser, shell.selectedCommunityId)
        }
        Panel.Members -> MemberDrawerSheet(
            members = remember(workspace.members) { workspace.members.map { it.toCommunityMember() } },
            onDismissRequest = close,
            onViewMember = { member = it },
            onReportMember = reportMember,
        )
        null -> Unit
    }
    member?.let {
        MemberProfileDialog(it, onDismissRequest = { member = null }, onReport = reportMember)
    }
    report?.let { target ->
        ReportModerationSheet(target, onDismissRequest = { report = null }, onSubmit = {
            if (target is ReportTarget.MapPin) {
                // The store reports by local id; the sheet carries the server id for map_pin_id.
                val pin = radar.state.value.pins.find { pin -> pin.serverId == target.pinId }
                if (pin != null) radar.reportPin(pin.localId, it.reason, it.notes) else notify("Pin is no longer on the map")
            } else {
                container.chatStore.submitReport(it.target_user_id, it.channel_id, it.message_id, it.reason, it.notes)
            }
            report = null
        })
    }
    image?.let {
        Dialog({ image = null }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            ImageLightboxOverlay(it, onDismiss = { image = null })
        }
    }
}

@Composable
fun FullScreenPanel(title: String, close: () -> Unit, content: @Composable () -> Unit) {
    Dialog(close, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Column(Modifier.fillMaxSize().background(CanvasBlack).safeDrawingPadding()) {
            Row(
                Modifier.fillMaxWidth().heightIn(min = MinTouchTarget).padding(start = Lg),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    title, Modifier.weight(1f).semantics { heading() },
                    style = ScreenTitle, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                OledIconButton(JsrIcons.Close, "Close", close, tint = TextSecondary)
            }
            content()
        }
    }
}

@Composable
private fun Discover(store: DiscoverStore, shell: ShellUiState) {
    val state by store.state.collectAsState()
    LaunchedEffect(store) { store.search("") } // The screen owns search and category filtering.
    if (state.isLoading || state.joiningIds.isNotEmpty()) LinearProgressIndicator(Modifier.fillMaxWidth())
    ConnectionStatusBanner(state.error)
    DiscoverCommunitiesScreen(
        communities = state.results,
        joinedIds = shell.communities.map { it.id }.toSet(),
        onJoin = { request ->
            val community = state.results.find { it.id == request.community_id }
            (community?.slug ?: request.invite_code)?.let(store::join)
        },
    )
}

@Composable
private fun Profile(store: ProfileStore, fallback: UserProfile?, communityId: Long?) {
    val state by store.state.collectAsState()
    val profile = state.user ?: fallback
    if (state.isSaving) LinearProgressIndicator(Modifier.fillMaxWidth())
    ConnectionStatusBanner(state.error ?: state.savedNotice)
    if (profile != null) ProfileSettingsScreen(
        profile = profile,
        diagnostics = state.diagnostics(),
        notificationsMuted = communityId in state.mutedCommunityIds,
        onSave = { store.updateProfile(it.display_name, it.handle, it.avatar_key) },
        onMuteChange = { communityId?.let(store::toggleMuteCommunity) },
        onSignOut = store::logout,
    ) else TextButton(store::logout) { Text("Sign out") }
}

private const val MinuteMs = 60_000L

/**
 * Binds [MapRadarStore] to [RadarScreen]. Location is requested only on tap; leaving Radar
 * cancels this composable's scope, which cancels an in-flight fix and stops the provider.
 */
@Composable
private fun RadarRoute(
    store: MapRadarStore,
    workspace: WorkspaceStoreState,
    userId: Long?,
    tileSource: TileSource?,
    location: OneShotLocation?,
    onMenu: (() -> Unit)?,
    onClose: () -> Unit,
    onOpenChannel: (communityId: Long, channelId: Long) -> Unit,
    onDiscover: () -> Unit,
    onReport: (ReportTarget) -> Unit,
    notify: (String) -> Unit,
) {
    val radar by store.state.collectAsState()
    var nowMs by remember { mutableLongStateOf(Clock.System.now().toEpochMilliseconds()) }
    LaunchedEffect(Unit) {
        while (true) {
            delay(MinuteMs - nowMs % MinuteMs)
            nowMs = Clock.System.now().toEpochMilliseconds()
        }
    }
    LaunchedEffect(radar.error) {
        radar.error?.let {
            notify(it)
            store.clearError()
        }
    }

    val scope = rememberCoroutineScope()
    var locating by remember { mutableStateOf(false) }
    var fix by remember { mutableStateOf<GeoFix?>(null) }
    var fixSeq by remember { mutableIntStateOf(0) }
    val locate: (() -> Unit)? = location?.let { source ->
        {
            if (!locating) {
                locating = true
                scope.launch {
                    try {
                        when (val outcome = source.current()) {
                            is LocationOutcome.Fix -> {
                                fix = outcome.fix
                                fixSeq++
                                if (LatLng(outcome.fix.lat, outcome.fix.lng) !in JamshedpurBounds.Bounds) {
                                    notify("You're outside the Jamshedpur Radar area")
                                }
                            }
                            else -> outcome.failureMessage()?.let(notify)
                        }
                    } finally {
                        locating = false
                    }
                }
            }
        }
    }

    val ui = remember(radar, workspace, userId, nowMs, locating, fix, fixSeq) {
        radar.toRadarUiState(workspace, userId, nowMs, locating, fix, fixSeq)
    }
    val actions = RadarActions(
        onClose = onClose,
        onMenu = onMenu,
        onSelectFilter = { store.setFilter(it?.wire) },
        onSelectPin = store::selectPin,
        onVote = store::vote,
        onOpenChannel = onOpenChannel,
        onDiscoverCommunity = {
            store.selectPin(null)
            onDiscover()
        },
        onDeletePin = store::deletePin,
        onRetryPin = store::retryPin,
        onReportPin = { pin ->
            pin.serverId?.let { serverId ->
                store.selectPin(null)
                onReport(ReportTarget.MapPin(pin.authorId, pin.title, serverId))
            }
        },
        onDropPin = { draft ->
            store.createPin(
                category = draft.category.wire,
                title = draft.title,
                description = draft.description,
                lat = draft.lat,
                lng = draft.lng,
                linkedChannelId = draft.linkedChannel?.channelId ?: 0L,
                linkedCommunityId = draft.linkedChannel?.communityId ?: 0L,
                linkedChannelName = draft.linkedChannel?.channelName.orEmpty(),
                endsAtMs = draft.endsAtMs,
            )
        },
        onRequestLocation = locate,
    )
    RadarScreen(ui, actions, tileSource = tileSource)
}

@Composable
private fun ChannelChat(
    container: JsrAppContainer,
    channel: ChannelUi,
    workspace: WorkspaceStoreState,
    userId: Long?,
    picker: ImagePicker?,
    mediaBaseUrl: String,
    list: LazyListState,
    menu: () -> Unit,
    members: () -> Unit,
    openRadar: () -> Unit,
    copy: (String) -> Unit,
    notify: (String) -> Unit,
    report: (ReportTarget) -> Unit,
    open: (MediaAttachmentUi) -> Unit,
) {
    val store = container.chatStore
    val chat by store.state.collectAsState()
    // Selection and the channel's SQL observers advance independently.
    if (chat.channelId != channel.id) return
    val timeline = remember(chat.messages, userId, mediaBaseUrl) {
        chat.messages.timeline(userId, mediaBaseUrl)
    }
    val authors = remember(workspace.members) { workspace.members.associateBy { it.user_id } }
    val ui = chat.toChatUiState(channel, authors, userId, timeline)
    LaunchedEffect(list) {
        snapshotFlow {
            val layout = list.layoutInfo
            val last = layout.visibleItemsInfo.lastOrNull()
            last != null && last.index >= layout.totalItemsCount - 4
        }.collect { nearStart ->
            // Bootstrap supplies the first page. History requires a positive server cursor.
            val current = store.state.value
            if (nearStart && current.channelId == channel.id && current.hasMore &&
                !current.loadingHistory && current.messages.any { it.server_id != null }
            ) store.loadOlderHistory()
        }
    }
    LaunchedEffect(chat.error) { chat.error?.let(notify) }

    val scope = rememberCoroutineScope()
    val sizes = remember { mutableStateMapOf<String, Long>() }
    val uploads = chat.pendingUploads
    var submitting by remember { mutableStateOf(emptyList<Pending_upload>()) }
    fun editUploads(edit: JsrQueries.() -> Unit) {
        scope.launch {
            try {
                container.localStore.transaction(edit)
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                notify("Could not update attachments")
            }
        }
    }
    fun attach() {
        when {
            picker == null -> notify("Image picking is unavailable on this device")
            uploads.size >= 10 -> notify("You can attach up to 10 images")
            else -> picker { uri, fileName, size ->
                scope.launch {
                    val nonce = Uuid.random().toString()
                    sizes[nonce] = size
                    val type = when (fileName.substringAfterLast('.').lowercase()) {
                        "png" -> "image/png"
                        "jpg", "jpeg" -> "image/jpeg"
                        "gif" -> "image/gif"
                        "avif" -> "image/avif"
                        else -> "image/webp"
                    }
                    val row = Pending_upload(nonce, channel.id, uri, type, null, "QUEUED",
                        Clock.System.now().toEpochMilliseconds())
                    editUploads { upsertPendingUpload(row) }
                }
            }
        }
    }
    // Only retire drafts once the optimistic queue has persisted the attachment keys.
    LaunchedEffect(timeline, submitting, chat.error) {
        val batch = submitting
        if (batch.isEmpty()) return@LaunchedEffect
        if (batch.all { it.object_key in timeline.media }) {
            editUploads { batch.forEach { deletePendingUpload(it.client_nonce) } }
            batch.forEach { sizes.remove(it.client_nonce) }
            submitting = emptyList()
        } else if (chat.error != null) {
            submitting = emptyList()
        }
    }
    fun send() {
        val current = store.state.value
        if (current.channelId != channel.id || current.isSending || current.slowmodeRemainingSec > 0 ||
            submitting.isNotEmpty() || uploads != current.pendingUploads
        ) return
        if (uploads.any { !it.ready }) {
            notify("Wait for uploads to finish or remove unfinished images")
            return
        }
        submitting = uploads
        store.sendCurrentMessage(uploads.map {
            Attachment(object_key = requireNotNull(it.object_key), content_type = it.content_type,
                size_bytes = sizes[it.client_nonce] ?: 0L)
        })
    }

    val actions = ChatActions(
        onMenu = menu,
        onMembers = members,
        onReply = { store.setReplyTarget(it.serverId) },
        onCancelReply = { store.setReplyTarget(null) },
        onReact = { message, emoji -> message.serverId?.let { store.toggleReaction(it, emoji) } },
        onCopy = copy,
        onReport = { message ->
            message.serverId?.let { report(ReportTarget.Message(message.authorId, message.body, channel.id, it)) }
        },
        onDelete = { message -> message.serverId?.let(store::deleteMessage) },
        onRetry = { store.retryFailedMessage(it.clientNonce) },
        onAttach = ::attach,
        onTextChange = store::onComposerChange,
        onSend = ::send,
        onRadar = openRadar,
    )
    Column(Modifier.fillMaxSize()) {
        val chatModifier = if (uploads.isEmpty()) Modifier else
            Modifier.consumeWindowInsets(WindowInsets.navigationBars.union(WindowInsets.ime))
        ChatScreen(ui, actions, chatModifier.weight(1f), listState = list, attachmentSlot = { attachments ->
            MediaAttachmentBubble(
                attachments = attachments.mapNotNull { timeline.media[it.objectKey] },
                onOpen = open,
                onRetry = open,
            )
        })
        if (uploads.isNotEmpty()) AttachmentPreviewStrip(
            attachments = uploads.map { it.preview(sizes[it.client_nonce] ?: 0L) },
            onRemove = {
                sizes.remove(it.objectKey)
                editUploads { deletePendingUpload(it.objectKey) }
            },
            onRetry = { editUploads { updatePendingUpload("QUEUED", null, it.objectKey) } },
            modifier = Modifier.navigationBarsPadding().imePadding(),
        )
    }
}
