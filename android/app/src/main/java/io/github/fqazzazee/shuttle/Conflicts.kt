// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package io.github.fqazzazee.shuttle

import android.text.format.Formatter
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.listSaver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.pluralStringResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import java.time.Instant
import java.time.OffsetDateTime
import org.json.JSONObject

/** One side's copy in a conflict: a file of its size, or a folder; when it last changed. */
data class Copy(val folder: Boolean, val size: Long, val modified: Instant)

/** How a conflict can be settled, as the daemon names it (engine.Choice). */
enum class Keep(val choice: String, val label: Int) {
    LOCAL("keep-local", R.string.keep_local),
    REMOTE("keep-remote", R.string.keep_remote),
    BOTH("keep-both", R.string.keep_both),
}

/** A conflict a shuttle holds for the user, with its two copies as the run found them. */
data class ConflictItem(val shuttle: String, val path: String, val reason: String, val local: Copy?, val remote: Copy?) {
    /**
     * What can be done, as in the TUI: either copy, or both, for two files; both, for a file against a
     * folder; nothing for names that differ only in case, which the user renames.
     */
    val choices: List<Keep>
        get() = when {
            local == null || remote == null -> emptyList()
            local.folder != remote.folder -> listOf(Keep.BOTH)
            else -> Keep.entries
        }

    companion object {
        /** The conflicts held across the shuttles, shuttle by shuttle, from their statuses as JSON. */
        fun held(statuses: Map<String, String>): List<ConflictItem> = statuses.toSortedMap().values.flatMap { json ->
            val st = JSONObject(json)
            val all = st.optJSONArray("Conflicts") ?: return@flatMap emptyList()
            (0 until all.length()).map { all.getJSONObject(it) }.filter { it.optString("Outcome") == "held" }.map { c ->
                ConflictItem(st.getString("Name"), c.getString("Path"), c.optString("Reason"), copy(c.optJSONObject("Local")), copy(c.optJSONObject("Remote")))
            }
        }

        private fun copy(o: JSONObject?) = o?.let {
            Copy(it.optInt("Kind") == 1, it.optLong("Size"), OffsetDateTime.parse(it.getString("ModTime")).toInstant())
        }
    }
}

/** A shuttle's deletions the deletion guard held back: too large a share of its files at once. */
data class HeldDeletions(val shuttle: String, val count: Int) {
    companion object {
        /** The shuttles holding deletions, from their statuses as JSON. */
        fun of(statuses: Map<String, String>): List<HeldDeletions> = statuses.toSortedMap().values.mapNotNull { json ->
            val st = JSONObject(json)
            st.optInt("HeldDeletions").takeIf { it > 0 }?.let { HeldDeletions(st.getString("Name"), it) }
        }
    }
}

/**
 * The Conflicts tab: what waits for the user, and how to settle each, then deletions the guard held
 * back, to allow. What replaces a copy or lets files be deleted is asked about first, as in the TUI.
 * resolve and allow run off the main thread.
 */
@Composable
fun ConflictsScreen(
    items: List<ConflictItem>,
    held: List<HeldDeletions>,
    error: String?,
    resolve: (ConflictItem, Keep) -> Unit,
    allow: (HeldDeletions) -> Unit,
) {
    // What is asked about, as it was when tapped, whatever the statuses say by the answer or after a rotation.
    var replacing by rememberSaveable(stateSaver = ReplacingSaver) { mutableStateOf<Pair<ConflictItem, Keep>?>(null) }
    var allowing by rememberSaveable(stateSaver = AllowingSaver) { mutableStateOf<HeldDeletions?>(null) }
    Column(
        Modifier.safeDrawingPadding().verticalScroll(rememberScrollState()).padding(24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(stringResource(R.string.tab_conflicts), style = MaterialTheme.typography.headlineMedium)
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        if (items.isEmpty() && held.isEmpty()) Text(stringResource(R.string.conflicts_none))
        for (c in items) {
            // Keeping both loses nothing: no need to ask.
            ConflictCard(c) { k -> if (k == Keep.BOTH) resolve(c, k) else replacing = c to k }
        }
        for (h in held) HeldCard(h) { allowing = h }
    }
    replacing?.let { (c, k) ->
        val phones = k == Keep.LOCAL
        ConfirmDialog(
            stringResource(if (phones) R.string.keep_local_ask else R.string.keep_remote_ask, c.shuttle, c.path),
            stringResource(if (phones) R.string.keep_local_replace else R.string.keep_remote_replace),
            { replacing = null; resolve(c, k) },
        ) { replacing = null }
    }
    allowing?.let { h ->
        ConfirmDialog(
            pluralStringResource(R.plurals.held_deletions_ask, h.count, h.shuttle, h.count), stringResource(R.string.delete),
            { allowing = null; allow(h) },
        ) { allowing = null }
    }
}

// Saved as the platform's own types, not as these classes: a release's shrinker renames them, and
// what one version saved, the next may be given.
private val ReplacingSaver = listSaver<Pair<ConflictItem, Keep>?, Any?>(
    save = { asked ->
        asked?.let { (c, k) -> listOf(k.choice, c.shuttle, c.path, c.reason) + saved(c.local) + saved(c.remote) } ?: emptyList()
    },
    restore = { l ->
        Keep.entries.firstOrNull { it.choice == l[0] }?.let { k ->
            ConflictItem(l[1] as String, l[2] as String, l[3] as String, copyOf(l.subList(4, 7)), copyOf(l.subList(7, 10))) to k
        }
    },
)

private val AllowingSaver = listSaver<HeldDeletions?, Any>(
    save = { h -> h?.let { listOf(it.shuttle, it.count) } ?: emptyList() },
    restore = { HeldDeletions(it[0] as String, it[1] as Int) },
)

private fun saved(copy: Copy?) = listOf(copy?.folder, copy?.size, copy?.modified)

private fun copyOf(l: List<Any?>) = (l[0] as Boolean?)?.let { Copy(it, l[1] as Long, l[2] as Instant) }

/** Asks before what cannot be taken back; its yes is in the error colour, so that it is not tapped as a plain OK. */
@Composable
private fun ConfirmDialog(question: String, yes: String, onYes: () -> Unit, onCancel: () -> Unit) {
    AlertDialog(
        onDismissRequest = onCancel,
        text = { Text(question) },
        confirmButton = {
            TextButton(onClick = onYes, colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.error)) {
                Text(yes)
            }
        },
        dismissButton = { TextButton(onClick = onCancel) { Text(stringResource(R.string.add_cancel)) } },
    )
}

@Composable
private fun HeldCard(h: HeldDeletions, allow: () -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(
                pluralStringResource(R.plurals.held_deletions, h.count, h.shuttle, h.count),
                style = MaterialTheme.typography.titleMedium,
            )
            Text(stringResource(R.string.held_deletions_why), style = MaterialTheme.typography.bodyMedium)
            androidx.compose.foundation.layout.Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                TextButton(onClick = allow) { Text(stringResource(R.string.held_deletions_allow)) }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class) // FlowRow
@Composable
private fun ConflictCard(c: ConflictItem, choose: (Keep) -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(c.path, style = MaterialTheme.typography.titleMedium)
            Text("${c.shuttle} · ${c.reason}", style = MaterialTheme.typography.bodyMedium)
            CopyLine(R.string.conflict_phone, c.local)
            CopyLine(R.string.conflict_share, c.remote)
            if (c.choices.isEmpty()) {
                Text(stringResource(R.string.conflict_rename), style = MaterialTheme.typography.bodySmall)
            }
            // Wraps whole buttons onto a new line rather than a label onto two.
            FlowRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                for (k in c.choices) TextButton(onClick = { choose(k) }) { Text(stringResource(k.label), maxLines = 1) }
            }
        }
    }
}

@Composable
private fun CopyLine(label: Int, copy: Copy?) {
    val context = LocalContext.current
    val what = when {
        copy == null -> stringResource(R.string.conflict_none_here)
        copy.folder -> stringResource(R.string.conflict_folder)
        else -> Formatter.formatShortFileSize(context, copy.size)
    }
    val justNow = stringResource(R.string.just_now)
    val changed = copy?.let { ", " + ago(it.modified, justNow) } ?: ""
    Text("${stringResource(label)}: $what$changed", style = MaterialTheme.typography.bodySmall)
}
