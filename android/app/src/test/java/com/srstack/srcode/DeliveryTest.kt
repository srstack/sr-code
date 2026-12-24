package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class DeliveryTest {
    private val head = PendingMessage("a", "Review the diff", unconfirmed = true)
    private val second = PendingMessage("b", "Run tests")
    private val empty = Transcript(emptyList(), "", 0)

    @Test fun idleWithoutBacklogSendsNormally() {
        val state = Delivery()
        assertFalse(state.blocked)
        assertFalse(state.resumable)
        assertNull(state.preview(empty))
    }

    @Test fun stoppedOrUnconfirmedBacklogNeedsAnExplicitResume() {
        val paused = Delivery(items = listOf(head, second), paused = true)
        assertTrue(paused.blocked)
        assertTrue(paused.resumable)
        assertTrue(paused.copy(paused = false).blocked)
        assertEquals("Queue paused · 2", paused.caption)
        assertEquals("Review the diff", paused.preview(empty))
        assertTrue(paused.items.first().unconfirmed)
        val stopping = paused.copy(active = "old", stopping = true)
        assertTrue(stopping.blocked)
        assertFalse(stopping.resumable)
    }

    @Test fun onlyWaitingItemsAreCountedAfterPromotion() {
        val active = Delivery(active = head.id, prompt = head.text, items = listOf(second))
        assertFalse(active.blocked)
        assertFalse(active.resumable)
        assertEquals("Queued · 1", active.caption)
        assertEquals("Run tests", active.preview(empty))
        val promoted = Delivery(active = second.id, prompt = second.text)
        assertEquals("Run tests", promoted.preview(empty))
        assertNull(promoted.preview(Transcript(listOf(TurnItem("user", second.text, emptyList())), "", 1)))
    }

    @Test fun queueShowsAttachmentNamesWithoutLocalPaths() {
        val prompt = "Check this\n[file: /home/private/attachments/batch/a.png]\n[file: /home/private/attachments/batch/b.png]"
        assertEquals("Check this\n📎 a.png\n📎 b.png", head.copy(text = prompt).displayText())
        assertEquals("📎 a.png", messageText("[file: /home/private/attachments/batch/a.png]"))
    }
}
