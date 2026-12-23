package com.srstack.srcode

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneOffset
import org.junit.Assert.*
import org.junit.Test

class InboxTest {
    @Test fun timestampsUseDeviceTimeAcrossMidnight() {
        val today = LocalDate.of(2026, 12, 21)
        fun at(raw: String) = chatTime(Instant.parse(raw).toEpochMilli(), today, ZoneOffset.ofHours(8))
        assertEquals("00:01", at("2026-12-20T16:01:00Z"))
        assertEquals("Yesterday", at("2026-12-20T15:59:00Z"))
        assertEquals("Dec 19", at("2026-12-19T03:20:00Z"))
        assertEquals("", chatTime(0))
    }

    @Test fun draftLabelsHandlePhotosAndEmptyEdits() {
        assertEquals("", draftLabel("   ", 0))
        assertEquals("Draft · 2 images", draftLabel("", 2))
        assertEquals("Draft · First line", draftLabel(" First line\nSecond", 1))
    }

    @Test fun snippetSkipsHiddenPartsAndFileReferences() {
        val path = "[file: /private/attachments/abc/one.png]"
        val shell = TurnPart("tool", "private", "Shell", "echo command", "")
        val thinking = TurnPart("thinking", "notes", "", "", "")
        val answer = TurnPart("text", "Done", "", "", "")
        assertEquals("", TurnItem("system", "private", emptyList()).snippet())
        assertEquals("", TurnItem("assistant", "", listOf(shell, thinking)).snippet())
        assertEquals("Done", TurnItem("assistant", "", listOf(answer, shell)).snippet())
        assertEquals("You · Attachment", TurnItem("user", path, emptyList()).snippet())
        assertEquals("You · Check this", TurnItem("user", "$path\nCheck this", emptyList()).snippet())
    }

    @Test fun secondaryLinePrioritizesOneUsefulDetail() {
        val item = SessionItem("id", "Title", "/demo", "codex", "idle", false, model = "a-long-model-name")
        fun label(session: SessionItem) = session.previewLabel("", "Recent message", "12:34")
        assertEquals("Recent message", label(item))
        assertEquals("Codex  ·  12:34", item.previewLabel("", "", "12:34"))
        assertEquals("Running  ·  12:34", label(item.copy(status = "running")))
        assertEquals("Review needed  ·  12:34", label(item.copy(pending = true, unreadAt = "now")))
        assertEquals("Draft · note", item.previewLabel("Draft · note", "Recent message", "12:34"))
        assertEquals("Subagent", item.copy(subagent = true).previewLabel("", "", ""))
    }

    @Test fun verticalScrollAndNormalTapDoNotTriggerSlide() {
        assertFalse(shouldSwipe(5f, 1f, 10))
        assertFalse(shouldSwipe(-30f, 50f, 10))
        assertTrue(shouldSwipe(-50f, 14f, 10))
        assertTrue(shouldSwipe(50f, 14f, 10))
    }

    @Test fun previewDropsMarkdownAndKeepsTheActualAnswer() {
        val reply = TurnItem("assistant", "## **复核** [`file.go`](https://example.org)\n细节", emptyList())
        assertEquals("复核 file.go", reply.snippet())
        assertEquals("Code", reply.copy(content = "```sh\necho ok\n```").snippet())
    }
}
