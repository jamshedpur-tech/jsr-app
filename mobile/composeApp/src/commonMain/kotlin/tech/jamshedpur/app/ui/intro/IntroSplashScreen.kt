package tech.jamshedpur.app.ui.intro

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.SubtitleText
import tech.jamshedpur.app.ui.theme.TextPrimary

// The mark and wordmark settle within this window; the intro then hands off.
private const val DurationMs = 550
private fun Float.phase(start: Int, end: Int) = ((this - start) / (end - start)).coerceIn(0f, 1f)

private val Wordmark = SubtitleText.copy(
    fontSize = 18.sp,
    lineHeight = 1.35.em,
    fontWeight = FontWeight.Medium,
    letterSpacing = (-0.01).em,
)

@Composable
fun IntroSplashScreen(skipImmediately: Boolean, onFinished: () -> Unit) {
    val latestFinish by rememberUpdatedState(onFinished)
    var finished by remember { mutableStateOf(false) }
    if (finished) return
    val finish = {
        if (!finished) {
            finished = true
            latestFinish()
        }
    }
    if (skipImmediately) {
        LaunchedEffect(Unit) { finish() }
        return
    }

    val clock = remember { Animatable(0f) }
    LaunchedEffect(Unit) {
        clock.animateTo(DurationMs.toFloat(), tween(DurationMs, easing = LinearEasing))
        finish()
    }
    // Tapping anywhere skips silently. The description keeps the action discoverable to
    // accessibility services and tests without drawing a prompt.
    Box(
        Modifier.fillMaxSize().background(CanvasBlack)
            .semantics { contentDescription = "Tap to enter" }
            .clickable(
                interactionSource = null,
                indication = null,
                onClickLabel = "Skip intro",
                onClick = finish,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            Modifier.padding(horizontal = Lg),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(Lg),
        ) {
            JsrMonogram(
                Modifier.size(88.dp, 36.dp).graphicsLayer {
                    val p = FastOutSlowInEasing.transform(clock.value.phase(0, 400))
                    alpha = p
                    val settle = 0.96f + 0.04f * p
                    scaleX = settle
                    scaleY = settle
                    translationY = 6.dp.toPx() * (1 - p)
                },
            )
            Text(
                buildAnnotatedString {
                    append("jamshedpur")
                    withStyle(SpanStyle(color = MoltenAmber)) { append(".tech") }
                },
                Modifier.graphicsLayer {
                    alpha = FastOutSlowInEasing.transform(clock.value.phase(150, 500))
                },
                style = Wordmark, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

// Flat geometric "JSR" on an 88 × 36 grid with 8-unit strokes. Only the J's
// bottom-left corner block is amber.
private const val MarkWidth = 88f
private const val MarkHeight = 36f

@Composable
internal fun JsrMonogram(modifier: Modifier) {
    val letters = remember {
        PathParser().parsePathString(
            // J: stem with a rounded outer corner into the foot.
            "M18 0H26V26A10 10 0 0 1 16 36H6V28H16A2 2 0 0 0 18 26Z" +
                // S: three bars joined on alternating sides.
                "M31 0H55V8H31ZM31 0H39V22H31ZM31 14H55V22H31ZM47 14H55V36H47ZM31 28H55V36H31Z" +
                // R: stem, bowl with a counter wound in reverse, and a slanted leg.
                "M60 0H68V36H60ZM60 0H77A11 11 0 0 1 77 22H60Z" +
                "M68 8V14H77A3 3 0 0 0 77 8Z" +
                "M71 22H80L88 32V36H81Z",
        ).toPath()
    }
    val accent = remember { PathParser().parsePathString("M0 28H6V36H0Z").toPath() }
    Canvas(modifier) {
        scale(size.width / MarkWidth, size.height / MarkHeight, Offset.Zero) {
            drawPath(letters, TextPrimary)
            drawPath(accent, MoltenAmber)
        }
    }
}
