package tech.jamshedpur.app.ui.shell

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.DrawerState
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.ModalDrawerSheet
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.rememberDrawerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.coerceIn
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.min
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.TextPrimary

/** Screen strip left uncovered beside the open drawer so the chat stays visible and tappable. */
private val DrawerGutter = 48.dp
private val MinDrawerWidth = 256.dp

/** Upper bound for the modal drawer; a 360dp phone gets exactly 312dp (68dp rail + 244dp sidebar). */
private val MaxDrawerWidth = 336.dp

/** Expanded window size class: the navigation pane becomes permanent from here on. */
internal val ExpandedShellMinWidth = 840.dp
private val PermanentPaneWidth = 336.dp

private val DrawerShape = RoundedCornerShape(topEnd = Lg, bottomEnd = Lg)
private val DrawerScrim = CanvasBlack.copy(alpha = 0.6f)

private enum class ShellSheet { AddCommunity, Invite }

/**
 * Drawer width for a compact or medium window: the screen minus [DrawerGutter], clamped to
 * [MinDrawerWidth]..[MaxDrawerWidth] and never wider than the screen. 360dp -> 312dp, 412dp -> 336dp.
 */
internal fun shellDrawerWidth(screenWidth: Dp): Dp =
    min(screenWidth, (screenWidth - DrawerGutter).coerceIn(MinDrawerWidth, MaxDrawerWidth))

/**
 * Root navigation shell. Compact and medium windows show `[CommunityRail | ChannelSidebar]` in a
 * [ModalNavigationDrawer]; expanded windows (>= 840dp) keep it permanently beside the chat.
 *
 * [chatContent] receives `onOpenDrawer` (a no-op when the pane is permanent) and `onOpenMembers`.
 * Picking a channel or Radar closes the modal drawer; picking a community keeps it open.
 *
 * [onOpenRadar] adds the pinned Jamshedpur Radar tile to the rail; [isRadarActive] selects it.
 * Pass [drawerGesturesEnabled] = false while Radar is open so map pans never drag the drawer.
 */
@Composable
fun MainShellScreen(
    state: ShellUiState,
    onSelectCommunity: (communityId: Long) -> Unit,
    onSelectChannel: (channelId: Long) -> Unit,
    onCreateCommunity: (CreateCommunityDraft) -> Unit,
    onJoinCommunity: (inviteCode: String) -> Unit,
    onCopyInviteCode: (inviteCode: String) -> Unit,
    onShareInvite: (CommunityUi) -> Unit,
    modifier: Modifier = Modifier,
    onDiscover: () -> Unit = {},
    onOpenProfile: () -> Unit = {},
    onOpenSettings: () -> Unit = {},
    onOpenMembers: () -> Unit = {},
    drawerState: DrawerState = rememberDrawerState(DrawerValue.Closed),
    isRadarActive: Boolean = false,
    onOpenRadar: (() -> Unit)? = null,
    drawerGesturesEnabled: Boolean = true,
    chatContent: @Composable (onOpenDrawer: () -> Unit, onOpenMembers: () -> Unit) -> Unit,
) {
    val scope = rememberCoroutineScope()
    var sheet by remember { mutableStateOf<ShellSheet?>(null) }

    BoxWithConstraints(modifier.fillMaxSize().background(CanvasBlack)) {
        if (maxWidth >= ExpandedShellMinWidth) {
            Row(Modifier.fillMaxSize()) {
                ShellNavigationPane(
                    state = state,
                    onSelectCommunity = onSelectCommunity,
                    onSelectChannel = onSelectChannel,
                    onDiscover = onDiscover,
                    onAddCommunity = { sheet = ShellSheet.AddCommunity },
                    onOpenProfile = onOpenProfile,
                    onShareInvite = { sheet = ShellSheet.Invite },
                    onOpenSettings = onOpenSettings,
                    isRadarActive = isRadarActive,
                    onOpenRadar = onOpenRadar,
                    modifier = Modifier
                        .width(PermanentPaneWidth)
                        .fillMaxHeight()
                        .windowInsetsPadding(
                            WindowInsets.safeDrawing.only(WindowInsetsSides.Vertical + WindowInsetsSides.Start),
                        ),
                )
                Box(Modifier.weight(1f).fillMaxHeight()) {
                    chatContent({}, onOpenMembers)
                }
            }
        } else {
            val drawerWidth = shellDrawerWidth(maxWidth)
            ModalNavigationDrawer(
                drawerContent = {
                    ModalDrawerSheet(
                        drawerState = drawerState,
                        modifier = Modifier.width(drawerWidth),
                        drawerShape = DrawerShape,
                        drawerContainerColor = CanvasBlack,
                        drawerContentColor = TextPrimary,
                        drawerTonalElevation = 0.dp,
                    ) {
                        ShellNavigationPane(
                            state = state,
                            onSelectCommunity = onSelectCommunity,
                            onSelectChannel = { channelId ->
                                onSelectChannel(channelId)
                                scope.launch { drawerState.close() }
                            },
                            onDiscover = onDiscover,
                            onAddCommunity = { sheet = ShellSheet.AddCommunity },
                            onOpenProfile = onOpenProfile,
                            onShareInvite = { sheet = ShellSheet.Invite },
                            onOpenSettings = onOpenSettings,
                            isRadarActive = isRadarActive,
                            onOpenRadar = onOpenRadar?.let { open ->
                                {
                                    open()
                                    scope.launch { drawerState.close() }
                                }
                            },
                            modifier = Modifier.fillMaxSize(),
                        )
                    }
                },
                drawerState = drawerState,
                // Disabled only while closed, where an edge swipe would fight map pans. An open
                // drawer still closes by swipe or scrim tap.
                gesturesEnabled = drawerGesturesEnabled || drawerState.isOpen,
                scrimColor = DrawerScrim,
            ) {
                chatContent({ scope.launch { drawerState.open() } }, onOpenMembers)
            }
        }
    }

    when (sheet) {
        ShellSheet.AddCommunity -> CreateOrJoinCommunitySheet(
            onDismiss = { sheet = null },
            onCreate = onCreateCommunity,
            onJoin = onJoinCommunity,
        )
        ShellSheet.Invite -> {
            val community = state.selectedCommunity
            if (community != null) {
                InviteShareSheet(
                    community = community,
                    onDismiss = { sheet = null },
                    onCopyInviteCode = onCopyInviteCode,
                    onShareInvite = onShareInvite,
                )
            } else {
                LaunchedEffect(Unit) { sheet = null }
            }
        }
        null -> Unit
    }
}

@Composable
private fun ShellNavigationPane(
    state: ShellUiState,
    onSelectCommunity: (Long) -> Unit,
    onSelectChannel: (Long) -> Unit,
    onDiscover: () -> Unit,
    onAddCommunity: () -> Unit,
    onOpenProfile: () -> Unit,
    onShareInvite: () -> Unit,
    onOpenSettings: () -> Unit,
    modifier: Modifier = Modifier,
    isRadarActive: Boolean = false,
    onOpenRadar: (() -> Unit)? = null,
) {
    val initials = state.currentUserInitials
    Row(modifier) {
        CommunityRail(
            communities = state.communities,
            selectedCommunityId = state.selectedCommunityId,
            currentUserInitials = initials,
            isOnline = state.isOnline,
            onSelectCommunity = onSelectCommunity,
            onDiscover = onDiscover,
            onAddCommunity = onAddCommunity,
            onOpenProfile = onOpenProfile,
            isRadarActive = isRadarActive,
            onOpenRadar = onOpenRadar,
        )
        ChannelSidebar(
            community = state.selectedCommunity,
            channels = state.channels,
            selectedChannelId = if (isRadarActive) null else state.selectedChannelId,
            currentUserDisplayName = state.currentUserDisplayName,
            currentUserHandle = state.currentUserHandle,
            currentUserInitials = initials,
            connectionStatus = state.connectionStatus,
            connectionLabel = state.connectionLabel,
            onSelectChannel = onSelectChannel,
            onShareInvite = onShareInvite,
            onOpenSettings = onOpenSettings,
            modifier = Modifier.weight(1f),
        )
    }
}
