package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class SessionGroupsTest {
    private val a = SessionItem("a", "Plan", "/src/api", "codex", "running", true)
    private val b = a.copy(id = "b", cwd = "/test/api", title = "Investigate", status = "idle", unreadAt = "1")
    private val c = a.copy(id = "c", title = "Fix bug", backend = "kimi", pending = true)
    private val sessions = listOf(a, b, c)
    private val labels = workspaceLabels(sessions.map { it.cwd }.toSet())

    @Test fun automationRunsStaySeparateAndReviewable() {
        val run = a.copy(id = "run", title = "Monitor", automation = true, updatedAt = 99)
        val older = b.copy(id = "older", cwd = "/tmp/watch", automation = true, updatedAt = 45)
        val review = older.copy(id = "request", pending = true)
        val all = listOf(a, b.copy(updatedAt = 20), older, run)
        val rows = sessionRows(all, labels, SessionFilter.All, "", emptySet())
        assertEquals(listOf(b.cwd, a.cwd, ""), rows.filterIsInstance<SessionRow.Header>().map { it.cwd })
        assertEquals(SessionRow.Header("", "Automations", 2, true, automation = true), rows.last())
        assertEquals(2, rows.filterIsInstance<SessionRow.Chat>().size)
        val opened = sessionRows(all, labels, SessionFilter.All, "", setOf(a.cwd), automationsExpanded = true)
        assertEquals(listOf(SessionRow.Chat(run), SessionRow.Chat(older)), opened.takeLast(2))
        assertEquals(SessionRow.Chat(run), sessionRows(all, labels, SessionFilter.All, "monitor", emptySet()).last())
        assertFalse(run.matches(SessionFilter.Running, ""))
        assertFalse(older.matches(SessionFilter.Unread, ""))
        assertEquals(SessionRow.Chat(review), sessionRows(all + review, labels, SessionFilter.Review, "", emptySet()).last())
        val archived = run.copy(archived = true)
        assertEquals(SessionRow.Chat(archived), sessionRows(listOf(archived), labels, SessionFilter.Archived, "", emptySet()).last())
    }

    @Test fun twoBranchesExpandIndependentlyAcrossWorkspaces() {
        val run = a.copy(id = "run", title = "Watch", cwd = "/tmp/task", parentId = a.id, automation = true, pending = true)
        val newer = run.copy(id = "next", updatedAt = 200, pending = false)
        val worker = a.copy(id = "worker", cwd = "/tmp/w", parentId = a.id, subagent = true)
        val nested = worker.copy(id = "nested", parentId = run.id)
        val all = listOf(run, worker, newer, nested, a)
        fun rows(agents: Set<String> = emptySet(), runs: Set<String> = emptySet()) =
            sessionRows(all, labels, SessionFilter.All, "", emptySet(), expanded = agents, expandedRuns = runs)
                .filterIsInstance<SessionRow.Chat>()
        assertEquals(listOf(SessionRow.Chat(a, childCount = 1, runCount = 2)), rows())
        assertEquals(listOf(a, worker), rows(setOf(a.id)).map { it.session })
        assertEquals(listOf(a, newer, run), rows(runs = setOf(a.id)).map { it.session })
        val both = rows(setOf(a.id, run.id), setOf(a.id))
        assertEquals(listOf(a, newer, run, nested, worker), both.map { it.session })
        assertEquals(listOf(0, 1, 1, 2, 1), both.map { it.depth })
        assertEquals(SessionRow.Chat(run, childCount = 1), sessionRows(all, labels, SessionFilter.Review, "", emptySet()).last())
        assertEquals(2, sessionRows(all, labels, SessionFilter.All, "Watch", emptySet()).filterIsInstance<SessionRow.Chat>().size)
        for (owner in listOf(a.copy(archived = true), a.copy(backend = "kimi"))) {
            val fallback = sessionRows(listOf(owner, run), labels, SessionFilter.All, "", emptySet())
            assertEquals(SessionRow.Header("", "Automations", 1, true, automation = true), fallback.last())
        }
    }

    @Test fun automationBranchWorksForEverySessionSource() {
        for (backend in listOf("claude", "codex", "kimi", "dsh", "opencode2", "agy", "kiro", "kiro-legacy", "pi")) {
            val main = a.copy(backend = backend)
            val run = main.copy(id = "watch", cwd = "/tmp/task", parentId = main.id, automation = true)
            val rows = sessionRows(listOf(run, main), labels, SessionFilter.All, "", emptySet(), expandedRuns = setOf(main.id))
            assertEquals(backend, listOf(SessionRow.Chat(main, runCount = 1, runsExpanded = true), SessionRow.Chat(run, 1)),
                rows.filterIsInstance<SessionRow.Chat>())
        }
    }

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

    @Test fun eventTimeSortsAllAgentsWithAndWithoutInput() {
        val dsh = a.copy(id = "ds", backend = "dsh", updatedAt = timestamp("0001-01-01T00:00:00Z"),
            lastEventAt = timestamp("2026-12-21T11:12:43.332669771+08:00"))
        assertEquals(0L, dsh.updatedAt)
        assertEquals(timestamp("2026-12-21T03:12:43.332Z"), dsh.activityAt)
        val rows = listOf(a.copy(updatedAt = 50), c.copy(updatedAt = 10, lastEventAt = 70),
            dsh, a.copy(id = "new", startedAt = 60))
        val sorted = sessionRows(rows, labels, SessionFilter.All, "", emptySet())
        assertEquals(listOf("ds", "c", "new", "a"), sorted.filterIsInstance<SessionRow.Chat>().map { it.session.id })
    }

    @Test fun archivedSessionsStayInTheirOwnFilter() {
        val archived = b.copy(archived = true)
        val items = listOf(a, archived)
        for (filter in SessionFilter.entries) {
            val chats = sessionRows(items, labels, filter, "", emptySet()).filterIsInstance<SessionRow.Chat>()
            assertEquals(filter == SessionFilter.Archived, chats.any { it.session == archived })
            assertEquals(filter != SessionFilter.Archived && a.matches(filter, ""), chats.any { it.session == a })
        }
    }

    @Test fun worktreeChildrenFollowTheRootWithoutBecomingWorkspaces() {
        val worker = a.copy(id = "worker", cwd = "/tmp/worktree", subagent = true, parentId = a.id, readOnly = true)
        val nested = worker.copy(id = "nested", parentId = worker.id, cwd = "/tmp/other")
        val all = listOf(nested, worker, a, worker.copy(id = "foreign", backend = "kimi"))
        fun rows(vararg expanded: String) = sessionRows(all, labels, SessionFilter.All, "", emptySet(),
            expanded = expanded.toSet())
        assertEquals(1, all.count { it.matches(SessionFilter.Running, "") })
        assertEquals(listOf(SessionRow.Header(a.cwd, "src/api", 1, false),
            SessionRow.Chat(a, childCount = 1)), rows())
        assertEquals(listOf(SessionRow.Chat(a, 0, 1, true), SessionRow.Chat(worker, 1, 1, true),
            SessionRow.Chat(nested, 2)), rows(a.id, worker.id).filterIsInstance<SessionRow.Chat>())
        assertTrue(sessionRows(all.dropLast(2), emptyMap(), SessionFilter.All, "", emptySet()).isEmpty())
    }

    @Test fun forkAndExecWithDifferentDirectoriesAreIndependent() {
        val exec = a.copy(id = "exec", cwd = "/tmp/checkout")
        val fork = exec.copy(id = "fork", parentId = a.id)
        val all = listOf(a, exec, fork)
        val rows = sessionRows(all, workspaceLabels(all.map { it.cwd }.toSet()), SessionFilter.All, "", emptySet())
        assertEquals(2, rows.filterIsInstance<SessionRow.Header>().size)
        assertEquals(all.toSet(), rows.filterIsInstance<SessionRow.Chat>().map { it.session }.toSet())
    }
}
