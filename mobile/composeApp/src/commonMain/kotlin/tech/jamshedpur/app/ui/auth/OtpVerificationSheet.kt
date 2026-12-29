package tech.jamshedpur.app.ui.auth

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.*
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.OtpCellShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SubtitleText
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xs
import kotlin.time.TimeSource

private const val CodeLength = 6
private fun String.isCompleteCode() = length == CodeLength && all { it in '0'..'9' }

private val DigitStyle = ScreenTitle.copy(
    fontSize = 24.sp,
    lineHeight = 1.25.em,
    fontWeight = FontWeight.SemiBold,
    fontFeatureSettings = "tnum",
)
private val TabularSupporting = SupportingText.copy(fontFeatureSettings = "tnum")

@Composable
fun OtpVerificationSheet(state: AuthUiState, onAction: (AuthAction) -> Unit) {
    val ready = !state.busy && state.otp.isCompleteCode()
    val verify = { if (ready) onAction(AuthAction.Verify) }
    AuthScaffold(
        bottomBar = {
            AuthBottomBar {
                OledPrimaryButton("Verify", verify, Modifier.fillMaxWidth(), enabled = ready)
            }
        },
    ) {
        // The 48dp target is pulled left so the arrow glyph lines up with the 24dp margin.
        OledIconButton(
            JsrIcons.ArrowBack, "Change email", { onAction(AuthAction.ChangeEmail) },
            Modifier.offset(x = (-12).dp, y = (-12).dp), enabled = !state.busy, tint = TextPrimary,
        )
        Spacer(Modifier.height(Xs))
        AuthHeading("Check your email")
        SentTo(state.email, enabled = !state.busy) { onAction(AuthAction.ChangeEmail) }
        Spacer(Modifier.height(Md))
        key(state.email, state.otpRequestId) {
            DigitField(state.otp, !state.busy, verify) { code ->
                onAction(AuthAction.OtpChanged(code))
                // Submit as soon as the sixth digit lands, whether typed or pasted.
                if (!state.busy && code.isCompleteCode()) onAction(AuthAction.Verify)
            }
        }
        AuthError(state.error)
        Spacer(Modifier.height(Sm))
        ResendTimer(state) { onAction(AuthAction.Resend) }
        if (!state.devOtpHint.isNullOrBlank()) {
            Text(
                "Dev code: ${state.devOtpHint}", Modifier.padding(top = Xs),
                style = TabularSupporting, color = TextMuted,
            )
        }
    }
}

// Separate items wrap cleanly on narrow screens and keep the address readable as its own node.
@Composable
private fun SentTo(email: String, enabled: Boolean, change: () -> Unit) {
    FlowRow(
        Modifier.fillMaxWidth().padding(top = Xs),
        horizontalArrangement = Arrangement.spacedBy(Xs),
    ) {
        Text(
            "Code sent to", Modifier.align(Alignment.CenterVertically),
            style = SubtitleText, color = TextSecondary, maxLines = 1,
        )
        Text(
            email, Modifier.align(Alignment.CenterVertically),
            style = SubtitleText, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
        Text(
            "Change",
            Modifier.align(Alignment.CenterVertically)
                .heightIn(min = MinTouchTarget)
                .clickable(enabled = enabled, onClickLabel = "Change email", role = Role.Button, onClick = change)
                .padding(horizontal = Xs)
                .wrapContentHeight(Alignment.CenterVertically),
            style = SubtitleText.copy(fontWeight = FontWeight.Medium), color = MoltenAmber, maxLines = 1,
        )
    }
}

@Composable
private fun ResendTimer(state: AuthUiState, resend: () -> Unit) {
    val interval = state.retryAfterSeconds.coerceAtLeast(0)
    val seconds by produceState(interval, state.email, state.otpRequestId, interval) {
        val start = TimeSource.Monotonic.markNow()
        do {
            val remaining = (interval * 1000L - start.elapsedNow().inWholeMilliseconds).coerceAtLeast(0)
            value = ((remaining + 999) / 1000).toInt()
            if (remaining > 0) delay((remaining - 1) % 1000 + 1)
        } while (value > 0)
    }
    val canResend = !state.busy && seconds == 0
    Text(
        buildAnnotatedString {
            append("Didn't receive a code? ")
            if (seconds > 0) {
                append("Resend in ${seconds / 60}:${(seconds % 60).toString().padStart(2, '0')}")
            } else {
                withStyle(SpanStyle(color = if (canResend) TextPrimary else TextMuted, fontWeight = FontWeight.Medium)) {
                    append("Resend code")
                }
            }
        },
        Modifier.heightIn(min = MinTouchTarget)
            .clickable(enabled = canResend, role = Role.Button, onClick = resend)
            .wrapContentHeight(Alignment.CenterVertically),
        style = TabularSupporting, color = TextMuted,
    )
}

// One native editing target keeps paste, deletion and accessibility independent of cell width.
@Composable
private fun DigitField(code: String, enabled: Boolean, verify: () -> Unit, update: (String) -> Unit) {
    var focused by remember { mutableStateOf(false) }
    val editor = remember { TextFieldState(code) }
    val focus = remember { FocusRequester() }
    val latestUpdate by rememberUpdatedState(update)
    val latestCode by rememberUpdatedState(code)
    LaunchedEffect(editor) {
        focus.requestFocus()
        snapshotFlow { editor.text.toString() }.collect { if (it != latestCode) latestUpdate(it) }
    }
    LaunchedEffect(code) {
        if (editor.text.toString() != code) editor.setTextAndPlaceCursorAtEnd(code)
    }
    BasicTextField(
        state = editor,
        inputTransformation = InputTransformation {
            // A pasted full code replaces any partial entry. Ignore extra keystrokes at six.
            val inserted = if (changes.changeCount == 1) {
                val range = changes.getRange(0)
                asCharSequence().subSequence(range.min, range.max).filter { it in '0'..'9' }
            } else ""
            val digits = if (inserted.length == CodeLength) inserted else asCharSequence().filter { it in '0'..'9' }
            if (digits.length > CodeLength) revertAllChanges()
            else {
                if (digits.toString() != asCharSequence().toString()) replace(0, length, digits)
                placeCursorAtEnd()
            }
        },
        modifier = Modifier.fillMaxWidth().focusRequester(focus).onFocusChanged { focused = it.isFocused }
            .semantics { contentDescription = "Six-digit email code" },
        enabled = enabled, lineLimits = TextFieldLineLimits.SingleLine,
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.NumberPassword, imeAction = ImeAction.Done),
        onKeyboardAction = { verify() },
        textStyle = MessageBody.copy(color = Color.Transparent),
        cursorBrush = SolidColor(Color.Transparent),
        decorator = { input ->
            Box(contentAlignment = Alignment.CenterStart) {
                val digits = editor.text
                Row(
                    Modifier.widthIn(max = 376.dp).fillMaxWidth().clearAndSetSemantics {},
                    horizontalArrangement = Arrangement.spacedBy(Sm),
                ) {
                    repeat(CodeLength) { index ->
                        val active = focused && index == editor.selection.end.coerceAtMost(CodeLength - 1)
                        Box(
                            Modifier.weight(1f).heightIn(min = 56.dp).clip(OtpCellShape).background(SurfaceSlate),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                digits.getOrNull(index)?.toString().orEmpty(),
                                style = DigitStyle, color = TextPrimary,
                                maxLines = 1, overflow = TextOverflow.Clip,
                            )
                            if (active) {
                                Box(
                                    Modifier.align(Alignment.BottomCenter).fillMaxWidth().height(2.dp)
                                        .background(MoltenAmber),
                                )
                            }
                        }
                    }
                }
                input()
            }
        },
    )
}
