package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class SessionGroupsTest {
    private val a = SessionItem("a", "Plan", "/src/api", "codex", "running", true)
    private val b = a.copy(id = "b", cwd = "/test/api", title = "Investigate", status = "idle", unreadAt = "1")
    private val c = a.copy(id = "c", title = "Fix bug", backend = "kimi", pending = true)
    private val sessions = listOf(a, b, c)
    private val labels = workspaceLabels(sessions.map { it.cwd }.toSet())

    @Test fun groupsAcrossAgentsAndKeepsMostRecentFirst() {
        assertEquals(listOf(
            SessionRow.Header(a.cwd, "src/api", 2, false), SessionRow.Chat(a), SessionRow.Chat(c),
            SessionRow.Header(b.cwd, "test/api", 1, false), SessionRow.Chat(b),
        ), sessionRows(sessions, labels, SessionFilter.All, "", emptySet()))
    }

    @Test fun collapsedGroupOnlyHidesItsOwnSessions() {
        val rows = sessionRows(sessions, labels, SessionFilter.All, "", setOf(a.cwd))
        assertEquals(SessionRow.Header(a.cwd, "src/api", 2, true), rows.first())
        assertEquals(listOf(SessionRow.Chat(b)), rows.filterIsInstance<SessionRow.Chat>())
    }

    @Test fun filtersKeepDistinctNamesAndOnlyCountMatchingRows() {
        for ((filter, expected) in listOf(
            SessionFilter.Running to a, SessionFilter.Unread to b, SessionFilter.Review to c
        )) {
            val rows = sessionRows(sessions, labels, filter, "api", emptySet())
            assertEquals(listOf(SessionRow.Header(expected.cwd, labels.getValue(expected.cwd), 1, false),
                SessionRow.Chat(expected)), rows)
        }
        assertEquals(SessionRow.Chat(c), sessionRows(sessions, labels, SessionFilter.All, "kimi", emptySet()).last())
        assertTrue(sessionRows(sessions, labels, SessionFilter.Unread, "kimi", emptySet()).isEmpty())
    }

    @Test fun distinguishesNestedNamesAndMissingPaths() {
        val paths = setOf("/one/app/api", "/two/app/api", "/api", "/", "", "C:\\dev\\engine")
        val names = workspaceLabels(paths)
        assertEquals(listOf("one/app/api", "two/app/api", "/api", "/", "Unknown workspace", "engine"),
            paths.map { names[it] })
    }

    @Test fun pinsOverrideActivityWithoutReorderingChats() {
        val saved = listOf("/missing", b.cwd, a.cwd)
        val rows = sessionRows(sessions, labels, SessionFilter.All, "", emptySet(), saved)
        assertEquals(listOf(b, a, c), rows.filterIsInstance<SessionRow.Chat>().map { it.session })
        val filtered = sessionRows(sessions, labels, SessionFilter.All, "api", setOf(b.cwd), saved)
        assertEquals(SessionRow.Header(b.cwd, "test/api", 1, true, pinned = true), filtered.first())
        assertEquals(listOf(a, c), filtered.filterIsInstance<SessionRow.Chat>().map { it.session })
    }

    @Test fun newestPinFirstAndUnpinRestoresActivity() {
        val third = a.copy(cwd = "/new", updatedAt = 10)
        val items = sessions + third
        val names = labels + (third.cwd to "new")
        fun headers(pins: List<String>) = sessionRows(items, names, SessionFilter.All, "", emptySet(), pins)
            .filterIsInstance<SessionRow.Header>()
        var pins = togglePin(emptyList(), a.cwd)
        pins = togglePin(pins, b.cwd)
        assertEquals(listOf(b.cwd, a.cwd, third.cwd), headers(pins).map { it.cwd })
        assertEquals(listOf(true, true, false), headers(pins).map { it.pinned })
        pins = togglePin(pins, a.cwd)
        assertEquals(listOf(b.cwd, third.cwd, a.cwd), headers(pins).map { it.cwd })
        pins = togglePin(pins, a.cwd)
        assertEquals(listOf(a.cwd, b.cwd, third.cwd), headers(pins).map { it.cwd })
    }

    @Test fun latestActivityCanComeFromAnySessionEvenWhenFiltered() {
        val items = listOf(a.copy(updatedAt = 30), b.copy(updatedAt = 10, lastEventAt = 40), c)
        fun first(rows: List<SessionItem>) =
            (sessionRows(rows, labels, SessionFilter.All, "api", emptySet()).first() as SessionRow.Header).cwd
        assertEquals(b.cwd, first(items))
        assertEquals(a.cwd, first(items + c.copy(id = "d", lastEventAt = 50)))
        assertEquals(a.cwd, first(items + c.copy(id = "e", updatedAt = 60)))
    }
}
