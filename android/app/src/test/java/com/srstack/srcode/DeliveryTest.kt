package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class DeliveryTest {
    private val head = PendingMessage("a", "Review the diff", unconfirmed = true)
    private val second = PendingMessage("b", "Run tests")
    private val empty = Transcript(emptyList(), "", 0)

    @Test fun reviewPageIdentifiesSourceAndOffset() {
        val page = ReviewPage(31, 1, false, listOf(ReviewItem(42, "assistant", "Reply", "test", "test")))
        assertEquals("31–31 of 31 · Newest first", page.caption("messages", 30, false))
        assertEquals("Latest recorded plan · 1 of 31 done", page.caption("plan", 0, false))
        assertEquals("Current turn · 1 of 31 done", page.copy(live = true).caption("plan", 0, false))
        assertEquals("No matches", page.copy(count = 0).caption("files", 0, true))
    }

    @Test fun activityDoesNotChangeDeliveryOrDeclareTimeout() {
        val timer = TurnActivity("scheduled", "", 1000, 301000, 2)
        assertEquals("Scheduled · 1m 1s · +1", timer.label(240500))
        assertEquals("Waiting for timer", timer.label(301000))
        assertEquals("No new activity for 1m 30s", timer.label(391000))
        val response = TurnActivity("responding", "", 1000)
        assertEquals("Responding", response.label(12999))
        assertEquals("Waiting for agent", response.label(13000))
        val state = Delivery(active = "a", items = listOf(head), activity = timer)
        assertTrue(state.sameQueue(state.copy(activity = response)))
        assertFalse(state.sameQueue(state.copy(active = "b")))
    }

    @Test fun queueOptionsRespectAgentAndDeliveryState() {
        val first = head.copy(unconfirmed = false)
        val running = Delivery(active = "turn", items = listOf(first, second), canSteer = true)
        assertEquals(listOf(QueueAction.Insert, QueueAction.Next, QueueAction.Edit, QueueAction.Remove), running.actionsFor(second))
        assertFalse(QueueAction.Next in running.actionsFor(first))
        assertFalse(QueueAction.Insert in running.copy(canSteer = false).actionsFor(second))
        assertEquals(listOf(QueueAction.Remove), running.actionsFor(head))
        assertEquals(listOf(QueueAction.Remove), running.actionsFor(first.copy(managed = true)))
    }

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
