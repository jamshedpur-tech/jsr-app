package tech.jamshedpur.app.ui.auth

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.input.*
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.input.*
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.delay
import tech.jamshedpur.app.ui.theme.*
import kotlin.time.TimeSource

@Composable
fun OtpVerificationSheet(state: AuthUiState, onAction: (AuthAction) -> Unit) = AuthPage {
    Text("Check your email", style = ScreenTitle, color = TextPrimary)
    OledCard(Modifier.fillMaxWidth()) {
        Text("Enter the six-digit code sent to", color = TextSecondary)
        Text(state.email, style = MessageAuthor, maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (!state.devOtpHint.isNullOrBlank()) {
            Text(
                "Dev OTP • ${state.devOtpHint}",
                Modifier.padding(top = Md).background(ElectricCyanGlow, BubbleShape).padding(Md),
                color = ElectricCyan, style = TimestampMono,
            )
        }
        Spacer(Modifier.height(Xl))
        val ready = !state.busy && state.otp.length == 6 && state.otp.all { it in '0'..'9' }
        val verify = { if (ready) onAction(AuthAction.Verify) }
        key(state.email, state.otpRequestId) {
            DigitField(state.otp, !state.busy, verify) { onAction(AuthAction.OtpChanged(it)) }
        }
        AuthError(state.error)
        ResendTimer(state) { onAction(AuthAction.Resend) }
        OledPrimaryButton("Verify & Enter", verify, Modifier.fillMaxWidth(), enabled = ready)
    }
    TextButton(
        onClick = { onAction(AuthAction.ChangeEmail) }, enabled = !state.busy,
        modifier = Modifier.heightIn(min = MinTouchTarget),
    ) { Text("Change email") }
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
    TextButton(
        onClick = resend, enabled = !state.busy && seconds == 0,
        modifier = Modifier.fillMaxWidth().heightIn(min = MinTouchTarget),
    ) {
        if (seconds > 0) Text("Resend in ${seconds}s", color = TextSecondary, style = TimestampMono)
        else Text("Resend code")
    }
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
            val digits = if (inserted.length == 6) inserted else asCharSequence().filter { it in '0'..'9' }
            if (digits.length > 6) revertAllChanges()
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
                    Modifier.fillMaxWidth().clearAndSetSemantics {},
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    repeat(6) { index ->
                        val active = focused && index == editor.selection.end.coerceAtMost(5)
                        val border = when {
                            active -> MoltenAmber
                            index < digits.length -> TextMuted
                            else -> HairlineBorder
                        }
                        val glow = if (active) Modifier.shadow(
                            8.dp, BubbleShape, ambientColor = MoltenAmber, spotColor = MoltenAmber,
                        ) else Modifier
                        Box(
                            Modifier.weight(1f).heightIn(min = 60.dp).then(glow)
                                .background(if (active) SurfaceHover else SurfaceObsidian, BubbleShape)
                                .border(if (active) 2.dp else 1.dp, border, BubbleShape),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                digits.getOrNull(index)?.toString().orEmpty(),
                                style = ScreenTitle, fontFamily = FontFamily.Monospace, color = TextPrimary,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
                input()
            }
        },
    )
}
