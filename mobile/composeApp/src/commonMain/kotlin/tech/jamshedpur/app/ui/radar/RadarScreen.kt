package tech.jamshedpur.app.ui.radar

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsBottomHeight
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.TextAutoSize
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.max
import kotlin.math.roundToInt
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.shell.ConnectionDot
import tech.jamshedpur.app.ui.shell.defaultConnectionLabel
import tech.jamshedpur.app.ui.shell.formatBadgeCount
import tech.jamshedpur.app.ui.theme.ButtonLabel
import tech.jamshedpur.app.ui.theme.ButtonShape
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.CardShape
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.ElectricCyan
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.OledSecondaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xs
import tech.jamshedpur.map.camera.MapCameraState
import tech.jamshedpur.map.camera.rememberMapCameraState
import tech.jamshedpur.map.cluster.MapMarker
import tech.jamshedpur.map.cluster.MarkerShape
import tech.jamshedpur.map.geo.JamshedpurBounds
import tech.jamshedpur.map.geo.LatLng
import tech.jamshedpur.map.geo.UserLocation
import tech.jamshedpur.map.render.JsrMap
import tech.jamshedpur.map.tiles.TileSource

/** Floating chrome fill: SurfaceSlate at 92% so the map reads through at the edges. */
private val ChromeFill = SurfaceSlate.copy(alpha = 0.92f)
private val ControlsEndPadding = 12.dp
private val ChipInnerHeight = 36.dp

/** A fix closer than this zooms the camera at least to street level. */
private const val LocateZoom = 15f

/** Marker glyph per category; shape doubles the colour cue for colour-blind users. */
private val RadarCategory.markerShape: MarkerShape
    get() = when (this) {
        RadarCategory.Events -> MarkerShape.DIAMOND
        RadarCategory.Traffic -> MarkerShape.TRIANGLE
        RadarCategory.Tolls -> MarkerShape.SQUARE
        RadarCategory.Utilities -> MarkerShape.CIRCLE
    }

private fun RadarPinUi.toMapMarker(selected: Boolean) = MapMarker(
    id = localId.toString(),
    lat = lat,
    lng = lng,
    category = category.name,
    accentArgb = category.accent.toArgb(),
    fillArgb = category.fill.toArgb(),
    shape = category.markerShape,
    label = if (selected) title else null,
    isSelected = selected,
)

/** Makes floating chrome swallow touches so taps and drags on it never reach the map. */
private fun Modifier.blockMapGestures(): Modifier = pointerInput(Unit) {}

/**
 * Jamshedpur Radar: a full-bleed `#000000` map with floating Stitch Classic OLED chrome.
 *
 * Pass [tileSource] = null (tests, previews, no tile host configured) to draw only the offline
 * schematic backdrop. The map draws the `© OpenStreetMap contributors` credit bottom-end; the
 * zoom/location controls sit vertically centred and the placement bar sits below the map, so
 * neither ever covers it.
 */
@Composable
fun RadarScreen(
    state: RadarUiState,
    actions: RadarActions,
    modifier: Modifier = Modifier,
    tileSource: TileSource? = null,
) {
    val camera = rememberMapCameraState()
    val scope = rememberCoroutineScope()
    var placing by rememberSaveable { mutableStateOf(false) }
    var awaitingFixForPin by remember { mutableStateOf(false) }
    var draftLat by rememberSaveable { mutableStateOf<Double?>(null) }
    var draftLng by rememberSaveable { mutableStateOf<Double?>(null) }
    var handledFix by remember { mutableIntStateOf(0) }

    val selectedId = state.selectedPin?.localId
    val markers = remember(state.pins, selectedId) { state.pins.map { it.toMapMarker(it.localId == selectedId) } }
    val userLocation = remember(state.userLocation) {
        state.userLocation?.let { UserLocation(LatLng(it.lat, it.lng), it.accuracyM) }
    }

    fun openDraft(lat: Double, lng: Double) {
        placing = false
        awaitingFixForPin = false
        draftLat = lat
        draftLng = lng
    }

    LaunchedEffect(state.isLocating, state.locationSeq) {
        if (!state.isLocating && state.locationSeq <= handledFix) {
            awaitingFixForPin = false
        }
    }

    LaunchedEffect(state.locationSeq) {
        val fix = state.userLocation
        if (state.locationSeq <= handledFix || fix == null) return@LaunchedEffect
        handledFix = state.locationSeq
        val point = LatLng(fix.lat, fix.lng)
        if (awaitingFixForPin) {
            awaitingFixForPin = false
            // Outside the service area the server rejects the pin; keep the crosshair instead.
            if (point in JamshedpurBounds.Bounds) openDraft(fix.lat, fix.lng)
        }
        camera.animateTo(point, zoom = max(camera.zoom, LocateZoom))
    }

    Box(modifier.fillMaxSize().background(CanvasBlack)) {
        Column(Modifier.fillMaxSize()) {
            JsrMap(
                cameraState = camera,
                markers = markers,
                modifier = Modifier.weight(1f).fillMaxWidth(),
                tileSource = tileSource,
                userLocation = userLocation,
                onMarkerTap = { marker, _ ->
                    if (!placing) marker.id.toLongOrNull()?.let(actions.onSelectPin)
                },
                onMapLongPress = { point, _ ->
                    if (!placing) {
                        placing = true
                        scope.launch { camera.animateTo(point) }
                    }
                },
            ) {
                if (!placing) PinSemanticsLayer(state.pins, camera, state.nowMs, actions.onSelectPin)
                if (placing) PlacementCrosshair()
            }
            if (placing) {
                PlacementBar(
                    isLocating = state.isLocating,
                    onPlaceHere = { camera.center.let { openDraft(it.lat, it.lng) } },
                    onUseMyLocation = actions.onRequestLocation?.let { request ->
                        {
                            awaitingFixForPin = true
                            request()
                        }
                    },
                    onCancel = {
                        placing = false
                        awaitingFixForPin = false
                    },
                )
            } else {
                // Keeps the map credit above the gesture/navigation bar.
                Spacer(Modifier.fillMaxWidth().windowInsetsBottomHeight(WindowInsets.navigationBars))
            }
        }

        RadarTopChrome(
            state = state,
            actions = actions,
            placing = placing,
            onDropPin = {
                actions.onSelectPin(null)
                placing = true
            },
            modifier = Modifier.align(Alignment.TopCenter),
        )

        MapControls(
            isLocating = state.isLocating,
            onZoomIn = { scope.launch { camera.zoomBy(1f) } },
            onZoomOut = { scope.launch { camera.zoomBy(-1f) } },
            onLocate = actions.onRequestLocation,
            modifier = Modifier.align(Alignment.CenterEnd).padding(end = ControlsEndPadding),
        )
    }

    val lat = draftLat
    val lng = draftLng
    if (lat != null && lng != null) {
        DropPinSheet(
            lat = lat,
            lng = lng,
            nowMs = state.nowMs,
            canPostInfra = state.canPostInfra,
            channels = state.linkableChannels,
            onDismissRequest = {
                draftLat = null
                draftLng = null
            },
            onAdjustLocation = {
                draftLat = null
                draftLng = null
                placing = true
                scope.launch { camera.animateTo(LatLng(lat, lng)) }
            },
            onSubmit = { draft ->
                draftLat = null
                draftLng = null
                actions.onDropPin(draft)
            },
        )
    } else if (!placing) {
        state.selectedPin?.let { pin ->
            PinDetailSheet(
                pin = pin,
                nowMs = state.nowMs,
                onDismissRequest = { actions.onSelectPin(null) },
                onVote = { actions.onVote(pin.localId, it) },
                onOpenChannel = {
                    val community = pin.linkedCommunityId
                    val channel = pin.linkedChannelId
                    if (community != null && channel != null) actions.onOpenChannel(community, channel)
                },
                onDiscoverCommunity = { pin.linkedCommunityId?.let(actions.onDiscoverCommunity) },
                onDelete = { actions.onDeletePin(pin.localId) },
                onRetry = { actions.onRetryPin(pin.localId) },
                onReport = { actions.onReportPin(pin) },
            )
        }
    }
}

/**
 * One invisible 48dp node per pin, centred on its marker, so TalkBack can list and open pins.
 * The nodes have no pointer input: a finger tap passes through to the map, which hit-tests the
 * drawn marker. Positions are read in the placement phase, so panning never recomposes them.
 */
@Composable
private fun PinSemanticsLayer(
    pins: List<RadarPinUi>,
    camera: MapCameraState,
    nowMs: Long,
    onSelect: (Long?) -> Unit,
) {
    for (pin in pins) {
        key(pin.localId) {
            val label = pinAccessibilityLabel(pin, nowMs)
            val point = remember(pin.lat, pin.lng) { LatLng(pin.lat, pin.lng) }
            Box(
                Modifier
                    .offset {
                        val half = (MinTouchTarget / 2).roundToPx()
                        val p: Offset = camera.latLngToScreen(point)
                        IntOffset(p.x.roundToInt() - half, p.y.roundToInt() - half)
                    }
                    .size(MinTouchTarget)
                    .semantics {
                        contentDescription = label
                        role = Role.Button
                        onClick(label = "Show pin details") {
                            onSelect(pin.localId)
                            true
                        }
                    },
            )
        }
    }
}

@Composable
private fun RadarTopChrome(
    state: RadarUiState,
    actions: RadarActions,
    placing: Boolean,
    onDropPin: () -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(modifier.fillMaxWidth().statusBarsPadding().padding(top = Sm)) {
        Row(
            Modifier
                .padding(horizontal = Sm)
                .fillMaxWidth()
                .heightIn(min = 56.dp)
                .background(ChromeFill, CardShape)
                .border(1.dp, HairlineBorder, CardShape)
                .blockMapGestures()
                .padding(horizontal = Xs),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            val menu = actions.onMenu
            if (menu != null) {
                OledIconButton(JsrIcons.Menu, "Open channels", menu, tint = TextPrimary)
            } else {
                OledIconButton(JsrIcons.ArrowBack, "Close Jamshedpur Radar", actions.onClose, tint = TextPrimary)
            }
            Row(
                Modifier.weight(1f).padding(horizontal = Xs),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    "Jamshedpur Radar",
                    Modifier.weight(1f, fill = false).semantics { heading() },
                    color = TextPrimary,
                    style = ChannelHeader,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    autoSize = TextAutoSize.StepBased(minFontSize = 13.sp, maxFontSize = 17.sp),
                )
                Spacer(Modifier.width(Sm))
                val status = defaultConnectionLabel(state.connectionStatus)
                ConnectionDot(state.connectionStatus, Modifier.semantics { contentDescription = status })
            }
            DropPinButton(onDropPin, enabled = !placing)
        }
        FilterChips(state, actions.onSelectFilter)
    }
}

@Composable
private fun DropPinButton(onClick: () -> Unit, enabled: Boolean) {
    Box(
        Modifier
            .padding(end = Xs)
            .heightIn(min = MinTouchTarget)
            .clip(ButtonShape)
            .clickable(enabled = enabled, onClickLabel = "Drop a pin", role = Role.Button, onClick = onClick)
            .padding(vertical = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .heightIn(min = ChipInnerHeight)
                .background(if (enabled) MoltenAmber else SurfaceHover, ButtonShape)
                .padding(start = Sm, end = Md),
            horizontalArrangement = Arrangement.spacedBy(Xs),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            val content = if (enabled) CanvasBlack else TextMuted
            Icon(JsrIcons.Plus, contentDescription = null, modifier = Modifier.size(18.dp), tint = content)
            Text("Pin", style = ButtonLabel, color = content, maxLines = 1)
        }
    }
}

@Composable
private fun FilterChips(state: RadarUiState, onSelect: (RadarCategory?) -> Unit) {
    LazyRow(
        Modifier.fillMaxWidth().semantics { contentDescription = "Pin categories" },
        contentPadding = PaddingValues(horizontal = Sm),
        horizontalArrangement = Arrangement.spacedBy(Xs),
    ) {
        item(key = "all", contentType = "chip") {
            FilterChip("All", TextPrimary, state.totalCount, state.filter == null) { onSelect(null) }
        }
        items(RadarCategory.entries, key = { it.name }, contentType = { "chip" }) { category ->
            FilterChip(category.chipLabel, category.accent, state.counts[category] ?: 0, state.filter == category) {
                onSelect(category)
            }
        }
    }
}

@Composable
private fun FilterChip(label: String, dot: Color, count: Int, selected: Boolean, onClick: () -> Unit) {
    Box(
        Modifier
            .heightIn(min = MinTouchTarget)
            .clip(PillShape)
            .selectable(selected = selected, role = Role.Tab, onClick = onClick)
            .padding(vertical = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .heightIn(min = ChipInnerHeight)
                .background(if (selected) SurfaceHover else ChromeFill, PillShape)
                .border(1.dp, if (selected) dot else HairlineBorder, PillShape)
                .padding(horizontal = Md),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(Modifier.size(8.dp).background(dot, CircleShape))
            Text(
                label,
                style = SupportingText.copy(fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal),
                color = if (selected) TextPrimary else TextSecondary,
                maxLines = 1,
            )
            Text(formatBadgeCount(count), style = TimestampMono, color = if (selected) dot else TextMuted, maxLines = 1)
        }
    }
}

@Composable
private fun MapControls(
    isLocating: Boolean,
    onZoomIn: () -> Unit,
    onZoomOut: () -> Unit,
    onLocate: (() -> Unit)?,
    modifier: Modifier = Modifier,
) {
    Column(modifier, verticalArrangement = Arrangement.spacedBy(Sm)) {
        Column(
            Modifier.background(ChromeFill, CardShape).border(1.dp, HairlineBorder, CardShape).blockMapGestures(),
        ) {
            OledIconButton(JsrIcons.Plus, "Zoom in", onZoomIn, tint = TextPrimary)
            Box(Modifier.padding(horizontal = Sm).width(MinTouchTarget - Sm * 2).height(1.dp).background(HairlineBorder))
            OledIconButton(JsrIcons.Minus, "Zoom out", onZoomOut, tint = TextPrimary)
        }
        if (onLocate != null) {
            Box(
                Modifier.background(ChromeFill, CardShape).border(1.dp, HairlineBorder, CardShape).blockMapGestures()
                    .semantics { if (isLocating) stateDescription = "Finding your location" },
                contentAlignment = Alignment.Center,
            ) {
                OledIconButton(JsrIcons.Locate, "My location", onLocate, enabled = !isLocating, tint = ElectricCyan)
                if (isLocating) {
                    CircularProgressIndicator(
                        Modifier.size(32.dp).clearAndSetSemantics {},
                        color = ElectricCyan,
                        strokeWidth = 2.dp,
                        trackColor = Color.Transparent,
                    )
                }
            }
        }
    }
}

@Composable
private fun BoxScope.PlacementCrosshair() {
    Box(
        Modifier.align(Alignment.Center).size(MinTouchTarget).background(CanvasBlack.copy(alpha = 0.45f), CircleShape),
        contentAlignment = Alignment.Center,
    ) {
        Icon(JsrIcons.Crosshair, contentDescription = "Pin location", modifier = Modifier.size(40.dp), tint = MoltenAmber)
    }
}

@Composable
private fun PlacementBar(
    isLocating: Boolean,
    onPlaceHere: () -> Unit,
    onUseMyLocation: (() -> Unit)?,
    onCancel: () -> Unit,
) {
    Column(
        Modifier
            .fillMaxWidth()
            .background(SurfaceSlate)
            .drawBehind { drawRect(HairlineBorder, size = size.copy(height = 1.dp.toPx())) }
            .blockMapGestures()
            .navigationBarsPadding()
            .padding(horizontal = Lg, vertical = Md),
        verticalArrangement = Arrangement.spacedBy(Sm),
    ) {
        Text(
            "Move the map so the crosshair marks the spot",
            style = SupportingText,
            color = TextSecondary,
        )
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(Sm),
            verticalArrangement = Arrangement.spacedBy(Sm),
        ) {
            OledPrimaryButton("Place here", onPlaceHere)
            if (onUseMyLocation != null) {
                OledSecondaryButton(
                    "Use my location",
                    onUseMyLocation,
                    enabled = !isLocating,
                    leading = {
                        Icon(JsrIcons.Locate, contentDescription = null, modifier = Modifier.size(18.dp), tint = ElectricCyan)
                    },
                )
            }
            OledSecondaryButton("Cancel", onCancel)
        }
    }
}
