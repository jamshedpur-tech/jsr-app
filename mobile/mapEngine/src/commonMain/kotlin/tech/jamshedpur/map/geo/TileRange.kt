package tech.jamshedpur.map.geo

import androidx.compose.runtime.Immutable
import kotlin.math.ceil
import kotlin.math.floor

/** An inclusive block of tiles at one zoom level. Empty when `maxX < minX` or `maxY < minY`. */
@Immutable
data class TileRange(
    val z: Int,
    val minX: Int,
    val minY: Int,
    val maxX: Int,
    val maxY: Int,
) {
    val isEmpty: Boolean get() = maxX < minX || maxY < minY
    val columns: Int get() = if (isEmpty) 0 else maxX - minX + 1
    val rows: Int get() = if (isEmpty) 0 else maxY - minY + 1
    val count: Int get() = columns * rows

    operator fun contains(tile: TileId): Boolean =
        tile.z == z && tile.x in minX..maxX && tile.y in minY..maxY

    /** Visits tiles row by row, north to south. Allocation-free apart from the [TileId]s. */
    inline fun forEach(action: (TileId) -> Unit) {
        if (isEmpty) return
        for (y in minY..maxY) {
            for (x in minX..maxX) action(TileId(z, x, y))
        }
    }

    fun toList(): List<TileId> {
        val out = ArrayList<TileId>(count)
        forEach { out.add(it) }
        return out
    }

    companion object {
        val EMPTY: TileRange = TileRange(z = 0, minX = 0, minY = 0, maxX = -1, maxY = -1)

        /**
         * Tiles at [z] that overlap [rect]. The right and bottom edges are exclusive, so a rect
         * ending exactly on a tile boundary does not pull in a zero-area column or row.
         */
        fun covering(rect: MercatorRect, z: Int): TileRange {
            if (rect.isEmpty) return EMPTY
            val n = WebMercator.tilesPerAxis(z)
            val max = n - 1
            val minX = floor(rect.left * n).toInt().coerceIn(0, max)
            val minY = floor(rect.top * n).toInt().coerceIn(0, max)
            val maxX = (ceil(rect.right * n).toInt() - 1).coerceIn(minX, max)
            val maxY = (ceil(rect.bottom * n).toInt() - 1).coerceIn(minY, max)
            return TileRange(z, minX, minY, maxX, maxY)
        }

        fun covering(bounds: GeoBounds, z: Int): TileRange = covering(bounds.toMercatorRect(), z)
    }
}
