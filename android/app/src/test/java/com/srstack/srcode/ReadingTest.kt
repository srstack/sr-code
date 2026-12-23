package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class ReadingTest {
    private val patch = RecordedPatch("file.kt", "--- a\n+++ b\n@@ -9,2 +20,2 @@\n context\n-before\n+after\n@@ Replacement @@\n+other", false)
    private val tool = TurnPart("tool", "private output", "apply_patch", "", "", patches = listOf(patch))

    @Test fun searchIgnoresActivitySystemAndUploadLocations() {
        val reply = TurnItem("assistant", "See", listOf(tool, tool.copy(type = "thinking"),
            TurnPart("text", "this\nResult", "", "", "")))
        assertEquals("See this Result", reply.searchText())
        assertEquals("See this Result", searchExcerpt(reply.searchText(), "This  result"))
        assertNull(searchExcerpt(reply.searchText(), "private"))
        assertEquals("", reply.copy(role = "system").searchText())
        assertEquals("check", TurnItem("user", "[file: /home/attachments/id/photo.png] check", emptyList()).searchText())
        assertTrue(searchExcerpt("a".repeat(300) + "蓝鲸", "蓝鲸")!!.startsWith("…"))
    }

    @Test fun failedAttemptsAndPendingInputsStayOutOfReview() {
        val reply = TurnItem("assistant", "", listOf(tool, tool.copy(failed = true), tool.copy(content = "")))
        assertEquals(listOf(patch), reply.reviewPatches(true))
        assertEquals(listOf(patch, patch), reply.reviewPatches(false))
    }

    @Test fun referencesUseEachHunksOldAndNewCoordinates() {
        val rows = patch.rows()
        assertEquals(listOf("old line 10", "new line 21", "added"), rows.map { it.ref }.filter { it.isNotEmpty() })
        val extra = RecordedPatch("more.kt", "@@ -1 +4 @@\n+second", true).rows()
        assertTrue(extra.first().text.contains("Partial"))
        assertEquals("file.kt (recorded patch)\nold line 10  -before\nnew line 21  +after\nadded  +other\n\nmore.kt (recorded patch)\nnew line 4  +second",
            reviewQuote(rows + extra))
    }

    @Test fun consecutiveSelectionsStaySeparated() {
        assertEquals("> a\n> b\n\n", quotedDraft("a\r\nb", ""))
        assertEquals("\n\n> c\n\n", quotedDraft("c", "existing"))
        assertEquals("> d\n\n", quotedDraft("d", "> c\n\n"))
    }
}
