package tech.jamshedpur.app.ui.shell

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextFieldColors
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceObsidian
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.TimestampMono
import tech.jamshedpur.app.ui.theme.Xl
import tech.jamshedpur.app.ui.theme.Xs

enum class CommunitySheetMode { Join, Create }

/** Category values stored in `communities.category`, matching the seeded Jamshedpur communities. */
internal val CommunityCategories = listOf("Tech", "Colleges", "City")

/** Seeded invite codes offered as one-tap suggestions. */
private val SuggestedInviteCodes = listOf("JSRTECH", "NITJSR", "STEELCITY")

private const val CommunityNameMinLength = 3

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CreateOrJoinCommunitySheet(
    onDismiss: () -> Unit,
    onCreate: (CreateCommunityDraft) -> Unit,
    onJoin: (inviteCode: String) -> Unit,
    initialMode: CommunitySheetMode = CommunitySheetMode.Join,
    initialInviteCode: String = "",
) {
    val sheetState = rememberExpandedOnlySheetState()
    val scope = rememberCoroutineScope()
    // Guards against a second submit while the sheet animates out.
    var submitted by remember { mutableStateOf(false) }
    val hideThen: (() -> Unit) -> Unit = { action ->
        submitted = true
        scope.launch { sheetState.hide() }.invokeOnCompletion {
            action()
            onDismiss()
        }
    }

    var mode by rememberSaveable { mutableStateOf(initialMode) }
    var inviteCode by rememberSaveable { mutableStateOf(normalizeInviteCode(initialInviteCode)) }
    var name by rememberSaveable { mutableStateOf("") }
    var description by rememberSaveable { mutableStateOf("") }
    var category by rememberSaveable { mutableStateOf(CommunityCategories.first()) }
    var isPublic by rememberSaveable { mutableStateOf(true) }

    val slug = slugify(name)
    val canJoin = !submitted && inviteCode.length >= InviteCodeMinLength
    val canCreate = !submitted && name.trim().length >= CommunityNameMinLength && slug.isNotEmpty()
    val submitJoin = { if (canJoin) hideThen { onJoin(inviteCode) } }
    val submitCreate = {
        if (canCreate) {
            val draft = CreateCommunityDraft(
                name = name.trim(),
                slug = slug,
                description = description.trim(),
                category = category,
                isPublic = isPublic,
            )
            hideThen { onCreate(draft) }
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = SurfaceSlate,
        contentColor = TextPrimary,
        tonalElevation = 0.dp,
        scrimColor = CanvasBlack.copy(alpha = 0.6f),
        dragHandle = { BottomSheetDefaults.DragHandle(color = HairlineBorder) },
    ) {
        Column(
            Modifier
                .fillMaxWidth()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(start = Lg, end = Lg, bottom = Xl),
            verticalArrangement = Arrangement.spacedBy(Lg),
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(Xs)) {
                Text(
                    text = "Add a community",
                    style = ScreenTitle,
                    color = TextPrimary,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = "Join one with an invite code or start your own corner of Jamshedpur.",
                    style = MessageBody,
                    color = TextSecondary,
                )
            }

            Row(
                Modifier
                    .fillMaxWidth()
                    .background(SurfaceObsidian, PillShape)
                    .border(1.dp, HairlineBorder, PillShape)
                    .padding(Xs)
                    .selectableGroup(),
                horizontalArrangement = Arrangement.spacedBy(Xs),
            ) {
                SegmentOption(
                    label = "Join",
                    selected = mode == CommunitySheetMode.Join,
                    onClick = { mode = CommunitySheetMode.Join },
                    modifier = Modifier.weight(1f),
                )
                SegmentOption(
                    label = "Create",
                    selected = mode == CommunitySheetMode.Create,
                    onClick = { mode = CommunitySheetMode.Create },
                    modifier = Modifier.weight(1f),
                )
            }

            when (mode) {
                CommunitySheetMode.Join -> JoinForm(
                    inviteCode = inviteCode,
                    onInviteCodeChange = { inviteCode = normalizeInviteCode(it) },
                    canJoin = canJoin,
                    onSubmit = submitJoin,
                )
                CommunitySheetMode.Create -> CreateForm(
                    name = name,
                    onNameChange = { name = it.take(CommunityNameMaxLength) },
                    slug = slug,
                    description = description,
                    onDescriptionChange = { description = it.take(CommunityDescriptionMaxLength) },
                    category = category,
                    onCategoryChange = { category = it },
                    isPublic = isPublic,
                    onPublicChange = { isPublic = it },
                    canCreate = canCreate,
                    onSubmit = submitCreate,
                )
            }
        }
    }
}

@Composable
private fun JoinForm(
    inviteCode: String,
    onInviteCodeChange: (String) -> Unit,
    canJoin: Boolean,
    onSubmit: () -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(Md)) {
        OutlinedTextField(
            value = inviteCode,
            onValueChange = onInviteCodeChange,
            modifier = Modifier.fillMaxWidth(),
            label = { Text("Invite code", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            placeholder = { Text("JSRTECH", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            supportingText = {
                Text(
                    "Paste a code or an invite link.",
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            },
            singleLine = true,
            textStyle = MessageBody.copy(fontFamily = TimestampMono.fontFamily),
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.Characters,
                autoCorrectEnabled = false,
                imeAction = ImeAction.Go,
            ),
            keyboardActions = KeyboardActions(onGo = { onSubmit() }),
            colors = oledTextFieldColors(),
        )
        Text(
            text = "POPULAR IN JAMSHEDPUR",
            style = BadgeLabel,
            color = TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Row(
            Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .selectableGroup(),
            horizontalArrangement = Arrangement.spacedBy(Sm),
        ) {
            SuggestedInviteCodes.forEach { code ->
                SegmentOption(
                    label = code,
                    selected = inviteCode == code,
                    onClick = { onInviteCodeChange(code) },
                    modifier = Modifier.border(1.dp, HairlineBorder, PillShape),
                    role = Role.RadioButton,
                )
            }
        }
        OledPrimaryButton(
            label = "Join community",
            onClick = onSubmit,
            modifier = Modifier.fillMaxWidth(),
            enabled = canJoin,
        )
    }
}

@Composable
private fun CreateForm(
    name: String,
    onNameChange: (String) -> Unit,
    slug: String,
    description: String,
    onDescriptionChange: (String) -> Unit,
    category: String,
    onCategoryChange: (String) -> Unit,
    isPublic: Boolean,
    onPublicChange: (Boolean) -> Unit,
    canCreate: Boolean,
    onSubmit: () -> Unit,
) {
    Column(verticalArrangement = Arrangement.spacedBy(Md)) {
        OutlinedTextField(
            value = name,
            onValueChange = onNameChange,
            modifier = Modifier.fillMaxWidth(),
            label = { Text("Community name", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            placeholder = { Text("Sakchi Startup Circle", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            supportingText = {
                Text(
                    text = if (slug.isEmpty()) {
                        "${name.length}/$CommunityNameMaxLength"
                    } else {
                        "/$slug · ${name.length}/$CommunityNameMaxLength"
                    },
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            },
            singleLine = true,
            textStyle = MessageBody,
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.Words,
                imeAction = ImeAction.Next,
            ),
            colors = oledTextFieldColors(),
        )
        OutlinedTextField(
            value = description,
            onValueChange = onDescriptionChange,
            modifier = Modifier.fillMaxWidth(),
            label = { Text("Description (optional)", maxLines = 1, overflow = TextOverflow.Ellipsis) },
            supportingText = {
                Text(
                    "${description.length}/$CommunityDescriptionMaxLength",
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            },
            minLines = 2,
            maxLines = 4,
            textStyle = MessageBody,
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.Sentences,
                imeAction = ImeAction.Done,
            ),
            colors = oledTextFieldColors(),
        )
        Text(
            text = "CATEGORY",
            style = BadgeLabel,
            color = TextSecondary,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        Row(
            Modifier.fillMaxWidth().selectableGroup(),
            horizontalArrangement = Arrangement.spacedBy(Sm),
        ) {
            CommunityCategories.forEach { option ->
                SegmentOption(
                    label = option,
                    selected = option == category,
                    onClick = { onCategoryChange(option) },
                    modifier = Modifier
                        .weight(1f)
                        .border(1.dp, HairlineBorder, PillShape),
                    role = Role.RadioButton,
                )
            }
        }
        Row(
            Modifier
                .fillMaxWidth()
                .heightIn(min = MinTouchTarget)
                .toggleable(value = isPublic, role = Role.Switch, onValueChange = onPublicChange),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(Md),
        ) {
            Column(Modifier.weight(1f)) {
                Text(
                    text = "Public community",
                    style = MessageAuthor,
                    color = TextPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                Text(
                    text = "Listed in Discover for everyone in the city.",
                    style = BadgeLabel,
                    color = TextSecondary,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Switch(
                checked = isPublic,
                onCheckedChange = null,
                colors = SwitchDefaults.colors(
                    checkedThumbColor = CanvasBlack,
                    checkedTrackColor = MoltenAmber,
                    checkedBorderColor = MoltenAmber,
                    uncheckedThumbColor = TextSecondary,
                    uncheckedTrackColor = SurfaceHover,
                    uncheckedBorderColor = HairlineBorder,
                ),
            )
        }
        OledPrimaryButton(
            label = "Create community",
            onClick = onSubmit,
            modifier = Modifier.fillMaxWidth(),
            enabled = canCreate,
        )
    }
}

@Composable
internal fun oledTextFieldColors(): TextFieldColors = OutlinedTextFieldDefaults.colors(
    focusedTextColor = TextPrimary,
    unfocusedTextColor = TextPrimary,
    focusedContainerColor = SurfaceObsidian,
    unfocusedContainerColor = SurfaceObsidian,
    cursorColor = MoltenAmber,
    focusedBorderColor = MoltenAmber,
    unfocusedBorderColor = HairlineBorder,
    focusedLabelColor = MoltenAmber,
    unfocusedLabelColor = TextSecondary,
    focusedPlaceholderColor = TextMuted,
    unfocusedPlaceholderColor = TextMuted,
    focusedSupportingTextColor = TextSecondary,
    unfocusedSupportingTextColor = TextSecondary,
)
