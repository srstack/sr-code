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
                assertTrue(listWidthDp(width) in 248..360)
                assertTrue(width - listWidthDp(width) >= 350)
            }
        }
    }

    @Test fun listWidthIsBounded() {
        assertEquals(248, listWidthDp(600))
        assertEquals(320, listWidthDp(800))
        assertEquals(360, listWidthDp(1400))
    }

    @Test fun narrowOrLargeTextDefaultsToFullWidthReading() {
        assertFalse(defaultSplit(390, 1f))
        assertFalse(defaultSplit(640, 1f))
        assertTrue(listWidthDp(640) > 0) // the panel button can still open it
        assertTrue(defaultSplit(720, 1f))
        assertTrue(defaultSplit(800, 1f))
        assertFalse(defaultSplit(800, 1.3f))
        assertTrue(defaultSplit(960, 1.3f))
        for (width in 600..1200) {
            val rail = listWidthDp(width)
            if (defaultSplit(width, 1f)) {
                assertTrue(rail >= 280)
                assertTrue(width - rail - 1 >= 416)
            }
        }
    }

    @Test fun composerLeavesSpaceForTheConversation() {
        assertEquals(5, draftLines(800, 26))
        assertEquals(2, draftLines(360, 30))
        assertEquals(1, draftLines(240, 36))
        assertEquals(1, draftLines(-20, 0))
    }
}
