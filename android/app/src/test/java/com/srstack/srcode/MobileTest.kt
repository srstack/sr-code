package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class MobileTest {
    private val session = SessionItem("1", "Check indexing", "/projects/alpha", "agy", "live", false,
        unreadAt = "stamp", model = "Gemini")

    @Test fun composerStopsOnlyTheIdentifiedTurnWithoutADraft() {
        val running = session.copy(status = "running", delivery = Delivery(active = "turn-1"))
        assertEquals("turn-1", stopTarget(running, hasDraft = false, sending = false))
        assertNull(stopTarget(running, hasDraft = true, sending = false))
        assertNull(stopTarget(running, hasDraft = false, sending = true))
        assertNull(stopTarget(running.copy(delivery = Delivery()), false, false))
        assertNull(stopTarget(running.copy(pending = true), false, false))
        assertNull(stopTarget(running.copy(readOnly = true), false, false))
        assertNull(stopTarget(session, false, false))
    }

    @Test fun filtersDoNotDoubleCount() {
        val running = session.copy(status = "running")
        val pending = running.copy(pending = true)
        val waiting = session.copy(status = "awaiting_permission")
        assertTrue(session.unread)
        assertTrue(running.running)
        assertFalse(running.unread)
        assertFalse(pending.unread)
        assertFalse(pending.running)
        assertTrue(pending.review)
        assertTrue(waiting.review)
        assertFalse(waiting.unread)
        assertFalse(session.copy(unreadAt = "").running)
    }

    @Test fun searchCombinesQueryAndState() {
        listOf("CHECK", "alpha", "antigravity", "gemini").forEach {
            assertTrue(session.matches(SessionFilter.Unread, it))
            assertFalse(session.matches(SessionFilter.Running, it))
        }
        assertFalse(session.matches(SessionFilter.All, "other"))
    }

    @Test fun rejectsAmbiguousEndpoints() {
        listOf("https://alice:pass@example.com", "https://host:70000", "https://host:0",
            "https://example.com?path=elsewhere", "https://example.com#fragment", "http://bad host").forEach {
            assertThrows(IllegalArgumentException::class.java) { normalizeBaseUrl(it) }
        }
        assertEquals("http://127.0.0.1:7777", normalizeBaseUrl("http://127.0.0.1:7777/"))
        assertEquals("https://a.example/prefix", normalizeBaseUrl("https://a.example/prefix/"))
    }

    @Test fun serverTimeZones() {
        assertEquals(1123L, timestamp("1970-01-01T00:00:01.123456789Z"))
        assertEquals(1000L, timestamp("1970-01-01T08:00:01+08:00"))
        assertEquals(0L, timestamp(""))
    }

    @Test fun plannerUsesNativeId() {
        val opt = ModelOption("orch", "Orchestrator (Carbon)", emptyList(), "")
        assertEquals("Carbon", opt.planner("agy"))
        assertNull(opt.planner("codex"))
        assertNull(opt.copy(label = "Gemini").planner("agy"))
    }

    @Test fun managedImagesKeepThePromptAndHideOnlyUploadPaths() {
        val raw = "[file: /private/attachments/initial-123/a b.PNG] inspect this\n[file: /work/example.png]"
        val (text, files) = splitUploads(raw)
        assertEquals("inspect this\n[file: /work/example.png]", text)
        assertEquals(listOf(Upload("initial-123", "a b.PNG")), files)
        assertTrue(files.single().image)
        assertFalse(Upload("batch", "example.svg").image)
    }

    @Test fun imagePickerAppendsWithoutDuplicatesAndReplacesInPlace() {
        val pair = mergeSelection(emptyList(), listOf("a", "b", "a"), null)
        assertEquals(listOf("a", "b"), pair)
        assertEquals(listOf("a", "b", "c"), mergeSelection(pair, listOf("b", "c"), null))
        assertEquals(listOf("c", "b"), mergeSelection(pair, listOf("c"), "a"))
        assertEquals(pair, mergeSelection(pair, emptyList(), "a"))
        assertEquals(pair, mergeSelection(pair, listOf("b"), "a"))
        assertEquals(pair, mergeSelection(pair, listOf("c"), "missing"))
    }
}
