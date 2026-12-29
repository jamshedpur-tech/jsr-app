package tech.jamshedpur.map

import kotlin.random.Random
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertTrue
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.TimeSource
import tech.jamshedpur.map.cluster.ClusterItem
import tech.jamshedpur.map.cluster.GridClusterer
import tech.jamshedpur.map.cluster.MapMarker
import tech.jamshedpur.map.cluster.MarkerShape
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.WebMercator

private const val AMBER = 0xFFFF8A2B.toInt()
private const val CYAN = 0xFF22D3EE.toInt()
private const val CORAL = 0xFFF87171.toInt()
private const val SLATE = 0xFF121722.toInt()

internal fun randomPins(count: Int, seed: Int = 42): List<MapMarker> {
    val random = Random(seed)
    val accents = intArrayOf(AMBER, CYAN, CORAL)
    return List(count) { i ->
        MapMarker(
            id = "pin-${i.toString().padStart(4, '0')}",
            lat = JamshedpurBounds.SOUTH + random.nextDouble() * (JamshedpurBounds.NORTH - JamshedpurBounds.SOUTH),
            lng = JamshedpurBounds.WEST + random.nextDouble() * (JamshedpurBounds.EAST - JamshedpurBounds.WEST),
            category = "cat-${i % 4}",
            accentArgb = accents[i % accents.size],
            fillArgb = SLATE,
            shape = MarkerShape.entries[i % MarkerShape.entries.size],
        )
    }
}

class GridClustererTest {
    private val clusterer = GridClusterer()
    private val pins = randomPins(500)

    private fun levels(): List<Float> {
        val out = ArrayList<Float>()
        var z = JamshedpurBounds.MIN_ZOOM
        while (z <= JamshedpurBounds.MAX_ZOOM) {
            out.add(z)
            z += 0.5f
        }
        return out
    }

    @Test
    fun everyPinAppearsExactlyOnceAtEveryZoom() {
        for (zoom in levels()) {
            val items = clusterer.cluster(pins, zoom)
            val ids = items.flatMap { item ->
                when (item) {
                    is ClusterItem.Single -> listOf(item.marker.id)
                    is ClusterItem.Cluster -> item.memberIds
                }
            }
            assertEquals(500, ids.size, "pin count at z$zoom")
            assertEquals(500, ids.toSet().size, "duplicate pins at z$zoom")
            assertEquals(500, items.sumOf { it.count }, "counts at z$zoom")
        }
    }

    @Test
    fun clustersShrinkWithZoomOut() {
        val far = clusterer.cluster(pins, JamshedpurBounds.MIN_ZOOM)
        val near = clusterer.cluster(pins, JamshedpurBounds.MAX_ZOOM)
        // The whole city is ~340 x 300 dp at z10.5, so 48 dp clusters leave well under 100 items.
        assertTrue(far.size < 100, "z10.5 items: ${far.size}")
        // At z17.5, 48 dp is ~37 m: random pins over ~1,000 km2 are almost all single.
        assertTrue(near.count { it is ClusterItem.Single } >= 490, "z17.5 singles")
        assertTrue(far.size < near.size)
    }

    @Test
    fun singlesAreAlwaysFartherApartThanTheMergeRadius() {
        for (zoom in listOf(11f, 13f, 15f)) {
            val radius = GridClusterer.DEFAULT_CELL_SIZE_DP / WebMercator.worldSizeDp(zoom.toDouble())
            val singles = clusterer.cluster(pins, zoom).filterIsInstance<ClusterItem.Single>()
            for (i in singles.indices) {
                for (j in i + 1 until singles.size) {
                    val dx = singles[i].worldX - singles[j].worldX
                    val dy = singles[i].worldY - singles[j].worldY
                    assertTrue(dx * dx + dy * dy > radius * radius, "singles within radius at z$zoom")
                }
            }
        }
    }

    @Test
    fun resultIsWorldAnchoredAndOrderIndependent() {
        fun signature(items: List<ClusterItem>) = items.map { item ->
            when (item) {
                is ClusterItem.Single -> item.key to listOf(item.key)
                is ClusterItem.Cluster -> item.key to item.memberIds
            }
        }.toSet()

        val zoom = 13f
        val baseline = signature(clusterer.cluster(pins, zoom))
        val shuffled = signature(clusterer.cluster(pins.shuffled(Random(7)), zoom))
        assertEquals(baseline, shuffled, "input order must not change clusters")

        // A pin far outside every cluster radius (and first in id order) changes nothing else.
        val stray = MapMarker("aaa-stray", lat = 22.0, lng = 85.0, category = "x", accentArgb = AMBER, fillArgb = SLATE)
        val withStray = signature(clusterer.cluster(pins + stray, zoom))
        assertEquals(baseline + ("aaa-stray" to listOf("aaa-stray")), withStray)

        // The index returns the same lists as direct clustering, cached per 0.5 level.
        val index = clusterer.index(pins)
        assertEquals(baseline, signature(index.itemsAt(13.2f)))
        assertTrue(index.itemsAt(13.0f) === index.itemsAt(13.49f), "same level is cached")
        assertEquals(13.0f, index.levelFor(13.49f))
        assertEquals(17.5f, index.levelFor(30f))
        assertEquals(10.5f, index.levelFor(2f))
    }

    @Test
    fun selectedPinsAreNeverClustered() {
        val stacked = List(5) { i ->
            MapMarker("p$i", lat = 22.8, lng = 86.2, category = "c", accentArgb = AMBER, fillArgb = SLATE, isSelected = i == 3)
        }
        val items = clusterer.cluster(stacked, JamshedpurBounds.MAX_ZOOM)
        assertEquals(2, items.size)
        val selected = items.filterIsInstance<ClusterItem.Single>().single()
        assertEquals("p3", selected.marker.id)
        val cluster = assertIs<ClusterItem.Cluster>(items.single { it is ClusterItem.Cluster })
        assertEquals(listOf("p0", "p1", "p2", "p4"), cluster.memberIds)
        assertEquals("cluster:p0", cluster.key)
        assertEquals(22.8, cluster.bounds.south, 1e-12)
        assertEquals(22.8, cluster.bounds.north, 1e-12)
    }

    @Test
    fun clusterCarriesDominantAccentCentroidAndBounds() {
        val markers = listOf(
            MapMarker("a", 22.8000, 86.2000, "c", CYAN, SLATE),
            MapMarker("b", 22.8002, 86.2002, "c", AMBER, SLATE),
            MapMarker("c", 22.8004, 86.2004, "c", AMBER, SLATE),
        )
        val cluster = assertIs<ClusterItem.Cluster>(clusterer.cluster(markers, 13f).single())
        assertEquals(3, cluster.count)
        assertEquals(AMBER, cluster.dominantAccentArgb)
        assertEquals(22.8002, cluster.lat, 1e-6)
        assertEquals(86.2002, cluster.lng, 1e-6)
        assertEquals(22.8000, cluster.bounds.south, 1e-12)
        assertEquals(86.2004, cluster.bounds.east, 1e-12)
    }

    @Test
    fun clusters500PinsInUnderOneMillisecond() {
        val many = randomPins(500, seed = 3)
        // Long warm-up so the JVM JIT has compiled the hot loops before timing (~300 us warm).
        repeat(2_000) { clusterer.cluster(many, 10.5f + (it % 15) * 0.5f) }
        val samples = ArrayList<Duration>()
        repeat(51) {
            val mark = TimeSource.Monotonic.markNow()
            clusterer.cluster(many, 13f)
            samples.add(mark.elapsedNow())
        }
        val median = samples.sorted()[samples.size / 2]
        println("GridClusterer: 500 pins, median ${median.inWholeMicroseconds} us")
        assertTrue(median < 1.milliseconds, "median $median")
    }
}
