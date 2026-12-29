package tech.jamshedpur.app.ui.discover

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import jsr.v1.Community
import jsr.v1.JoinCommunityRequest
import tech.jamshedpur.app.ui.shell.initialsOf
import tech.jamshedpur.app.ui.theme.ButtonShape
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.HairlineBorder
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.JsrTextField
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MessageAuthor
import tech.jamshedpur.app.ui.theme.MessageBody
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.OledSecondaryButton
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SubtitleText
import tech.jamshedpur.app.ui.theme.SupportingText
import tech.jamshedpur.app.ui.theme.SurfaceHover
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextMuted
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xs

private val categories = listOf("All", "City", "Colleges", "Tech", "Jobs")

private val RowAvatarSize = 40.dp
private val ChipHeight = 32.dp

// Directory dividers start under the text column: 16dp margin + 40dp avatar + 12dp gap.
private val DividerInset = 68.dp

@Composable
fun DiscoverCommunitiesScreen(
    communities: List<Community>,
    joinedIds: Set<Long>,
    onJoin: (JoinCommunityRequest) -> Unit,
    modifier: Modifier = Modifier,
) {
    var search by rememberSaveable { mutableStateOf("") }
    var category by rememberSaveable { mutableStateOf("All") }
    var showInvite by rememberSaveable { mutableStateOf(false) }
    val results = remember(communities, search, category) {
        val query = search.trim()
        communities.filter {
            it.is_public && (category == "All" || category.equals(it.category, ignoreCase = true)) &&
                (it.name.contains(query, ignoreCase = true) || it.description.contains(query, ignoreCase = true))
        }
    }

    LazyColumn(
        modifier.fillMaxSize().background(CanvasBlack).imePadding(),
        contentPadding = PaddingValues(bottom = Lg),
    ) {
        item("header", "header") {
            // End padding keeps the title clear of a host-provided close button on the same line.
            Text(
                "Discover",
                Modifier.fillMaxWidth().heightIn(min = MinTouchTarget)
                    .padding(start = Lg, end = MinTouchTarget + Sm)
                    .wrapContentHeight(Alignment.CenterVertically)
                    .semantics { heading() },
                style = ScreenTitle, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
        item("search", "search") {
            JsrTextField(
                value = search,
                onValueChange = { search = it },
                modifier = Modifier.padding(horizontal = Lg, vertical = Sm),
                placeholder = "Search Jamshedpur communities",
                leadingIcon = JsrIcons.Search,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
            )
        }
        item("categories", "categories") {
            Row(
                Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = Lg - Xs),
            ) {
                categories.forEach { label ->
                    CategoryChip(label, selected = category == label) { category = label }
                }
            }
        }
        item("invite", "invite") {
            Row(
                Modifier.fillMaxWidth().padding(top = Sm)
                    .clickable(role = Role.Button) { showInvite = true }
                    .heightIn(min = 52.dp).padding(horizontal = Lg),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(Md),
            ) {
                Text(
                    "Join with an invite code", Modifier.weight(1f),
                    style = MessageBody, color = TextPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
                Icon(JsrIcons.ChevronRight, null, Modifier.size(20.dp), tint = TextMuted)
            }
            HorizontalDivider(thickness = 1.dp, color = HairlineBorder)
        }
        if (results.isEmpty()) {
            item("empty", "empty") {
                Text(
                    "No communities found", Modifier.padding(Lg),
                    style = SupportingText, color = TextSecondary,
                )
            }
        }
        items(results, key = { it.id }, contentType = { "community" }) { community ->
            CommunityRow(community, community.id in joinedIds) {
                onJoin(JoinCommunityRequest(community_id = community.id))
            }
            HorizontalDivider(Modifier.padding(start = DividerInset), thickness = 1.dp, color = HairlineBorder)
        }
    }
    if (showInvite) {
        var code by rememberSaveable { mutableStateOf("") }
        val submit = {
            if (code.isNotBlank()) {
                showInvite = false
                onJoin(JoinCommunityRequest(invite_code = code.trim()))
            }
        }
        AlertDialog(
            onDismissRequest = { showInvite = false },
            containerColor = SurfaceSlate,
            titleContentColor = TextPrimary,
            title = { Text("Join with an invite code", maxLines = 2, overflow = TextOverflow.Ellipsis) },
            text = {
                JsrTextField(
                    value = code,
                    onValueChange = { code = it },
                    label = "Invite code",
                    placeholder = "e.g. STEEL42",
                    containerColor = SurfaceHover,
                    keyboardOptions = KeyboardOptions(
                        capitalization = KeyboardCapitalization.Characters,
                        autoCorrectEnabled = false,
                        imeAction = ImeAction.Go,
                    ),
                    keyboardActions = KeyboardActions(onGo = { submit() }),
                )
            },
            confirmButton = { OledPrimaryButton("Join", submit, enabled = code.isNotBlank()) },
            dismissButton = {
                TextButton({ showInvite = false }, Modifier.heightIn(min = MinTouchTarget)) {
                    Text("Cancel", color = TextSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            },
        )
    }
}

/** 32dp visual chip centred in a 48dp touch target. Selection is a neutral fill, never an accent. */
@Composable
private fun CategoryChip(label: String, selected: Boolean, onClick: () -> Unit) {
    Box(
        Modifier.heightIn(min = MinTouchTarget)
            .selectable(selected = selected, role = Role.Tab, onClick = onClick)
            .padding(horizontal = Xs),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier.heightIn(min = ChipHeight).clip(ButtonShape)
                .background(if (selected) SurfaceHover else CanvasBlack)
                .padding(horizontal = Md),
            contentAlignment = Alignment.Center,
        ) {
            Text(
                label,
                style = SubtitleText.copy(fontWeight = if (selected) FontWeight.Medium else FontWeight.Normal),
                color = if (selected) TextPrimary else TextSecondary,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
        }
    }
}

@Composable
private fun CommunityRow(community: Community, joined: Boolean, onJoin: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = Lg, vertical = Md),
        horizontalArrangement = Arrangement.spacedBy(Md),
    ) {
        OledAvatar(
            initialsOf(community.name),
            size = RowAvatarSize,
            seedKey = community.slug.ifBlank { community.id.toString() },
        )
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                community.name, style = MessageAuthor, color = TextPrimary,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            Text(
                "${community.category.ifBlank { "General" }} · ${memberCountLabel(community.member_count)}",
                style = SupportingText, color = TextSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis,
            )
            if (community.description.isNotBlank()) {
                Text(
                    community.description, Modifier.padding(top = 2.dp),
                    style = SupportingText, color = TextSecondary, maxLines = 2, overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (joined) {
            Text("Joined ✓", Modifier.padding(top = 2.dp), style = SupportingText, color = TextMuted, maxLines = 1)
        } else {
            // Keeps the shared 50dp button height so the target never drops below 48dp.
            OledSecondaryButton("Join", onJoin)
        }
    }
}

private fun memberCountLabel(count: Int): String = when {
    count == 1 -> "1 member"
    count < 1_000 -> "$count members"
    else -> {
        val tenths = count / 100
        val whole = tenths / 10
        val fraction = tenths % 10
        (if (fraction == 0 || whole >= 100) "${whole}k" else "$whole.${fraction}k") + " members"
    }
}
