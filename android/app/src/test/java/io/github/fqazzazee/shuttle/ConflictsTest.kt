// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0 OR LicenseRef-PolyForm-Internal-Use-1.0.0

package io.github.fqazzazee.shuttle

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.junit4.StateRestorationTester
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.test.ext.junit.runners.AndroidJUnit4
import java.time.Instant
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ConflictsTest {
    @get:Rule
    val compose = createComposeRule()

    private fun file(size: Int) = """{"Name":"x","Kind":0,"Size":$size,"ModTime":"2026-10-15T10:00:00Z"}"""
    private val dir = """{"Name":"x","Kind":1,"Size":0,"ModTime":"2026-10-15T10:00:00Z"}"""

    // As the daemon's statuses have them.
    private val statuses = mapOf(
        "photos" to """{"Name":"photos","Conflicts":[
            {"Path":"a.jpg","Op":9,"Reason":"changed on both sides","Outcome":"held","Local":${file(5)},"Remote":${file(15)}},
            {"Path":"b.jpg","Op":9,"Reason":"changed on both sides","Outcome":"kept both: …","Local":${file(1)},"Remote":${file(2)}},
            {"Path":"x","Op":9,"Reason":"a file here, a folder on the share","Outcome":"held","Local":${file(3)},"Remote":$dir}]}""",
        "docs" to """{"Name":"docs","Conflicts":[
            {"Path":"Readme.md","Op":9,"Reason":"differs only in case from README.md","Outcome":"held","Local":null,"Remote":${file(9)}}]}""",
        "music" to """{"Name":"music","Conflicts":null,"HeldDeletions":15}""",
    )

    @Test
    fun onlyHeldOnesShuttleByShuttle() {
        val items = ConflictItem.held(statuses)
        assertEquals(listOf("docs" to "Readme.md", "photos" to "a.jpg", "photos" to "x"), items.map { it.shuttle to it.path })
        assertEquals(15L, items[1].remote!!.size)
    }

    @Test
    fun theTuisChoices() {
        val (case, files, kinds) = ConflictItem.held(statuses)
        assertEquals(emptyList<Keep>(), case.choices)
        assertEquals(Keep.entries, files.choices)
        assertEquals(listOf(Keep.BOTH), kinds.choices)
    }

    // Two conflicts with the same buttons: the one tapped is the one asked about.
    private val twoFiles = listOf("a.jpg", "b.jpg").map {
        ConflictItem("photos", it, "changed on both sides", Copy(false, 5, Instant.EPOCH), Copy(false, 15, Instant.EPOCH))
    }

    @Test
    fun replacingACopyAsksFirst() {
        val done = mutableListOf<Pair<ConflictItem, Keep>>()
        compose.setContent { ConflictsScreen(twoFiles, emptyList(), null, { c, k -> done += c to k }) {} }
        for ((button, question, confirm, keep) in listOf(
            Ask("Keep the phone's", "photos: keep the phone's copy of b.jpg and replace the share's?", "Replace the share's", Keep.LOCAL),
            Ask("Keep the share's", "photos: keep the share's copy of b.jpg and replace the phone's?", "Replace the phone's", Keep.REMOTE),
        )) {
            done.clear()
            compose.onAllNodesWithText(button)[1].performScrollTo().performClick()
            compose.onNodeWithText(question).assertExists()
            assertEquals("$button, before the answer", emptyList<Pair<ConflictItem, Keep>>(), done)
            compose.onNodeWithText("Cancel").performClick()
            compose.onNodeWithText(question).assertDoesNotExist()
            assertEquals("$button, cancelled", emptyList<Pair<ConflictItem, Keep>>(), done)

            compose.onAllNodesWithText(button)[1].performScrollTo().performClick()
            compose.onNodeWithText(confirm).performClick()
            compose.onNodeWithText(question).assertDoesNotExist()
            assertEquals("$button, confirmed", listOf(twoFiles[1] to keep), done)
        }
    }

    private data class Ask(val button: String, val question: String, val confirm: String, val keep: Keep)

    @Test
    fun keepingBothDoesNotAsk() {
        val done = mutableListOf<Pair<String, Keep>>()
        compose.setContent { ConflictsScreen(ConflictItem.held(statuses).take(2), emptyList(), null, { c, k -> done += c.path to k }) {} }
        compose.onNodeWithText("Rename one of them yourself: the phone cannot keep both names.").assertExists()
        compose.onNodeWithText("Keep both").performScrollTo().performClick()
        assertEquals(listOf("a.jpg" to Keep.BOTH), done)
        compose.onNodeWithText("Cancel").assertDoesNotExist()
    }

    @Test
    fun aQuestionOutlivesARotation() {
        val done = mutableListOf<Any>()
        var items by mutableStateOf(twoFiles)
        var held by mutableStateOf(listOf(HeldDeletions("docs", 12), HeldDeletions("music", 15)))
        val turned = StateRestorationTester(compose)
        turned.setContent { ConflictsScreen(items, held, null, { c, k -> done += c to k }) { done += it } }

        compose.onAllNodesWithText("Keep the share's")[1].performScrollTo().performClick()
        // The list may have moved, or not be read again yet: the question is still about the one tapped.
        items = emptyList()
        turned.emulateSavedInstanceStateRestore()
        compose.onNodeWithText("photos: keep the share's copy of b.jpg and replace the phone's?").assertExists()
        assertEquals(emptyList<Any>(), done)
        compose.onNodeWithText("Replace the phone's").performClick()
        assertEquals(listOf<Any>(twoFiles[1] to Keep.REMOTE), done)

        done.clear()
        compose.onAllNodesWithText("Allow them")[1].performScrollTo().performClick()
        held = emptyList()
        turned.emulateSavedInstanceStateRestore()
        compose.onNodeWithText("Let music delete the 15 files its deletion guard held back?").assertExists()
        assertEquals(emptyList<Any>(), done)
        compose.onNodeWithText("Delete").performClick()
        assertEquals(listOf<Any>(HeldDeletions("music", 15)), done)

        // Answered: not asked again.
        turned.emulateSavedInstanceStateRestore()
        compose.onNodeWithText("Cancel").assertDoesNotExist()
    }

    @Test
    fun noneWaiting() {
        compose.setContent { ConflictsScreen(emptyList(), emptyList(), null, { _, _ -> }) {} }
        compose.onNodeWithText("No conflicts waiting for you.").assertExists()
    }

    @Test
    fun allowingHeldDeletionsAsksFirst() {
        assertEquals(listOf(HeldDeletions("music", 15)), HeldDeletions.of(statuses))
        val allowed = mutableListOf<HeldDeletions>()
        var held by mutableStateOf(HeldDeletions.of(statuses))
        compose.setContent { ConflictsScreen(emptyList(), held, null, { _, _ -> }) { allowed += it } }
        compose.onNodeWithText("music: 15 deletions held back").assertExists()
        compose.onNodeWithText("No conflicts waiting for you.").assertDoesNotExist()

        val question = "Let music delete the 15 files its deletion guard held back?"
        compose.onNodeWithText("Allow them").performScrollTo().performClick()
        compose.onNodeWithText(question).assertExists()
        assertEquals(emptyList<HeldDeletions>(), allowed)
        compose.onNodeWithText("Cancel").performClick()
        compose.onNodeWithText(question).assertDoesNotExist()
        assertEquals(emptyList<HeldDeletions>(), allowed)

        compose.onNodeWithText("Allow them").performScrollTo().performClick()
        // The number in the question is the one allowed, whatever the status says by the answer.
        held = listOf(HeldDeletions("music", 400))
        compose.onNodeWithText("Delete").performClick()
        assertEquals(listOf(HeldDeletions("music", 15)), allowed)
        compose.onNodeWithText(question).assertDoesNotExist()
    }
}
