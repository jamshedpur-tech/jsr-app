package tech.jamshedpur.map.geo

import androidx.compose.runtime.Immutable

/** An XYZ (slippy map) tile address. `y = 0` is the northernmost row. */
@Immutable
data class TileId(val z: Int, val x: Int, val y: Int) {
    init {
        require(z in 0..WebMercator.MAX_TILE_ZOOM) { "z=$z out of range" }
        val n = 1 shl z
        require(x in 0 until n && y in 0 until n) { "tile $z/$x/$y out of range" }
    }

    /** The tile one zoom level up that contains this one, or null at z0. */
    val parent: TileId? get() = if (z == 0) null else TileId(z - 1, x shr 1, y shr 1)

    /** The tile [levels] zoom levels up (`levels` in 0..z). */
    fun ancestor(levels: Int): TileId {
        require(levels in 0..z) { "levels=$levels out of range for z=$z" }
        return if (levels == 0) this else TileId(z - levels, x shr levels, y shr levels)
    }

    /** The area this tile covers in normalized Mercator units. */
    val mercatorRect: MercatorRect
        get() {
            val n = (1 shl z).toDouble()
            return MercatorRect(x / n, y / n, (x + 1) / n, (y + 1) / n)
        }

    override fun toString(): String = "$z/$x/$y"
}
