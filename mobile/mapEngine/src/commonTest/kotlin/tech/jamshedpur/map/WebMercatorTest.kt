package tech.jamshedpur.map

import kotlin.math.abs
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.LatLng
import tech.jamshedpur.map.geo.MercatorRect
import tech.jamshedpur.map.geo.TileId
import tech.jamshedpur.map.geo.TileRange
import tech.jamshedpur.map.geo.WebMercator
import tech.jamshedpur.map.tiles.SchematicGeometry
import tech.jamshedpur.map.tiles.decodePolyline

class WebMercatorTest {
    @Test
    fun jamshedpurTileCountsPerZoom() {
        val expected = mapOf(
            10 to 4,
            11 to 9,
            12 to 20,
            13 to 64,
            14 to 240,
            15 to 868,
            16 to 3_294,
            17 to 12_947,
        )
        for ((z, count) in expected) {
            assertEquals(count, TileRange.covering(JamshedpurBounds.Bounds, z).count, "tile count at z$z")
        }
        val cumulative = (11..17).sumOf { TileRange.covering(JamshedpurBounds.Bounds, it).count }
        assertEquals(17_442, cumulative, "z11..z17 tiles to render")
    }

    @Test
    fun jamshedpurTileIndices() {
        assertEquals(TileRange(z = 12, minX = 3027, minY = 1779, maxX = 3030, maxY = 1783), TileRange.covering(JamshedpurBounds.Bounds, 12))
        // 86.38 E falls at x = 48492.999 on z16: one floating-point slip would add a column.
        assertEquals(TileRange(z = 16, minX = 48432, minY = 28479, maxX = 48492, maxY = 28532), TileRange.covering(JamshedpurBounds.Bounds, 16))
        assertEquals(TileRange(z = 17, minX = 96865, minY = 56959, maxX = 96985, maxY = 57065), TileRange.covering(JamshedpurBounds.Bounds, 17))
        val center = JamshedpurBounds.DefaultCenter
        assertEquals(3028, WebMercator.tileX(center.lng, 12))
        assertEquals(1781, WebMercator.tileY(center.lat, 12))
        assertEquals(24230, WebMercator.tileX(center.lng, 15))
        assertEquals(14251, WebMercator.tileY(center.lat, 15))
    }

    @Test
    fun boundsProjectToKnownMercatorValues() {
        val rect = JamshedpurBounds.MercatorBounds
        assertEquals(0.7390277777777778, rect.left, 1e-12)
        assertEquals(0.4345640483660128, rect.top, 1e-12)
        assertEquals(0.4353775296668826, rect.bottom, 1e-12)
        assertEquals(0.5, WebMercator.latToY(0.0), 1e-15)
        assertEquals(0.5, WebMercator.lngToX(0.0), 1e-15)
    }

    @Test
    fun latLngMercatorRoundTripIsExactWithinMicrodegrees() {
        var worst = 0.0
        val steps = 60
        for (i in 0..steps) {
            for (j in 0..steps) {
                val lat = JamshedpurBounds.SOUTH + (JamshedpurBounds.NORTH - JamshedpurBounds.SOUTH) * i / steps
                val lng = JamshedpurBounds.WEST + (JamshedpurBounds.EAST - JamshedpurBounds.WEST) * j / steps
                val back = WebMercator.unproject(WebMercator.project(LatLng(lat, lng)))
                worst = maxOf(worst, abs(back.lat - lat), abs(back.lng - lng))
            }
        }
        assertTrue(worst < 1e-6, "worst round-trip error $worst deg")
        for (lat in doubleArrayOf(-85.0, -45.5, 0.0, 22.8046, 60.0, 85.0)) {
            assertEquals(lat, WebMercator.yToLat(WebMercator.latToY(lat)), 1e-9)
        }
    }

    @Test
    fun tileIdHierarchyAndArea() {
        val tile = TileId(16, 48461, 28500)
        assertEquals(TileId(15, 24230, 14250), tile.parent)
        assertEquals(TileId(12, 3028, 1781), tile.ancestor(4))
        assertNull(TileId(0, 0, 0).parent)
        val rect = TileId(1, 1, 0).mercatorRect
        assertEquals(MercatorRect(0.5, 0.0, 1.0, 0.5), rect)
        val range = TileRange.covering(JamshedpurBounds.Bounds, 13)
        assertTrue(TileId(13, 6054, 3559) in range)
        assertTrue(TileId(13, 6053, 3559) !in range)
        assertEquals(range.count, range.toList().size)
    }

    @Test
    fun rangeEdgeOnTileBoundaryIsExclusive() {
        // Exactly two tiles wide at z1: right edge 1.0 must not add a third column.
        val range = TileRange.covering(MercatorRect(0.0, 0.0, 1.0, 0.5), 1)
        assertEquals(TileRange(1, 0, 0, 1, 0), range)
        assertTrue(TileRange.covering(MercatorRect(0.2, 0.2, 0.2, 0.3), 3).isEmpty)
    }

    @Test
    fun decodesGoogleEncodedPolyline() {
        // Reference example from the polyline algorithm documentation.
        val points = decodePolyline("_p~iF~ps|U_ulLnnqC_mqNvxq`@")
        val expected = doubleArrayOf(38.5, -120.2, 40.7, -120.95, 43.252, -126.453)
        assertEquals(expected.size, points.size)
        for (i in expected.indices) assertEquals(expected[i], points[i], 1e-9)
    }

    @Test
    fun offlineSchematicLiesInsideTheServiceArea() {
        val margin = 0.0005
        val area = JamshedpurBounds.MercatorBounds
        var features = 0
        for ((_, list) in SchematicGeometry.byKind) {
            for (feature in list) {
                features++
                val b = feature.bounds
                assertTrue(b.left >= area.left - margin && b.right <= area.right + margin, "x out of area")
                assertTrue(b.top >= area.top - margin && b.bottom <= area.bottom + margin, "y out of area")
            }
        }
        assertTrue(features > 50, "expected the full schematic, got $features features")
    }
}
