package tech.jamshedpur.app.ui.intro

import androidx.compose.animation.core.*
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.*
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import tech.jamshedpur.app.ui.theme.*

private const val DurationMs = 850
private fun Float.phase(start: Int, end: Int) = ((this - start) / (end - start)).coerceIn(0f, 1f)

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
    Box(
        Modifier.fillMaxSize().background(CanvasBlack)
            .clickable(onClickLabel = "Skip intro", onClick = finish)
            .drawWithCache {
                // Three shared edges per hexagon keep every line at the same opacity.
                val grid = Path()
                val r = 21.dp.toPx()
                val h = r * 0.8660254f
                var x = -r
                var odd = false
                while (x < size.width + r) {
                    var y = if (odd) -h else 0f
                    while (y < size.height + 2 * h) {
                        grid.moveTo(x - r, y)
                        grid.lineTo(x - r / 2, y - h)
                        grid.lineTo(x + r / 2, y - h)
                        grid.lineTo(x + r, y)
                        y += 2 * h
                    }
                    x += 1.5f * r
                    odd = !odd
                }
                val stroke = Stroke(0.7.dp.toPx())
                onDrawBehind {
                    drawPath(grid, TextSecondary, alpha = .09f * clock.value.phase(0, 220), style = stroke)
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        Canvas(Modifier.size(196.dp)) {
            val t = clock.value
            val heat = t.phase(0, 180) * (1f - t.phase(220, 520))
            val radius = size.minDimension / 2
            drawCircle(
                Brush.radialGradient(listOf(MoltenAmber, Color.Transparent), center, radius),
                radius, alpha = heat * .6f,
            )
            drawCircle(MoltenAmber, 6.dp.toPx() * heat)
            drawCircle(TextPrimary, 3.dp.toPx() * heat)
        }
        JsrEmblem(Modifier.size(144.dp, 64.dp)) { clock.value }
        Column(
            Modifier.padding(horizontal = Lg).offset(y = 85.dp).graphicsLayer {
                val p = FastOutSlowInEasing.transform(clock.value.phase(560, 785))
                alpha = p
                translationY = 14.dp.toPx() * (1 - p)
            },
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text(
                buildAnnotatedString {
                    append("jamshedpur")
                    withStyle(SpanStyle(color = MoltenAmber)) { append(".tech") }
                },
                style = DisplayTitle, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                autoSize = TextAutoSize.StepBased(16.sp, 30.sp),
            )
            Text(
                "STEEL CITY • REAL-TIME", Modifier.padding(top = Sm),
                style = BadgeLabel, letterSpacing = 2.sp, color = TextSecondary,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        Text(
            "Tap to enter", Modifier.align(Alignment.BottomCenter).navigationBarsPadding().padding(Lg),
            style = BadgeLabel, color = TextSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis,
        )
    }
}

// Three angular, folded beams in a 108 × 48 viewport. The landing screen uses the settled pose.
@Composable
internal fun JsrEmblem(modifier: Modifier, elapsed: () -> Float = { DurationMs.toFloat() }) {
    val beams = remember {
        listOf(
            "M12 5H37L30 33L18 43H0L3 32H15L20 28L23 16H9Z",
            "M48 5H73L70 15H50L49 19H68L65 33L54 43H29L32 33H54L55 29H36L39 14Z",
            "M77 5H100L108 15L105 26L96 32L103 43H89L79 27L81 23H93L95 16H85L78 43H67Z",
        ).map { PathParser().parsePathString(it).toPath() }
    }
    // Bevels catch the light along the three angled returns.
    val bevels = remember {
        listOf(
            "M3 32H15L20 28L18 37L10 43H0L8 37Z",
            "M39 14L48 5H60L50 15L49 19H36Z",
            "M95 16L100 5L108 15L105 26L99 19L93 23Z",
        ).map { PathParser().parsePathString(it).toPath() }
    }
    val snap = remember {
        TargetBasedAnimation(spring<Float>(dampingRatio = .66f, stiffness = 1100f), Float.VectorConverter, 0f, 1f)
    }
    val steel = remember {
        Brush.linearGradient(listOf(WarningGold, MoltenAmber, ElectricCyan), Offset.Zero, Offset(108f, 48f))
    }
    Canvas(modifier) {
        val t = elapsed()
        if (t < 220) return@Canvas
        val sweep = -45f + 205f * t.phase(260, 560)
        val shine = if (t < 560) Brush.linearGradient(
            listOf(Color.Transparent, MoltenAmber, TextPrimary, ElectricCyan, Color.Transparent),
            Offset(sweep, 0f), Offset(sweep + 32, 12f),
        ) else null
        scale(size.width / 108, size.height / 48, Offset.Zero) {
            beams.forEachIndexed { index, beam ->
                val age = t - 220 - index * 36
                if (age < 0) return@forEachIndexed
                val distance = if (t >= 560) 0f else 1f - snap.getValueFromNanos((age * 1_000_000).toLong())
                translate((index - 1) * 55f * distance, (if (index == 1) -44f else 28f) * distance) {
                    val opacity = age.phase(0, 75)
                    drawPath(beam, steel, alpha = opacity)
                    drawPath(bevels[index], TextPrimary, alpha = .25f * opacity)
                    if (shine != null) drawPath(beam, shine, alpha = opacity)
                }
            }
        }
    }
}
