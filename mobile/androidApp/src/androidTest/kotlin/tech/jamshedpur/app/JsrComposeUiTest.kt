package tech.jamshedpur.app

import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.test.ext.junit.runners.AndroidJUnit4
import jsr.v1.Community
import jsr.v1.CommunityMember
import jsr.v1.CreateReportRequest
import jsr.v1.JoinCommunityRequest
import jsr.v1.ReportReason
import jsr.v1.UpdateProfileRequest
import jsr.v1.UserProfile
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import tech.jamshedpur.app.ui.auth.AuthAction
import tech.jamshedpur.app.ui.auth.AuthScreen
import tech.jamshedpur.app.ui.auth.AuthStep
import tech.jamshedpur.app.ui.auth.AuthUiState
import tech.jamshedpur.app.ui.chat.*
import tech.jamshedpur.app.ui.discover.DiscoverCommunitiesScreen
import tech.jamshedpur.app.ui.intro.IntroSplashScreen
import tech.jamshedpur.app.ui.members.MemberDrawerSheet
import tech.jamshedpur.app.ui.moderation.ReportModerationSheet
import tech.jamshedpur.app.ui.moderation.ReportTarget
import tech.jamshedpur.app.ui.profile.ConnectionDiagnostics
import tech.jamshedpur.app.ui.profile.ConnectionState
import tech.jamshedpur.app.ui.profile.ProfileSettingsScreen
import tech.jamshedpur.app.ui.shell.ChannelUi
import tech.jamshedpur.app.ui.shell.CommunityUi
import tech.jamshedpur.app.ui.shell.MainShellScreen
import tech.jamshedpur.app.ui.shell.ShellUiState
import tech.jamshedpur.app.ui.theme.JsrTheme

// composeApp supplies DrawerState and LazyListState at runtime. Both screens construct
// their own default state, so these tests never pass or inspect either type.
@Suppress("MISSING_DEPENDENCY_CLASS_IN_PARAMETER_WITH_DEFAULT_VALUE")
@RunWith(AndroidJUnit4::class)
class JsrComposeUiTest {
    @get:Rule val compose = createComposeRule()

    private fun render(content: @Composable () -> Unit) {
        compose.setContent { JsrTheme { content() } }
    }

    @Test
    fun tappingIntroFinishesOnceBeforeAnimationEnds() {
        var finishes = 0
        compose.mainClock.autoAdvance = false
        render { IntroSplashScreen(skipImmediately = false) { finishes++ } }
        compose.mainClock.advanceTimeByFrame()
        val intro = compose.onNodeWithText("Tap to enter")
        intro.assertIsDisplayed()
        compose.runOnIdle { assertEquals(0, finishes) }
        intro.performTouchInput { click() }
        compose.runOnIdle { assertEquals(1, finishes) }
        compose.mainClock.advanceTimeBy(3_000)
        intro.assertDoesNotExist()
        compose.runOnIdle { assertEquals(1, finishes) }
    }

    @Test
    fun emailToSixDigitOtpToValidatedProfile() {
        var state by mutableStateOf(AuthUiState(retryAfterSeconds = 0))
        var entered: AuthUiState? = null
        render {
            // Simulate successful server responses only when the screen requests them.
            AuthScreen(state, onAction = { action ->
                when (action) {
                    is AuthAction.EmailChanged -> state = state.copy(email = action.value)
                    AuthAction.RequestOtp -> state = state.copy(step = AuthStep.OTP_VERIFY)
                    is AuthAction.OtpChanged -> state = state.copy(otp = action.value)
                    AuthAction.Verify -> state = state.copy(step = AuthStep.ONBOARDING)
                    is AuthAction.NameChanged -> state = state.copy(displayName = action.value)
                    is AuthAction.HandleChanged -> state = state.copy(handle = action.value)
                    AuthAction.Enter -> entered = state
                    else -> error("Unexpected action $action")
                }
            })
        }
        val request = compose.onNodeWithText("Get Email Code")
        request.assertIsNotEnabled()
        compose.onNode(hasSetTextAction()).performTextInput("dev@example.org")
        request.assertIsEnabled().performScrollTo().performClick()

        compose.onNodeWithText("dev@example.org").assertExists()
        val code = compose.onNodeWithContentDescription("Six-digit email code")
        val verify = compose.onNodeWithText("Verify & Enter")
        code.performTextInput("12x345")
        verify.assertIsNotEnabled()
        code.performTextInput("6")
        verify.assertIsEnabled().performScrollTo().performClick()

        val enter = compose.onNodeWithText("Enter Steel City")
        enter.assertIsNotEnabled()
        compose.onNodeWithText("Display Name").performTextInput("Asha Roy")
        val handle = compose.onNodeWithText("Handle")
        handle.performTextInput("ab")
        enter.assertIsNotEnabled()
        handle.performTextReplacement("@Asha_7")
        enter.assertIsEnabled().performScrollTo().performClick()
        compose.runOnIdle {
            assertEquals("123456", entered?.otp)
            assertEquals("Asha Roy", entered?.displayName)
            assertEquals("asha_7", entered?.handle)
        }
    }

    @Test
    fun communitySwitchShowsUnreadAndMentionBadgesAndOpensChannel() {
        val city = CommunityUi(1, "city", "City", "", "C", "", "City", 12)
        val tech = CommunityUi(2, "tech", "Tech", "", "T", "", "Tech", 30, 8, 3)
        val channels = listOf(
            ChannelUi(21, tech.id, "general", "", false, unreadCount = 5),
            ChannelUi(22, tech.id, "android", "", false, unreadCount = 3, mentionCount = 3),
        )
        var state by mutableStateOf(ShellUiState(listOf(city, tech), selectedCommunityId = city.id))
        render {
            MainShellScreen(
                state,
                onSelectCommunity = { id ->
                    state = state.copy(selectedCommunityId = id, channels = channels.filter { it.communityId == id })
                },
                onSelectChannel = { state = state.copy(selectedChannelId = it) },
                onCreateCommunity = {}, onJoinCommunity = {}, onCopyInviteCode = {}, onShareInvite = {},
            ) { open, members ->
                val selected = state.channels.find { it.id == state.selectedChannelId }
                ChatTopBar(selected?.name ?: "home", null, open, members)
            }
        }
        compose.onNodeWithContentDescription("Open channels").performClick()
        compose.onNodeWithContentDescription("City").assertIsSelected()
        val community = compose.onNodeWithContentDescription("Tech, 3 mentions")
        community.assertIsDisplayed().performClick()
        community.assertIsSelected()
        compose.onNodeWithContentDescription("Channel #general, unread messages").assertIsDisplayed()
        compose.onNodeWithContentDescription("Channel #android, 3 mentions").assertIsDisplayed().performClick()
        compose.onNodeWithText("#android").assertIsDisplayed()
    }

    @Test
    fun optimisticSendReconcilesInPlace() {
        var state by mutableStateOf(chat())
        val pending = message(1).copy(serverId = null, status = MessageSendStatus.PENDING, isOwnMessage = true)
        render {
            ChatScreen(state, actions(
                onTextChange = { state = state.copy(composerText = it) },
                onSend = {
                    val item = pending.copy(body = state.composerText)
                    state = chat(listOf(item))
                },
            ))
        }
        val send = compose.onNodeWithContentDescription("Send message")
        send.assertIsNotEnabled()
        compose.onNode(hasSetTextAction()).performTextInput("Hello Steel City")
        send.assertIsEnabled().performClick()
        val row = compose.onNodeWithText("Hello Steel City")
        row.assertIsDisplayed().assert(hasContentDescription("Pending"))
        send.assertIsNotEnabled()
        compose.runOnIdle {
            val item = state.items.first() as ChatTimelineItem.MessageItem
            state = chat(listOf(item.message.copy(serverId = 42, status = MessageSendStatus.SENT)))
        }
        row.assertIsDisplayed().assert(hasContentDescription("Sent"))
        compose.onNodeWithContentDescription("Pending").assertDoesNotExist()
    }

    @Test
    fun reactionAndReplyActionsTargetTheSelectedMessage() {
        val original = message(7).copy(reactions = listOf(ReactionChipUi("🔥", 2, false)))
        var state by mutableStateOf(chat(listOf(original)))
        var reaction: Pair<Long?, String>? = null
        render {
            ChatScreen(state, actions(
                onReact = { message, emoji -> reaction = message.serverId to emoji },
                onReply = { state = state.copy(replyingTo = it) },
                onCancelReply = { state = state.copy(replyingTo = null) },
            ))
        }
        compose.onNodeWithText("🔥  2").assertIsDisplayed().performClick()
        compose.runOnIdle { assertEquals(7L to "🔥", reaction) }
        compose.onNodeWithText(original.body).performClick()
        compose.onNodeWithText("Reply").performClick()
        val reply = compose.onNodeWithText("Replying to Asha Roy")
        reply.assertIsDisplayed()
        compose.onNodeWithContentDescription("Cancel reply").performClick()
        reply.assertDoesNotExist()
    }

    @Test
    fun composerCapsPasteAtFourThousandWithoutSplittingEmoji() {
        var state by mutableStateOf(chat())
        render {
            ChatScreen(state, actions(onTextChange = { state = state.copy(composerText = it) }))
        }
        val input = compose.onNode(hasSetTextAction())
        val prefix = "a".repeat(3_999)
        input.performTextReplacement(prefix + "bc")
        compose.onNodeWithText("4,000 / 4,000").assertIsDisplayed()
        compose.runOnIdle { assertEquals(prefix + "b", state.composerText) }
        input.performTextReplacement(prefix + "🚀")
        compose.onNodeWithText("3,999 / 4,000").assertIsDisplayed()
        compose.runOnIdle { assertEquals(prefix, state.composerText) }
    }

    @Test
    fun reverseTimelineScrollsThroughOneThousandMessagesAndBack() {
        val history = (1_000 downTo 1).map { message(it.toLong()) }
        val state = chat(history)
        assertEquals(state.items.size, state.items.distinctBy { it.stableKey }.size)
        val actions = actions()
        render { ChatScreen(state, actions) }

        val timeline = compose.onNode(hasScrollToIndexAction())
        assertTrue(timeline.fetchSemanticsNode().config[SemanticsProperties.VerticalScrollAxisRange].reverseScrolling)
        val newest = compose.onNodeWithText(history.first().body)
        newest.assertIsDisplayed()
        // Search a viewport at a time so intermediate rows are composed, measured and recycled.
        timeline.performScrollToNode(hasText(history.last().body))
        compose.onNodeWithText(history.last().body).assertIsDisplayed()
        newest.assertDoesNotExist()
        compose.onNodeWithText("Jump to latest").performClick()
        newest.assertIsDisplayed()
        compose.onNodeWithText("Jump to latest").assertDoesNotExist()
    }

    private fun message(id: Long) = ChatMessageUi(
        localKey = "local-$id", serverId = id, clientNonce = "nonce-$id",
        authorId = 7, authorHandle = "asha", authorDisplayName = "Asha Roy", authorInitials = "AR",
        verifiedBadgeMask = 0, body = "Message $id", timestampLabel = "10:00", dateGroupLabel = "Today",
        replyTo = null, attachments = emptyList(), reactions = emptyList(), status = MessageSendStatus.SENT,
        isOwnMessage = false, isEdited = false, isDeleted = false,
    )

    private fun chat(messages: List<ChatMessageUi> = emptyList()) = ChatUiState(
        channelName = "general", channelTopic = null, isAnnouncement = false, canSend = true,
        slowmodeRemainingSec = 0, connectionBanner = null,
        items = buildChatTimeline(messages) { (it.serverId ?: 0) * 1_000L },
        typingUsers = emptyList(), unreadJumpCount = 0, replyingTo = null, composerText = "",
        pendingAttachmentCount = 0, isLoadingHistory = false,
    )

    private fun actions(
        onTextChange: (String) -> Unit = {},
        onSend: () -> Unit = {},
        onReact: (ChatMessageUi, String) -> Unit = { _, _ -> },
        onReply: (ChatMessageUi) -> Unit = {},
        onCancelReply: () -> Unit = {},
    ) = ChatActions(
        onMenu = {}, onMembers = {}, onReply = onReply, onCancelReply = onCancelReply,
        onReact = onReact, onCopy = {}, onReport = {}, onDelete = {}, onRetry = {},
        onAttach = {}, onTextChange = onTextChange, onSend = onSend,
    )

    @Test
    fun discoveryOffersOnlyPublicCommunitiesForJoining() {
        val visible = Community(id = 8, name = "Steel Makers", is_public = true)
        val hidden = Community(id = 9, name = "Private Makers", is_public = false)
        var request: JoinCommunityRequest? = null
        render {
            DiscoverCommunitiesScreen(listOf(hidden, visible), emptySet(), onJoin = { request = it })
        }
        compose.onNodeWithText("Private Makers").assertDoesNotExist()
        val results = compose.onNode(hasScrollToIndexAction())
        results.performScrollToNode(hasText("Join"))
        compose.onNodeWithText("Join").assertIsEnabled().performClick()
        compose.runOnIdle { assertEquals(JoinCommunityRequest(community_id = visible.id), request) }
    }

    @Test
    fun memberDrawerGroupsPresenceAndReportsTheRightMember() {
        val online = CommunityMember(user_id = 7, display_name = "Asha", handle = "asha", online = true)
        val offline = CommunityMember(user_id = 8, display_name = "Ravi", handle = "ravi")
        var reported: CommunityMember? = null
        render {
            MemberDrawerSheet(listOf(offline, online), {}, {}, onReportMember = { reported = it })
        }
        compose.onNodeWithText("ONLINE — 1").assertIsDisplayed()
        compose.onNodeWithText("OFFLINE — 1").assertIsDisplayed()
        compose.onNodeWithContentDescription("Report @asha").performClick()
        compose.runOnIdle { assertEquals(online, reported) }
    }

    @Test
    fun profileSavesOnlyChangedFields() {
        var saved: UpdateProfileRequest? = null
        render {
            ProfileSettingsScreen(
                profile = UserProfile(id = 7, display_name = "Asha", handle = "asha"),
                diagnostics = ConnectionDiagnostics(ConnectionState.LIVE, 24, "Synced"),
                notificationsMuted = false, onSave = { saved = it }, onMuteChange = {}, onSignOut = {},
            )
        }
        val save = compose.onNodeWithText("Save")
        save.assertIsNotEnabled()
        compose.onNodeWithText("Display name").performTextReplacement(" Asha Roy ")
        save.assertIsEnabled().performScrollTo().performClick()
        compose.runOnIdle { assertEquals(UpdateProfileRequest(display_name = "Asha Roy"), saved) }
    }

    @Test
    fun reportRequiresReasonAndSubmitsMessageDetails() {
        val target = ReportTarget.Message(7, "Suspicious link", channelId = 22, messageId = 81)
        var report: CreateReportRequest? = null
        render { ReportModerationSheet(target, onDismissRequest = {}, onSubmit = { report = it }) }
        val submit = compose.onNodeWithText("Submit Report")
        submit.assertIsNotEnabled()
        val spam = compose.onNodeWithText("Spam")
        spam.performScrollTo().performClick()
        spam.assertIsSelected()
        compose.onNodeWithText("Notes (optional)").performTextInput(" Repeated links ")
        submit.assertIsEnabled().performScrollTo().performClick()
        compose.runOnIdle {
            assertEquals(
                CreateReportRequest(
                    target_user_id = 7, channel_id = 22, message_id = 81,
                    reason = ReportReason.REPORT_REASON_SPAM, notes = "Repeated links",
                ),
                report,
            )
        }
    }
}
