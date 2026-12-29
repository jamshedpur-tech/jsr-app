package tech.jamshedpur.app.ui.auth

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.DangerCoral
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrTextField
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.OledSecondaryButton
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SubtitleText
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xl

enum class AuthStep { LANDING, OTP_VERIFY, ONBOARDING }

@Immutable
data class AuthUiState(
    val step: AuthStep = AuthStep.LANDING,
    val email: String = "",
    val otp: String = "",
    val devOtpHint: String? = null,
    val retryAfterSeconds: Int = 45,
    // Increment after each successful resend, even when the retry interval stays the same.
    val otpRequestId: Long = 0,
    val displayName: String = "",
    val handle: String = "",
    val locality: String? = null,
    val builder: Boolean = false,
    val busy: Boolean = false,
    val error: String? = null,
)

sealed interface AuthAction {
    data class EmailChanged(val value: String) : AuthAction
    data object RequestOtp : AuthAction
    data object GoogleSignIn : AuthAction
    data object DevQuickLogin : AuthAction
    data class OtpChanged(val value: String) : AuthAction
    data object Verify : AuthAction
    data object Resend : AuthAction
    data object ChangeEmail : AuthAction
    data class NameChanged(val value: String) : AuthAction
    data class HandleChanged(val value: String) : AuthAction
    data class LocalityChanged(val value: String?) : AuthAction
    data object ToggleBuilder : AuthAction
    data object Enter : AuthAction
}

@Composable
fun AuthScreen(
    state: AuthUiState,
    onAction: (AuthAction) -> Unit,
    showDevQuickLogin: Boolean = false,
) {
    when (state.step) {
        AuthStep.LANDING -> Landing(state, onAction, showDevQuickLogin)
        AuthStep.OTP_VERIFY -> OtpVerificationSheet(state, onAction)
        AuthStep.ONBOARDING -> OnboardingProfileScreen(state, onAction)
    }
}

private val AuthMaxWidth = 460.dp

/**
 * Top-aligned auth layout. Content never re-centres when the keyboard opens; anything in
 * [bottomBar] rides directly above the IME and the scrollable form shrinks to fit.
 */
@Composable
internal fun AuthScaffold(
    bottomBar: @Composable () -> Unit = {},
    content: @Composable ColumnScope.() -> Unit,
) {
    Scaffold(
        containerColor = CanvasBlack,
        contentColor = TextPrimary,
        // Covers status, navigation and IME insets when no bottom bar is shown.
        contentWindowInsets = WindowInsets.safeDrawing,
        bottomBar = bottomBar,
    ) { padding ->
        Box(
            Modifier.fillMaxSize().padding(padding).verticalScroll(rememberScrollState()),
            contentAlignment = Alignment.TopCenter,
        ) {
            Column(
                Modifier.widthIn(max = AuthMaxWidth).fillMaxWidth().padding(horizontal = Xl, vertical = Xl),
                content = content,
            )
        }
    }
}

/** Pins its content above the IME and navigation bar, aligned with the form's 24dp margins. */
@Composable
internal fun AuthBottomBar(content: @Composable ColumnScope.() -> Unit) {
    Box(
        Modifier.fillMaxWidth().background(CanvasBlack).imePadding().navigationBarsPadding()
            .padding(horizontal = Xl, vertical = Lg),
        contentAlignment = Alignment.TopCenter,
    ) {
        Column(
            Modifier.widthIn(max = AuthMaxWidth).fillMaxWidth(),
            horizontalAlignment = Alignment.CenterHorizontally,
            content = content,
        )
    }
}

@Composable
internal fun AuthHeading(title: String, subtitle: String? = null) {
    Text(
        title, Modifier.semantics { heading() },
        style = ScreenTitle, color = TextPrimary,
    )
    if (subtitle != null) {
        Text(subtitle, Modifier.padding(top = 6.dp), style = SubtitleText, color = TextSecondary)
    }
}

@Composable
private fun Landing(state: AuthUiState, send: (AuthAction) -> Unit, showDev: Boolean) = AuthScaffold(
    bottomBar = {
        if (showDev) {
            AuthBottomBar {
                Text(
                    "Dev sign-in",
                    Modifier.heightIn(min = MinTouchTarget)
                        .clickable(enabled = !state.busy, role = Role.Button) { send(AuthAction.DevQuickLogin) }
                        .padding(horizontal = Md).wrapContentHeight(Alignment.CenterVertically),
                    style = SupportingText, color = TextMuted, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            }
        }
    },
) {
    JsrMark()
    Spacer(Modifier.height(Xl))
    AuthHeading("Sign in to Jamshedpur", "City-scale channels for builders, students, and locals.")
    Spacer(Modifier.height(28.dp))
    val canRequestOtp = !state.busy && state.email.isNotBlank()
    JsrTextField(
        value = state.email,
        onValueChange = { send(AuthAction.EmailChanged(it.trim())) },
        placeholder = "you@example.com",
        enabled = !state.busy,
        keyboardOptions = KeyboardOptions(
            keyboardType = KeyboardType.Email, imeAction = ImeAction.Done, autoCorrectEnabled = false,
        ),
        keyboardActions = KeyboardActions(onDone = {
            if (canRequestOtp) send(AuthAction.RequestOtp)
        }),
        label = "Email",
    )
    AuthError(state.error)
    Spacer(Modifier.height(Md))
    OledPrimaryButton(
        "Continue with email", { send(AuthAction.RequestOtp) }, Modifier.fillMaxWidth(),
        enabled = canRequestOtp,
    )
    Row(Modifier.padding(vertical = Lg), verticalAlignment = Alignment.CenterVertically) {
        HorizontalDivider(Modifier.weight(1f), color = HairlineBorder)
        Text("or", Modifier.padding(horizontal = Lg), style = TimestampMono, color = TextMuted)
        HorizontalDivider(Modifier.weight(1f), color = HairlineBorder)
    }
    OledSecondaryButton(
        "Continue with Google", { send(AuthAction.GoogleSignIn) }, Modifier.fillMaxWidth(),
        enabled = !state.busy, leading = { GoogleGlyph() },
    )
    if (state.busy) {
        LinearProgressIndicator(
            Modifier.fillMaxWidth().padding(top = Xl), color = TextSecondary, trackColor = SurfaceSlate,
        )
    }
}

/** Compact "JSR •" wordmark. Decorative: the heading below names the screen. */
@Composable
private fun JsrMark() {
    Text(
        buildAnnotatedString {
            append("JSR ")
            withStyle(SpanStyle(color = MoltenAmber)) { append("•") }
        },
        Modifier.clearAndSetSemantics {},
        style = ChannelHeader, color = TextPrimary, maxLines = 1,
    )
}

@Composable
private fun GoogleGlyph() {
    Canvas(Modifier.size(18.dp)) {
        val width = size.width * .2f
        val inset = Offset(width / 2, width / 2)
        val bounds = size * .8f
        fun arc(color: Color, start: Float, sweep: Float) {
            drawArc(color, start, sweep, false, inset, bounds, style = Stroke(width))
        }
        arc(Color(0xFFEA4335), 208f, 108f)
        arc(Color(0xFFFBBC05), 152f, 57f)
        arc(Color(0xFF34A853), 48f, 105f)
        val blue = Color(0xFF4285F4)
        arc(blue, 0f, 49f)
        drawLine(blue, center, Offset(size.width, center.y), width)
    }
}

@Composable
internal fun AuthError(message: String?) {
    if (!message.isNullOrBlank()) {
        Text(
            message, Modifier.padding(top = Sm).semantics { liveRegion = LiveRegionMode.Polite },
            color = DangerCoral, style = SupportingText,
        )
    }
}
