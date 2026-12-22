package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class WorkspaceTest {
    @Test fun coverAndSplitWindowsUseOnePane() {
        for (width in listOf(320, 360, 412, 540, 599)) assertEquals(0, listWidthDp(width))
    }

    @Test fun innerScreenSupportsBothOrientationsAndLeavesRoomForChat() {
        for (density in listOf(2.5f, 2.75f, 3f, 3.5f)) {
            assertEquals(0, listWidthDp((1080 / density).toInt()))
            for (px in listOf(2240, 2440)) {
                val width = (px / density).toInt()
                assertTrue(listWidthDp(width) in 248..352)
                assertTrue(width - listWidthDp(width) >= 350)
            }
        }
    }

    @Test fun listWidthIsBounded() {
        assertEquals(248, listWidthDp(600))
        assertEquals(296, listWidthDp(800))
        assertEquals(352, listWidthDp(1400))
    }

    @Test fun composerLeavesSpaceForTheConversation() {
        assertEquals(5, draftLines(800, 26))
        assertEquals(2, draftLines(360, 30))
        assertEquals(1, draftLines(240, 36))
        assertEquals(1, draftLines(-20, 0))
    }
}
