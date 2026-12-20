package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class TurnActivityTest {
    private fun tool(name: String, failed: Boolean = false) = TurnPart("tool", "", name, "", "", failed)
    private fun summary(parts: List<TurnPart>) = TurnItem("assistant", "", parts).activitySummary()
    private val text = TurnPart("text", "Answer", "", "", "")
    private val thought = TurnPart("thinking", "Working", "", "", "")

    @Test fun kimiFailuresAreCountedOnceAndProseStaysVisible() {
        val parts = List(7) { tool("Read") } + List(7) { tool("Grep") } + List(19) { thought } +
            text + List(27) { tool("Bash", it < 8) } + text
        assertEquals(ActivitySummary("7 reads · 7 searches · 27 commands", 8), summary(parts))
        assertEquals(listOf(text, text), parts.filterNot { it.isActivity })
    }

    @Test fun handlesPlainRepliesReasoningAndUnknownTools() {
        assertNull(summary(listOf(text)))
        assertEquals(ActivitySummary("Reasoning", 0), summary(listOf(thought, text)))
        assertEquals(ActivitySummary("1 edit · 1 command · 1 tool call", 1),
            summary(listOf(tool("exec_command"), tool("Apply-Patch"), tool("mcp__custom", true))))
    }
}
