package tech.jamshedpur.app.ui.radar

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.shell.rememberExpandedOnlySheetState
import tech.jamshedpur.app.ui.shell.takeCodePoints
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.JsrTextField
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xs

private const val HourMs = 3_600_000L
private const val DefaultEventHours = 3

/** Form categories in display order. Tolls/Infra stays visible but disabled for non-moderators. */
private val FormCategories = listOf(
    RadarCategory.Events,
    RadarCategory.Traffic,
    RadarCategory.Utilities,
    RadarCategory.Tolls,
)

private fun String.codePointLength(): Int {
    var count = 0
    var i = 0
    while (i < length) {
        i += if (this[i].isHighSurrogate() && getOrNull(i + 1)?.isLowSurrogate() == true) 2 else 1
        count++
    }
    return count
}

/**
 * New-pin form for the point at [lat], [lng]. "Drop pin" lives in a bottom bar outside the
 * scrolling body, padded for the IME and navigation bar, so it stays visible above the keyboard
 * on a 360dp phone at 1.3x font scale while the fields scroll.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun DropPinSheet(
    lat: Double,
    lng: Double,
    nowMs: Long,
    onDismissRequest: () -> Unit,
    onAdjustLocation: () -> Unit,
    onSubmit: (RadarPinDraft) -> Unit,
    canPostInfra: Boolean = false,
    channels: List<RadarChannelOption> = emptyList(),
) {
    val sheetState = rememberExpandedOnlySheetState()
    val scope = rememberCoroutineScope()
    var submitted by remember { mutableStateOf(false) }

    var categoryName by rememberSaveable { mutableStateOf(RadarCategory.Traffic.name) }
    var title by rememberSaveable { mutableStateOf("") }
    var description by rememberSaveable { mutableStateOf("") }
    var eventHours by rememberSaveable { mutableStateOf(DefaultEventHours) }
    var utilityHours by rememberSaveable { mutableStateOf(UtilityDurationsH.first()) }
    var linkedChannelId by rememberSaveable { mutableStateOf<Long?>(null) }

    val category = RadarCategory.valueOf(categoryName)
    val linked = channels.firstOrNull { it.channelId == linkedChannelId }
    val endsAtMs = when (category) {
        RadarCategory.Events -> nowMs + eventHours * HourMs
        // 6 h is the server default; sending 0 avoids a request landing a few ms short of it.
        RadarCategory.Utilities -> if (utilityHours == UtilityDurationsH.first()) 0L else nowMs + utilityHours * HourMs
        RadarCategory.Traffic, RadarCategory.Tolls -> 0L
    }
    val categoryAllowed = category != RadarCategory.Tolls || canPostInfra
    val canSubmit = !submitted && title.isNotBlank() && categoryAllowed
    val submit = {
        if (canSubmit) {
            submitted = true
            val draft = RadarPinDraft(
                category = category,
                title = title.trim(),
                description = description.trim(),
                lat = lat,
                lng = lng,
                linkedChannel = linked,
                endsAtMs = endsAtMs,
            )
            scope.launch { sheetState.hide() }.invokeOnCompletion { onSubmit(draft) }
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismissRequest,
        sheetState = sheetState,
        containerColor = SurfaceSlate,
        contentColor = TextPrimary,
        tonalElevation = 0.dp,
        scrimColor = CanvasBlack.copy(alpha = 0.6f),
        dragHandle = { BottomSheetDefaults.DragHandle(color = HairlineBorder) },
    ) {
        Column(Modifier.fillMaxWidth()) {
            Column(
                Modifier
                    .weight(1f, fill = false)
                    .verticalScroll(rememberScrollState())
                    .padding(start = Lg, end = Lg, bottom = Xl),
                verticalArrangement = Arrangement.spacedBy(Lg),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        "Drop a pin",
                        Modifier.weight(1f).semantics { heading() },
                        style = ScreenTitle,
                        color = TextPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    OledIconButton(JsrIcons.Close, "Close", onDismissRequest, tint = TextSecondary)
                }

                LocationRow(lat, lng, onAdjustLocation)

                Section("Category") {
                    FlowRow(
                        Modifier.fillMaxWidth().selectableGroup(),
                        horizontalArrangement = Arrangement.spacedBy(Sm),
                        verticalArrangement = Arrangement.spacedBy(Xs),
                    ) {
                        FormCategories.forEach { option ->
                            val enabled = option != RadarCategory.Tolls || canPostInfra
                            OptionChip(
                                label = option.label,
                                selected = category == option,
                                enabled = enabled,
                                dot = option.accent,
                                disabledNote = "Moderators only",
                            ) { categoryName = option.name }
                        }
                    }
                    if (!canPostInfra) {
                        Text(
                            "Toll and infrastructure landmarks are added by moderators.",
                            style = SupportingText,
                            color = TextSecondary,
                        )
                    }
                }

                JsrTextField(
                    value = title,
                    onValueChange = { title = it.replace('\n', ' ').takeCodePoints(PinTitleMaxLength) },
                    label = "Title",
                    placeholder = "What's happening here?",
                    counterText = "${title.codePointLength()} / $PinTitleMaxLength",
                    keyboardOptions = KeyboardOptions(
                        capitalization = KeyboardCapitalization.Sentences,
                        imeAction = ImeAction.Next,
                    ),
                )
                JsrTextField(
                    value = description,
                    onValueChange = { description = it.takeCodePoints(PinDescriptionMaxLength) },
                    label = "Details (optional)",
                    placeholder = "Lane, landmark, detour…",
                    counterText = "${description.codePointLength()} / $PinDescriptionMaxLength",
                    singleLine = false,
                    maxLines = 4,
                    keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.Sentences),
                )

                if (channels.isNotEmpty()) {
                    Section("Link a public channel (optional)") {
                        FlowRow(
                            Modifier.fillMaxWidth().selectableGroup(),
                            horizontalArrangement = Arrangement.spacedBy(Sm),
                            verticalArrangement = Arrangement.spacedBy(Xs),
                        ) {
                            OptionChip("None", selected = linked == null) { linkedChannelId = null }
                            channels.forEach { option ->
                                OptionChip("#${option.channelName}", selected = linked == option) {
                                    linkedChannelId = option.channelId
                                }
                            }
                        }
                    }
                }

                when (category) {
                    RadarCategory.Events -> Section("Event ends in") {
                        DurationChips(EventDurationsH, eventHours) { eventHours = it }
                    }
                    RadarCategory.Utilities -> Section("Alert lasts") {
                        DurationChips(UtilityDurationsH, utilityHours) { utilityHours = it }
                    }
                    RadarCategory.Traffic, RadarCategory.Tolls -> Unit
                }

                Row(
                    Modifier.fillMaxWidth().background(SurfaceObsidian, PillShape).padding(horizontal = Md, vertical = Sm),
                    horizontalArrangement = Arrangement.spacedBy(Sm),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(JsrIcons.Clock, contentDescription = null, modifier = Modifier.size(18.dp), tint = category.accent)
                    Text(ttlPreview(category, endsAtMs, nowMs), style = TimestampMono, color = TextSecondary)
                }
            }

            // Outside the scroll: always visible, riding on top of the IME.
            Box(
                Modifier
                    .fillMaxWidth()
                    .background(SurfaceSlate)
                    .drawBehind { drawRect(HairlineBorder, size = size.copy(height = 1.dp.toPx())) }
                    .imePadding()
                    .navigationBarsPadding()
                    .padding(horizontal = Lg, vertical = Md),
            ) {
                OledPrimaryButton("Drop pin", submit, Modifier.fillMaxWidth(), enabled = canSubmit)
            }
        }
    }
}

@Composable
private fun Section(title: String, content: @Composable () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(Sm)) {
        Text(title, style = MessageAuthor, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
        content()
    }
}

@Composable
private fun LocationRow(lat: Double, lng: Double, onAdjust: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().background(SurfaceObsidian, PillShape).padding(start = Md),
        horizontalArrangement = Arrangement.spacedBy(Sm),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(JsrIcons.MapPin, contentDescription = null, modifier = Modifier.size(18.dp), tint = MoltenAmber)
        Text(
            formatCoordinates(lat, lng),
            Modifier.weight(1f),
            style = TimestampMono,
            color = TextPrimary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Text(
            "Adjust",
            Modifier
                .heightIn(min = MinTouchTarget)
                .clip(PillShape)
                .clickable(onClickLabel = "Adjust pin location", role = Role.Button, onClick = onAdjust)
                .padding(horizontal = Md, vertical = 14.dp),
            style = MessageAuthor,
            color = MoltenAmber,
            maxLines = 1,
        )
    }
}

@Composable
private fun DurationChips(hours: List<Int>, selected: Int, onSelect: (Int) -> Unit) {
    FlowRow(
        Modifier.fillMaxWidth().selectableGroup(),
        horizontalArrangement = Arrangement.spacedBy(Sm),
        verticalArrangement = Arrangement.spacedBy(Xs),
    ) {
        hours.forEach { h -> OptionChip("$h h", selected = h == selected) { onSelect(h) } }
    }
}

/** 48dp selectable pill; selected options get an amber outline on SurfaceHover. */
@Composable
private fun OptionChip(
    label: String,
    selected: Boolean,
    enabled: Boolean = true,
    dot: Color? = null,
    disabledNote: String? = null,
    onClick: () -> Unit,
) {
    Row(
        Modifier
            .heightIn(min = MinTouchTarget)
            .clip(PillShape)
            .background(if (selected) SurfaceHover else SurfaceObsidian)
            .border(1.dp, if (selected) MoltenAmber else HairlineBorder, PillShape)
            .selectable(selected = selected, enabled = enabled, role = Role.RadioButton, onClick = onClick)
            .semantics { if (!enabled && disabledNote != null) stateDescription = disabledNote }
            .graphicsLayer { alpha = if (enabled) 1f else 0.45f }
            .padding(horizontal = Md),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (dot != null) Box(Modifier.size(8.dp).background(dot, CircleShape))
        Text(
            label,
            style = MessageBody,
            color = if (selected) TextPrimary else TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}
