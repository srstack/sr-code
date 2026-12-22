package com.srstack.srcode

import org.junit.Assert.*
import org.junit.Test

class TranscriptBlocksTest {
    @Test fun chineseMetricsAreFourAlignedColumns() {
        val source = """
            ## 复核
            | 场景 | HTTP | datastore 错误增量 | backend 租户故障增量 |
            |---|---:|:---:|---:|
            | 重新申请配额成功 | 200 | +1 | 0 |
            | 重试次数耗尽 | 503 | +4 | +1 |

            **注意** `ErrQuotaReservationBusy`
        """.trimIndent()
        val (header, rows, tail) = replyBlocks(source)
        assertEquals(ReplyBlock.Text("复核", level = 2), header)
        val grid = rows as ReplyBlock.Grid
        assertEquals(listOf(-1, 1, 0, 1), grid.alignment)
        assertEquals(listOf("重试次数耗尽", "503", "+4", "+1"), grid.rows.last().map { it.plain() })
        val spans = (tail as ReplyBlock.Text).runs
        assertTrue(spans.first().bold)
        assertEquals(InlineText("ErrQuotaReservationBusy", code = true), spans.last())
    }

    @Test fun fencedSourcePreservesIndentationAndLiteralMarkdown() {
        val code = "  // **hello**\n\n  a | b\n  - | -\n  echo ```"
        assertEquals(listOf(ReplyBlock.Code("go", code), ReplyBlock.Text("Done")),
            replyBlocks("````go\n$code\n````\nDone"))
        assertEquals(ReplyBlock.Code("diff", "+ line\n- line"), replyBlocks("~~~diff\n+ line\n- line").single())
    }

    @Test fun linksKeepLabelsAndRestrictExternalTargets() {
        val url = "https://example.org/foo_(bar)/a.go#L1-L2"
        assertEquals(InlineText("a.go:1–2", code = true, link = url), inlineText("[`a.go:1–2`]($url)").single())
        for (target in listOf("/private/work", "file:///storage/tmp", "javascript:alert(1)", "intent://foo")) {
            assertEquals(InlineText("source"), inlineText("[source]($target)").single())
        }
        assertEquals("[pending](https://", inlineText("[pending](https://").joinToString("") { it.text })
        assertEquals(InlineText("[a](b)", code = true), inlineText("`[a](b)`").single())
    }

    @Test fun tableEscapesAndFollowingParagraph() {
        val blocks = replyBlocks("A | B\n--- | ---\na\\|b | `c|d`\nNext")
        assertEquals(listOf("a|b", "c|d"), (blocks.first() as ReplyBlock.Grid).rows.last().map { it.plain() })
        assertEquals(ReplyBlock.Text("Next"), blocks.last())
        assertTrue(replyBlocks("a | b\n---").none { it is ReplyBlock.Grid })
    }

    @Test fun listQuoteAndDividerAreSeparateBlocks() {
        val blocks = replyBlocks("Intro\n- One\n2. Two\n> Quote\n---\nEnd")
        assertEquals(listOf("•", "2.", ">"), blocks.filterIsInstance<ReplyBlock.Group>().map { it.marker })
        assertEquals(ReplyBlock.Rule, blocks[4])
        val nested = inlineText("**Use `x`**")
        assertTrue(nested.all { it.bold })
        assertTrue(nested.last().code)
    }

    @Test fun streamingCodeAndLinksStayReadableUntilComplete() {
        val prefix = "Run this:\r\n```sh\r\n  printf '%s' 'a|b'\r\n"
        val partial = replyBlocks(prefix)
        assertEquals(ReplyBlock.Code("sh", "  printf '%s' 'a|b'\n"), partial.last())
        val final = replyBlocks(prefix + "```\r\n\r\n[report](https://example.org)")
        assertEquals(ReplyBlock.Code("sh", "  printf '%s' 'a|b'"), final[1])
        assertEquals(InlineText("report", link = "https://example.org"),
            (final.last() as ReplyBlock.Text).runs.single())
    }

    @Test fun consecutiveTablesAndSourceKeepTheirBoundaries() {
        val blocks = replyBlocks("A | B\n:- | -:\n1 | 2\n```go\nx := a | b\n```\nC | D\n- | -\n3 | 4")
        assertEquals(listOf(-1, 1), (blocks.first() as ReplyBlock.Grid).alignment)
        assertEquals(ReplyBlock.Code("go", "x := a | b"), blocks[1])
        assertEquals(listOf("3", "4"), (blocks.last() as ReplyBlock.Grid).rows.last().map { it.plain() })
    }

    @Test fun sqlCountReportUsesLabelSpaceAndRightAlignedNumbers() {
        val blocks = replyBlocks("""
            | 操作 | 优化前 | 优化后 | 减少 |
            |---|---:|---:|---:|
            | 查询文件元数据 `Store.Stat` | 4 | 1 | **75%** |
            | 带 Resource ID + Revision 的 CAS 覆盖写 | 18 | 7 | **61%** |
            | Append 上传初始化目标查询 | 2 | 1 | 50% |

            最后三项仅统计目标文件查询次数。
        """.trimIndent())
        val grid = blocks.first() as ReplyBlock.Grid
        assertEquals(listOf(-1, 1, 1, 1), grid.alignment)
        assertEquals(4, grid.rows.size)
        assertEquals(InlineText("Store.Stat", code = true), grid.rows[1][0].last())
        assertEquals(InlineText("75%", bold = true), grid.rows[1][3].single())
        assertEquals(ReplyBlock.Text("最后三项仅统计目标文件查询次数。"), blocks.last())
        val natural = intArrayOf(250, 49, 49, 36)
        assertArrayEquals(intArrayOf(188, 49, 49, 36), tableWidths(natural, 322, 88))
        assertArrayEquals(natural, tableWidths(natural, 550, 88))
        assertArrayEquals(intArrayOf(88, 49, 49, 36), tableWidths(natural, 180, 88))
    }

    @Test fun nestedTasksBlockQuotesAndStartingNumbers() {
        val blocks = replyBlocks("3. **Review**\n   - [x] read\n   - [ ] check\n\n> _Keep_ ~~remove~~")
        val item = blocks.first() as ReplyBlock.Group
        assertEquals("3.", item.marker)
        assertEquals(listOf("☑", "☐"), item.blocks.filterIsInstance<ReplyBlock.Group>().map { it.marker })
        val quote = blocks.last() as ReplyBlock.Group
        assertEquals(">", quote.marker)
        val runs = (quote.blocks.single() as ReplyBlock.Text).runs
        assertTrue(runs.first().italic)
        assertTrue(runs.last().strike)
    }

    @Test fun labelsPreserveFormattingWithoutChangingMeaning() {
        val label = "1. **Option**\n`foo_bar` &amp; _note_"
        val runs = inlineText(label)
        assertEquals("1. Option\nfoo_bar & note", runs.plain())
        assertTrue(runs.any { it.bold })
        assertTrue(runs.any { it.code })
        assertTrue(runs.last().italic)
        assertEquals("", inlineText("").plain())
    }

    @Test fun referenceLinksEscapesAndLiteralHtml() {
        val blocks = replyBlocks("**[source][ref]** and ``a`b``\n\n[ref]: https://example.org/path")
        val runs = (blocks.single() as ReplyBlock.Text).runs
        assertEquals("https://example.org/path", runs.first().link)
        assertTrue(runs.first().bold)
        assertEquals(InlineText("a`b", code = true), runs.last())
        assertEquals("a\nb", inlineText("a<br/>b").plain())
        assertEquals("alt", inlineText("![alt](https://example.org/private.png)").plain())
        assertEquals(ReplyBlock.Code("html", "<script>x()</script>"), replyBlocks("<script>x()</script>").single())
    }

    @Test fun tableCellBreaksAndMissingValues() {
        val table = replyBlocks("a|b|c\n-|-|-\n`x`<br>y|z").single() as ReplyBlock.Grid
        assertEquals(listOf("x\ny", "z", ""), table.rows.last().map { it.plain() })
        assertTrue(table.rows.last().first().first().code)
    }

    @Test fun streamingAndClosedFencesDoNotLeakStyle() {
        val code = (1..180).joinToString("\n") { "    echo 'case $it | **raw**'" }
        val prefix = "```bash\n$code"
        assertEquals(ReplyBlock.Code("bash", code), replyBlocks(prefix).single())
        val blocks = replyBlocks(prefix + "\n```\n\n**Done**")
        assertEquals(ReplyBlock.Code("bash", code), blocks.first())
        assertEquals(InlineText("Done", bold = true), (blocks.last() as ReplyBlock.Text).runs.single())
    }
}
