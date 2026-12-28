package tech.jamshedpur.app.ui.theme

import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Shapes
import androidx.compose.ui.unit.dp

val CardRadius = 16.dp
val PillRadius = 999.dp
val BubbleRadius = 14.dp
val RailIconRadius = 14.dp

val CardShape = RoundedCornerShape(CardRadius)
val PillShape = RoundedCornerShape(PillRadius)
val BubbleShape = RoundedCornerShape(BubbleRadius)
val RailIconShape = RoundedCornerShape(RailIconRadius)

internal val SteelCityShapes = Shapes(
    extraSmall = RoundedCornerShape(Xs),
    small = RoundedCornerShape(Sm),
    medium = BubbleShape,
    large = CardShape,
    extraLarge = RoundedCornerShape(Xl),
)
