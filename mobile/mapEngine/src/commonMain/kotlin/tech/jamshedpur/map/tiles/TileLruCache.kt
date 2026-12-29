package tech.jamshedpur.map.tiles

/**
 * Small LRU map built on insertion-ordered [LinkedHashMap] (common Kotlin has no access-order
 * mode): a hit re-inserts the entry at the tail and eviction removes from the head.
 * Not thread-safe; the tile layer uses it from the main thread only.
 *
 * [maxEntries] is a hard cap. Raster maps size it with
 * [RasterTileSource.DEFAULT_MAX_DECODED_TILES] (32 tiles: 16 MiB at RGB_565, 32 MiB at ARGB_8888).
 */
internal class TileLruCache<K : Any, V : Any>(
    val maxEntries: Int,
    private val onEvicted: (K, V) -> Unit = { _, _ -> },
) {
    init {
        require(maxEntries > 0) { "maxEntries must be positive" }
    }

    private val map = LinkedHashMap<K, V>()

    val size: Int get() = map.size

    operator fun contains(key: K): Boolean = map.containsKey(key)

    /** Returns the value and marks it most recently used. */
    operator fun get(key: K): V? {
        val value = map.remove(key) ?: return null
        map[key] = value
        return value
    }

    /** Returns the value without touching recency. */
    fun peek(key: K): V? = map[key]

    fun put(key: K, value: V) {
        map.remove(key)
        map[key] = value
        while (map.size > maxEntries) {
            val eldest = map.keys.first()
            val evicted = map.remove(eldest) ?: break
            onEvicted(eldest, evicted)
        }
    }

    fun clear() {
        map.clear()
    }
}
