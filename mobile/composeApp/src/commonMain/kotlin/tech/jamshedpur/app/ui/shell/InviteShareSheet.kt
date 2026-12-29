package tech.jamshedpur.app.ui.shell

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.CardShape
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.RailIconShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.Xs

private const val CopiedResetMillis = 2_000L
private val InviteIconSize = 56.dp

/**
 * Shows a community's invite code with copy and share actions. Clipboard and the native share
 * sheet are platform services, so the host performs them through [onCopyInviteCode] and [onShareInvite].
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun InviteShareSheet(
    community: CommunityUi,
    onDismiss: () -> Unit,
    onCopyInviteCode: (inviteCode: String) -> Unit,
    onShareInvite: (CommunityUi) -> Unit,
) {
    val sheetState = rememberExpandedOnlySheetState()
    val scope = rememberCoroutineScope()
    val code = community.inviteCode.trim()
    val hasCode = code.isNotEmpty()
    var copied by remember(code) { mutableStateOf(false) }
    LaunchedEffect(copied) {
        if (copied) {
            delay(CopiedResetMillis)
            copied = false
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = SurfaceSlate,
        contentColor = TextPrimary,
        tonalElevation = 0.dp,
        scrimColor = CanvasBlack.copy(alpha = 0.6f),
        dragHandle = { BottomSheetDefaults.DragHandle(color = HairlineBorder) },
    ) {
        Column(
            Modifier
                .fillMaxWidth()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(start = Lg, end = Lg, bottom = Xl),
            verticalArrangement = Arrangement.spacedBy(Lg),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Box(
                Modifier
                    .size(InviteIconSize)
                    .background(MoltenAmber, RailIconShape)
                    .clearAndSetSemantics {},
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = community.iconInitials.ifBlank { initialsOf(community.name) }.take(3),
                    modifier = Modifier.padding(horizontal = Xs),
                    color = CanvasBlack,
                    style = MessageAuthor,
                    autoSize = TextAutoSize.StepBased(minFontSize = 8.sp, maxFontSize = 20.sp),
                    maxLines = 1,
                    overflow = TextOverflow.Clip,
                )
            }

            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(Xs),
            ) {
                Text(
                    text = "Invite friends to ${community.name}",
                    style = ScreenTitle,
                    color = TextPrimary,
                    textAlign = TextAlign.Center,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = if (hasCode) {
                        "Anyone with this code can join from the Add community screen."
                    } else {
                        "This community has no invite code yet."
                    },
                    style = MessageBody,
                    color = TextSecondary,
                    textAlign = TextAlign.Center,
                )
            }

            if (hasCode) {
                Column(
                    Modifier
                        .fillMaxWidth()
                        .background(SurfaceObsidian, CardShape)
                        .border(1.dp, HairlineBorder, CardShape)
                        .padding(horizontal = Lg, vertical = Md),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(Xs),
                ) {
                    Text(
                        text = "INVITE CODE",
                        style = BadgeLabel,
                        color = TextSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    // Codes must stay readable in full, so they wrap instead of ellipsizing.
                    SelectionContainer {
                        Text(
                            text = code,
                            style = ScreenTitle.copy(
                                fontFamily = FontFamily.Monospace,
                                letterSpacing = 0.12.em,
                            ),
                            color = MoltenAmber,
                            textAlign = TextAlign.Center,
                        )
                    }
                }

                OledPrimaryButton(
                    label = if (copied) "Copied" else "Copy code",
                    onClick = {
                        onCopyInviteCode(code)
                        copied = true
                    },
                    modifier = Modifier
                        .fillMaxWidth()
                        .semantics { liveRegion = LiveRegionMode.Polite },
                )
                OledSecondaryButton(
                    label = "Share invite",
                    onClick = { onShareInvite(community) },
                    modifier = Modifier.fillMaxWidth(),
                    icon = JsrIcons.ShareInvite,
                )
            } else {
                OledSecondaryButton(
                    label = "Close",
                    onClick = {
                        scope.launch { sheetState.hide() }.invokeOnCompletion { onDismiss() }
                    },
                    modifier = Modifier.fillMaxWidth(),
                )
            }
        }
    }
}
