package tech.jamshedpur.map.render

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.RememberObserver
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import coil3.compose.LocalPlatformContext
import kotlinx.coroutines.launch
import tech.jamshedpur.map.camera.MapCameraState
import tech.jamshedpur.map.cluster.ClusterItem
import tech.jamshedpur.map.cluster.GridClusterer
import tech.jamshedpur.map.cluster.HitTester
import tech.jamshedpur.map.cluster.MapMarker
import tech.jamshedpur.map.geo.LatLng
import tech.jamshedpur.map.geo.UserLocation
import tech.jamshedpur.map.gesture.detectMapGestures
import tech.jamshedpur.map.tiles.FallbackMapBackdrop
import tech.jamshedpur.map.tiles.OSM_ATTRIBUTION
import tech.jamshedpur.map.tiles.OSM_COPYRIGHT_URL
import tech.jamshedpur.map.tiles.TileSession
import tech.jamshedpur.map.tiles.TileSessionContext
import tech.jamshedpur.map.tiles.TileSource

private val DefaultClusterer = GridClusterer()

/** Padding used when a cluster tap zooms to fit its members. */
private val ClusterFitPadding = 64.dp

/**
 * The Jamshedpur Radar map.
 *
 * Layers, back to front: `#000000`, the offline [FallbackMapBackdrop] schematic, raster tiles from
 * [tileSource] (skipped when null, for tests and offline use), the user location, then markers and
 * clusters. The camera is read only in the draw phase, so gestures redraw at display rate without
 * recomposing. The `© OpenStreetMap contributors` credit is always drawn bottom-end and opens the
 * copyright page.
 *
 * @param markers re-clustered only when the list instance changes; keep it stable across frames.
 * @param onMarkerTap tap on a single pin, with the tap position in px.
 * @param onClusterTap tap on a cluster. When null the camera zooms to fit the cluster's members.
 * @param onMapTap tap on empty map (after the double-tap timeout).
 * @param onMapLongPress long press anywhere on the map.
 * @param overlayContent drawn above the map and below the attribution.
 */
@Composable
fun JsrMap(
    cameraState: MapCameraState,
    markers: List<MapMarker>,
    modifier: Modifier = Modifier,
    tileSource: TileSource? = null,
    userLocation: UserLocation? = null,
    onMarkerTap: (MapMarker, Offset) -> Unit = { _, _ -> },
    onClusterTap: ((ClusterItem.Cluster, Offset) -> Unit)? = null,
    onMapTap: (LatLng, Offset) -> Unit = { _, _ -> },
    onMapLongPress: (LatLng, Offset) -> Unit = { _, _ -> },
    clusterer: GridClusterer = DefaultClusterer,
    contentDescription: String = "Map of Jamshedpur",
    overlayContent: @Composable BoxScope.() -> Unit = {},
) {
    val mapDescription = contentDescription
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    val textMeasurer = rememberTextMeasurer()
    val backdrop = remember(textMeasurer) { FallbackMapBackdrop(textMeasurer) }
    val markerPainter = remember(textMeasurer) { MarkerPainter(textMeasurer) }
    val clusterIndex = remember(markers, clusterer, cameraState.minZoom, cameraState.maxZoom) {
        markerPainter.trimCaches()
        clusterer.index(markers, cameraState.minZoom, cameraState.maxZoom)
    }

    val platformContext = LocalPlatformContext.current
    val tileGeneration = remember { mutableIntStateOf(0) }
    val sessionHolder = remember(tileSource, platformContext) {
        TileSessionHolder(
            tileSource?.openSession(
                TileSessionContext(platformContext, scope) { tileGeneration.intValue++ },
            ),
        )
    }

    val currentIndex by rememberUpdatedState(clusterIndex)
    val currentOnMarkerTap by rememberUpdatedState(onMarkerTap)
    val currentOnClusterTap by rememberUpdatedState(onClusterTap)
    val currentOnMapTap by rememberUpdatedState(onMapTap)
    val currentOnMapLongPress by rememberUpdatedState(onMapLongPress)

    SideEffect {
        if (cameraState.density != density.density && cameraState.viewportWidthPx > 0) {
            cameraState.updateViewport(cameraState.viewportWidthPx, cameraState.viewportHeightPx, density.density)
        }
    }

    Box(modifier.clipToBounds().background(SteelCityMapColors.CanvasBlack)) {
        Canvas(
            Modifier
                .matchParentSize()
                .onSizeChanged { cameraState.updateViewport(it.width, it.height, density.density) }
                .pointerInput(cameraState) {
                    detectMapGestures(
                        cameraState = cameraState,
                        animationScope = scope,
                        isImmediateTap = { position ->
                            HitTester.hitTest(currentIndex.itemsAt(cameraState.zoom), cameraState, position) != null
                        },
                        onTap = { position ->
                            when (val hit = HitTester.hitTest(currentIndex.itemsAt(cameraState.zoom), cameraState, position)) {
                                is ClusterItem.Single -> currentOnMarkerTap(hit.marker, position)
                                is ClusterItem.Cluster -> {
                                    val handler = currentOnClusterTap
                                    if (handler != null) {
                                        handler(hit, position)
                                    } else {
                                        val padding = ClusterFitPadding.toPx()
                                        scope.launch { cameraState.animateToBounds(hit.bounds, padding) }
                                    }
                                }
                                null -> currentOnMapTap(cameraState.screenToLatLng(position), position)
                            }
                        },
                        onLongPress = { position ->
                            currentOnMapLongPress(cameraState.screenToLatLng(position), position)
                        },
                    )
                }
                .semantics { this.contentDescription = mapDescription },
        ) {
            // Reading the generation subscribes this draw to tile arrivals.
            tileGeneration.intValue
            val projection = cameraState.projection()
            drawRect(SteelCityMapColors.CanvasBlack)
            backdrop.draw(this, projection)
            val session = sessionHolder.session
            if (tileSource != null && session != null) {
                RasterTileLayer.draw(this, tileSource, session, projection)
            }
            userLocation?.let { markerPainter.drawUserLocation(this, it, projection) }
            markerPainter.drawItems(this, clusterIndex.itemsAt(projection.zoom), projection)
        }

        overlayContent()

        MapAttribution(
            text = tileSource?.attribution ?: OSM_ATTRIBUTION,
            url = tileSource?.attributionUrl ?: OSM_COPYRIGHT_URL,
        )
    }
}

@Composable
private fun BoxScope.MapAttribution(text: String, url: String) {
    val uriHandler = LocalUriHandler.current
    Box(
        modifier = Modifier
            .align(Alignment.BottomEnd)
            .heightIn(min = 48.dp)
            .widthIn(max = 320.dp)
            .clickable(onClickLabel = "Open map data copyright", role = Role.Button) {
                try {
                    uriHandler.openUri(url)
                } catch (_: RuntimeException) {
                    // No browser available; the credit stays visible either way.
                }
            }
            .padding(horizontal = 6.dp, vertical = 4.dp),
        contentAlignment = Alignment.BottomEnd,
    ) {
        BasicText(
            text = text,
            modifier = Modifier
                .background(AttributionScrim, RoundedCornerShape(6.dp))
                .padding(horizontal = 6.dp, vertical = 2.dp),
            style = TextStyle(color = SteelCityMapColors.TextSecondary, fontSize = 10.sp),
            overflow = TextOverflow.Ellipsis,
            maxLines = 2,
        )
    }
}

private val AttributionScrim = Color(0xB3000000)

/** Closes the tile session when the map leaves the composition (or the source changes). */
private class TileSessionHolder(val session: TileSession?) : RememberObserver {
    override fun onRemembered() = Unit
    override fun onForgotten() {
        session?.close()
    }
    override fun onAbandoned() {
        session?.close()
    }
}
