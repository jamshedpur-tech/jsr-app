package tech.jamshedpur.app.ui.auth

import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import tech.jamshedpur.app.ui.intro.JsrEmblem
import tech.jamshedpur.app.ui.theme.*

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

@Composable
internal fun AuthPage(content: @Composable ColumnScope.() -> Unit) {
    Box(
        Modifier.fillMaxSize().background(CanvasBlack).drawWithCache {
            val glow = Brush.radialGradient(
                listOf(MoltenAmberGlow, Color.Transparent),
                center = Offset(size.width / 2, 0f), radius = 350.dp.toPx(),
            )
            onDrawBehind { drawRect(glow) }
        }.safeDrawingPadding().imePadding().verticalScroll(rememberScrollState()),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            Modifier.widthIn(max = 460.dp).fillMaxWidth().padding(horizontal = Lg, vertical = Xl),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(Lg),
            content = content,
        )
    }
}

@Composable
private fun Landing(state: AuthUiState, send: (AuthAction) -> Unit, showDev: Boolean) = AuthPage {
    JsrEmblem(Modifier.size(90.dp, 40.dp))
    Text("Welcome to Jamshedpur Tech", style = DisplayTitle, color = TextPrimary, textAlign = TextAlign.Center)
    Text(
        "Fast, city-scale channels for builders, students & locals.",
        style = MessageBody, color = TextSecondary, textAlign = TextAlign.Center,
    )
    OledCard(Modifier.fillMaxWidth().shadow(12.dp, CardShape)) {
        val canRequestOtp = !state.busy && state.email.isNotBlank()
        AuthField(
            "Email", state.email, !state.busy,
            keyboardOptions = KeyboardOptions(
                keyboardType = KeyboardType.Email, imeAction = ImeAction.Done, autoCorrectEnabled = false,
            ),
            keyboardActions = KeyboardActions(onDone = {
                if (canRequestOtp) send(AuthAction.RequestOtp)
            }),
        ) {
            send(AuthAction.EmailChanged(it.trim()))
        }
        AuthError(state.error)
        Spacer(Modifier.height(Lg))
        OledPrimaryButton(
            "Get Email Code", { send(AuthAction.RequestOtp) }, Modifier.fillMaxWidth(),
            enabled = canRequestOtp,
        )
        Row(Modifier.padding(vertical = Lg), verticalAlignment = Alignment.CenterVertically) {
            HorizontalDivider(Modifier.weight(1f), color = HairlineBorder)
            Text("or", Modifier.padding(horizontal = Md), color = TextSecondary)
            HorizontalDivider(Modifier.weight(1f), color = HairlineBorder)
        }
        OutlinedButton(
            onClick = { send(AuthAction.GoogleSignIn) },
            modifier = Modifier.fillMaxWidth().heightIn(min = MinTouchTarget),
            enabled = !state.busy, shape = CardShape,
            colors = ButtonDefaults.outlinedButtonColors(containerColor = SurfaceSlate, contentColor = TextPrimary),
            border = BorderStroke(1.dp, HairlineBorder),
            contentPadding = PaddingValues(Md),
        ) {
            GoogleGlyph()
            Spacer(Modifier.width(Md))
            Text("Sign in with Google", style = ButtonLabel, textAlign = TextAlign.Center)
        }
    }
    if (showDev) {
        TextButton(
            onClick = { send(AuthAction.DevQuickLogin) }, enabled = !state.busy,
            modifier = Modifier.heightIn(min = MinTouchTarget), shape = PillShape,
            colors = ButtonDefaults.textButtonColors(containerColor = ElectricCyanGlow, contentColor = ElectricCyan),
        ) {
            Text("Dev Quick Sign-In (Bistupur Dev)", style = BadgeLabel, textAlign = TextAlign.Center)
        }
    }
    if (state.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
}

@Composable
private fun GoogleGlyph() {
    Canvas(Modifier.size(20.dp)) {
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
internal fun AuthField(
    label: String,
    value: String,
    enabled: Boolean,
    keyboardOptions: KeyboardOptions = KeyboardOptions.Default,
    keyboardActions: KeyboardActions = KeyboardActions.Default,
    invalid: Boolean = false,
    prefix: (@Composable () -> Unit)? = null,
    onChange: (String) -> Unit,
) {
    OutlinedTextField(
        value, onChange, Modifier.fillMaxWidth().heightIn(min = 56.dp),
        enabled = enabled, label = { Text(label) }, prefix = prefix, singleLine = true,
        keyboardOptions = keyboardOptions, keyboardActions = keyboardActions, isError = invalid,
        shape = BubbleShape,
        colors = OutlinedTextFieldDefaults.colors(
            focusedContainerColor = SurfaceSlate, unfocusedContainerColor = SurfaceSlate,
            focusedBorderColor = MoltenAmber, unfocusedBorderColor = HairlineBorder,
            errorBorderColor = DangerCoral,
        ),
    )
}

@Composable
internal fun AuthError(message: String?) {
    if (!message.isNullOrBlank()) {
        Text(
            message, Modifier.padding(top = Sm).semantics { liveRegion = LiveRegionMode.Polite },
            color = DangerCoral, style = MaterialTheme.typography.bodyMedium,
        )
    }
}
