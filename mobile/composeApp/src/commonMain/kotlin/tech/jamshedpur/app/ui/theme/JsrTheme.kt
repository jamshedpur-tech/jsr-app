package tech.jamshedpur.app.ui.theme

import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider

@Composable
fun JsrTheme(content: @Composable () -> Unit) {
    CompositionLocalProvider(
        LocalJsrColors provides SteelCityColors,
        LocalContentColor provides TextPrimary,
    ) {
        MaterialTheme(
            colorScheme = SteelCityScheme,
            typography = SteelCityTypography,
            shapes = SteelCityShapes,
            content = content,
        )
    }
}
