package tech.jamshedpur.app.ui.discover

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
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
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import jsr.v1.Community
import jsr.v1.JoinCommunityRequest
import tech.jamshedpur.app.ui.theme.BadgeLabel
import tech.jamshedpur.app.ui.theme.ButtonLabel
import tech.jamshedpur.app.ui.theme.CanvasBlack
import tech.jamshedpur.app.ui.theme.CardShape
import tech.jamshedpur.app.ui.theme.ChannelHeader
import tech.jamshedpur.app.ui.theme.JsrIcons
import tech.jamshedpur.app.ui.theme.Lg
import tech.jamshedpur.app.ui.theme.Md
import tech.jamshedpur.app.ui.theme.MinTouchTarget
import tech.jamshedpur.app.ui.theme.MoltenAmber
import tech.jamshedpur.app.ui.theme.MoltenAmberGlow
import tech.jamshedpur.app.ui.theme.OledAvatar
import tech.jamshedpur.app.ui.theme.OledCard
import tech.jamshedpur.app.ui.theme.OledIconButton
import tech.jamshedpur.app.ui.theme.OledPrimaryButton
import tech.jamshedpur.app.ui.theme.PillShape
import tech.jamshedpur.app.ui.theme.ScreenTitle
import tech.jamshedpur.app.ui.theme.Sm
import tech.jamshedpur.app.ui.theme.SurfaceSlate
import tech.jamshedpur.app.ui.theme.TextPrimary
import tech.jamshedpur.app.ui.theme.TextSecondary
import tech.jamshedpur.app.ui.theme.Xs

private val categories = listOf("All", "City", "Colleges", "Tech", "Jobs", "Events")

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
        contentPadding = PaddingValues(Lg),
        verticalArrangement = Arrangement.spacedBy(Md),
    ) {
        item("search", "search") {
            Text("Discover communities", style = ScreenTitle, color = TextPrimary)
            OutlinedTextField(
                value = search,
                onValueChange = { search = it },
                modifier = Modifier.fillMaxWidth().padding(top = Md),
                singleLine = true,
                leadingIcon = { Icon(JsrIcons.Search, null) },
                label = { Text("Search Jamshedpur", maxLines = 1, overflow = TextOverflow.Ellipsis) },
                trailingIcon = if (search.isEmpty()) null else {
                    { OledIconButton(JsrIcons.Close, "Clear search", { search = "" }) }
                },
            )
        }
        item("categories", "categories") {
            Row(Modifier.horizontalScroll(rememberScrollState()), Arrangement.spacedBy(Sm)) {
                categories.forEach { label ->
                    FilterChip(
                        selected = category == label,
                        onClick = { category = label },
                        modifier = Modifier.heightIn(min = MinTouchTarget),
                        shape = PillShape,
                        label = { Text(label, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    )
                }
            }
        }
        item("invite", "invite") {
            OledCard(Modifier.fillMaxWidth().clip(CardShape).clickable(role = Role.Button) { showInvite = true }) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Md)) {
                    Icon(JsrIcons.ShareInvite, null, tint = MoltenAmber)
                    Text("Join via Invite Code", Modifier.weight(1f), style = ButtonLabel)
                    Icon(JsrIcons.ChevronRight, null, tint = TextSecondary)
                }
            }
        }
        if (results.isEmpty()) {
            item("empty", "empty") { Text("No communities found", color = TextSecondary) }
        }
        items(results, key = { it.id }, contentType = { "community" }) { community ->
            CommunityCard(community, community.id in joinedIds) {
                onJoin(JoinCommunityRequest(community_id = community.id))
            }
        }
    }
    if (showInvite) {
        var code by rememberSaveable { mutableStateOf("") }
        AlertDialog(
            onDismissRequest = { showInvite = false },
            containerColor = SurfaceSlate,
            title = { Text("Join via Invite Code") },
            text = {
                OutlinedTextField(
                    value = code,
                    onValueChange = { code = it },
                    singleLine = true,
                    label = { Text("Invite code", maxLines = 1, overflow = TextOverflow.Ellipsis) },
                )
            },
            confirmButton = {
                OledPrimaryButton("Join", {
                    showInvite = false
                    onJoin(JoinCommunityRequest(invite_code = code.trim()))
                }, enabled = code.isNotBlank())
            },
            dismissButton = {
                TextButton({ showInvite = false }, Modifier.heightIn(min = MinTouchTarget)) {
                    Text("Cancel", maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            },
        )
    }
}

@Composable
private fun CommunityCard(community: Community, joined: Boolean, onJoin: () -> Unit) {
    OledCard(Modifier.fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Md)) {
            OledAvatar(community.name.take(2).uppercase(), size = MinTouchTarget)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(Xs)) {
                Text(community.name, style = ChannelHeader, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text(
                    community.category.ifBlank { "General" },
                    Modifier.background(MoltenAmberGlow, PillShape).padding(Sm, Xs),
                    style = BadgeLabel, color = MoltenAmber, maxLines = 1, overflow = TextOverflow.Ellipsis,
                )
            }
        }
        Text(
            community.description, Modifier.padding(vertical = Md), color = TextSecondary,
            style = MaterialTheme.typography.bodyMedium, maxLines = 2, overflow = TextOverflow.Ellipsis,
        )
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(Sm)) {
            Icon(JsrIcons.Users, null, tint = TextSecondary, modifier = Modifier.size(20.dp))
            val count = community.member_count
            Text(if (count == 1) "1 member" else "$count members", Modifier.weight(1f), style = BadgeLabel)
            OledPrimaryButton(if (joined) "Joined" else "Join", onJoin, enabled = !joined)
        }
    }
}
