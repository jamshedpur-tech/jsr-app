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
import tech.jamshedpur.app.ui.members.MemberProfileDialog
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

    private fun assertBelowClose(label: String) {
        val close = compose.onNodeWithContentDescription("Close").assertIsDisplayed().fetchSemanticsNode()
        val control = compose.onNodeWithText(label).fetchSemanticsNode()
        assertTrue(control.boundsInRoot.top >= close.boundsInRoot.bottom)
    }

    private fun render(content: @Composable () -> Unit) {
        compose.setContent { JsrTheme { content() } }
    }

    @Test
    fun tappingIntroFinishesOnceBeforeAnimationEnds() {
        var finishes = 0
        compose.mainClock.autoAdvance = false
        render { IntroSplashScreen(skipImmediately = false) { finishes++ } }
        compose.mainClock.advanceTimeByFrame()
        // The intro skips silently: the action is exposed to accessibility, not drawn as a prompt.
        val intro = compose.onNodeWithContentDescription("Tap to enter")
        intro.assertIsDisplayed()
        compose.onNodeWithText("Tap to enter").assertDoesNotExist()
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
        var verifications = 0
        render {
            // Simulate successful server responses only when the screen requests them.
            AuthScreen(state, onAction = { action ->
                when (action) {
                    is AuthAction.EmailChanged -> state = state.copy(email = action.value)
                    AuthAction.RequestOtp -> state = state.copy(step = AuthStep.OTP_VERIFY)
                    is AuthAction.OtpChanged -> state = state.copy(otp = action.value)
                    AuthAction.Verify -> {
                        verifications++
                        state = state.copy(step = AuthStep.ONBOARDING)
                    }
                    is AuthAction.NameChanged -> state = state.copy(displayName = action.value)
                    is AuthAction.HandleChanged -> state = state.copy(handle = action.value)
                    AuthAction.Enter -> entered = state
                    else -> error("Unexpected action $action")
                }
            })
        }
        val request = compose.onNodeWithText("Continue with email")
        request.assertIsNotEnabled()
        compose.onNode(hasSetTextAction()).performTextInput("dev@example.org")
        request.assertIsEnabled().performScrollTo().performClick()

        compose.onNodeWithText("Check your email").assertIsDisplayed()
        compose.onNodeWithText("dev@example.org").assertExists()
        val code = compose.onNodeWithContentDescription("Six-digit email code")
        // Verify sits in the IME-pinned bottom bar, outside any scroll container.
        val verify = compose.onNodeWithText("Verify")
        code.performTextInput("12x345")
        verify.assertIsNotEnabled()
        compose.runOnIdle {
            assertEquals("12345", state.otp)
            assertEquals(0, verifications)
        }
        // The sixth digit submits on its own, exactly once.
        code.performTextInput("6")
        compose.runOnIdle { assertEquals(1, verifications) }
        verify.assertDoesNotExist()

        compose.onNodeWithText("Create your profile").assertIsDisplayed()
        val enter = compose.onNodeWithText("Continue")
        enter.assertIsNotEnabled()
        compose.onNodeWithText("Display name").performTextInput("Asha Roy")
        val handle = compose.onNodeWithText("Handle")
        handle.performTextInput("ab")
        enter.assertIsNotEnabled()
        handle.performTextReplacement("@Asha_7")
        enter.assertIsEnabled().performClick()
        compose.runOnIdle {
            assertEquals(1, verifications)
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
        val joined = Community(
            id = 7, slug = "jsr-tech", name = "Jamshedpur Tech", category = "Tech",
            member_count = 1_200, is_public = true,
        )
        val visible = Community(
            id = 8, slug = "steel-makers", name = "Steel Makers", category = "City",
            member_count = 410, description = "Weekend meetups across Bistupur", is_public = true,
        )
        val hidden = Community(id = 9, name = "Private Makers", is_public = false)
        val requests = mutableListOf<JoinCommunityRequest>()
        render {
            FullScreenPanel("Discover", close = {}) {
                DiscoverCommunitiesScreen(listOf(joined, hidden, visible), setOf(joined.id), onJoin = { requests += it })
            }
        }
        compose.onNodeWithText("Discover").assertIsDisplayed()
        compose.onNodeWithText("Private Makers").assertDoesNotExist()
        // Flat rows: plain "category · members" metadata and a quiet joined marker.
        compose.onNodeWithText("Tech · 1.2k members").assertIsDisplayed()
        compose.onNodeWithText("City · 410 members").assertIsDisplayed()
        compose.onNodeWithText("Joined ✓").assertIsDisplayed()
        compose.onAllNodesWithText("Join").assertCountEquals(1)
        val results = compose.onNode(hasScrollToIndexAction())
        results.performScrollToNode(hasText("Join"))
        assertBelowClose("Join")
        compose.onNodeWithText("Join").assertIsEnabled().performClick()
        compose.runOnIdle { assertEquals(listOf(JoinCommunityRequest(community_id = visible.id)), requests) }

        val tech = compose.onNodeWithText("Tech")
        tech.performClick()
        tech.assertIsSelected()
        compose.onNodeWithText("All").assertIsNotSelected()
        compose.onNodeWithText("Steel Makers").assertDoesNotExist()
        compose.onNodeWithText("Jamshedpur Tech").assertIsDisplayed()

        compose.onNodeWithText("Join with an invite code").performClick()
        val confirm = compose.onNode(hasText("Join") and hasAnyAncestor(isDialog()))
        confirm.assertIsNotEnabled()
        compose.onNodeWithText("Invite code").performTextInput(" STEEL42 ")
        confirm.assertIsEnabled().performClick()
        compose.runOnIdle { assertEquals(JoinCommunityRequest(invite_code = "STEEL42"), requests.last()) }
        compose.onNodeWithText("Invite code").assertDoesNotExist()
    }

    @Test
    fun memberDrawerGroupsPresenceAndReportsTheRightMember() {
        val online = CommunityMember(
            user_id = 7, display_name = "Asha", handle = "asha", online = true,
            verified_badge = 1, role_bits = 1L shl 7,
        )
        val offline = CommunityMember(user_id = 8, display_name = "Ravi", handle = "u_8")
        var viewing by mutableStateOf<CommunityMember?>(null)
        var reported: CommunityMember? = null
        render {
            // Mirrors App.kt: a row opens the member dialog, and Report lives in that dialog.
            MemberDrawerSheet(listOf(offline, online), {}, onViewMember = { viewing = it }, onReportMember = { reported = it })
            viewing?.let { member ->
                MemberProfileDialog(member, onDismissRequest = { viewing = null }, onReport = {
                    viewing = null
                    reported = it
                })
            }
        }
        compose.onNodeWithText("ONLINE — 1").assertIsDisplayed()
        compose.onNodeWithText("OFFLINE — 1").assertIsDisplayed()
        compose.onNodeWithText("Admin").assertIsDisplayed()
        compose.onNodeWithContentDescription("Verified").assertIsDisplayed()
        // No per-row report shields.
        compose.onAllNodesWithContentDescription("Report", substring = true).assertCountEquals(0)

        // Auto-generated u_<id> handles never reach the UI.
        compose.onNodeWithText("Ravi").performClick()
        compose.runOnIdle { assertEquals(offline, viewing) }
        compose.onNodeWithText("Offline").assertIsDisplayed()
        compose.onNodeWithText("u_8", substring = true).assertDoesNotExist()
        compose.onNodeWithText("Close").performClick()
        compose.runOnIdle { assertEquals(null, viewing) }

        compose.onNodeWithText("Asha").performClick()
        compose.onNodeWithText("@asha · Online").assertIsDisplayed()
        compose.onNodeWithText("Local · Admin").assertIsDisplayed()
        compose.onNodeWithText("Report").performClick()
        compose.runOnIdle {
            assertEquals(online, reported)
            assertEquals(null, viewing)
        }
        compose.onNodeWithText("Report").assertDoesNotExist()
    }

    @Test
    fun profileSavesOnlyChangedFields() {
        var saved: UpdateProfileRequest? = null
        var muted by mutableStateOf(false)
        var signedOut = false
        render {
            FullScreenPanel("Settings", close = {}) {
                ProfileSettingsScreen(
                    profile = UserProfile(
                        id = 7, display_name = "Asha", handle = "u_7", email = "asha@example.org", verified_badge = 1,
                    ),
                    diagnostics = ConnectionDiagnostics(ConnectionState.LIVE, 24, "Synced"),
                    notificationsMuted = muted, onSave = { saved = it }, onMuteChange = { muted = it },
                    onSignOut = { signedOut = true },
                )
            }
        }
        compose.onNodeWithText("Settings").assertIsDisplayed()
        // The generated u_<id> handle is hidden; the identity line falls back to the email.
        compose.onNodeWithText("asha@example.org").assertIsDisplayed()
        compose.onNodeWithText("u_7", substring = true).assertDoesNotExist()
        compose.onNodeWithText("Local").assertIsDisplayed()

        val save = compose.onNodeWithText("Save")
        save.assertDoesNotExist()
        compose.onNodeWithText("Edit name & handle").performClick()
        compose.onNodeWithText("u_7", substring = true).assertDoesNotExist()
        save.assertIsNotEnabled()
        compose.onNodeWithText("Display name").performTextReplacement(" Asha Roy ")
        save.assertIsEnabled().performScrollTo().performClick()
        compose.runOnIdle { assertEquals(UpdateProfileRequest(display_name = "Asha Roy"), saved) }
        save.assertDoesNotExist()

        val mute = compose.onNodeWithText("Mute notifications")
        mute.performScrollTo().assertIsOff()
        assertBelowClose("Mute notifications")
        mute.performClick()
        compose.runOnIdle { assertTrue(muted) }
        mute.assertIsOn()

        compose.onNodeWithText("Live · 24 ms").performScrollTo().assertIsDisplayed()
        compose.onNodeWithText("Sync · Synced").assertDoesNotExist()
        compose.onNodeWithText("Realtime status").performClick()
        compose.onNodeWithText("Sync · Synced").performScrollTo().assertIsDisplayed()

        compose.onNodeWithText("Sign out").performScrollTo().performClick()
        compose.runOnIdle { assertTrue(signedOut) }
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
