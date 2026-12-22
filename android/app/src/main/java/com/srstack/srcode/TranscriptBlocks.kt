package com.srstack.srcode

import org.commonmark.ext.gfm.strikethrough.Strikethrough
import org.commonmark.ext.gfm.strikethrough.StrikethroughExtension
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.ext.gfm.tables.TableCell
import org.commonmark.ext.gfm.tables.TablesExtension
import org.commonmark.ext.task.list.items.TaskListItemMarker
import org.commonmark.ext.task.list.items.TaskListItemsExtension
import org.commonmark.node.*
import org.commonmark.parser.IncludeSourceSpans
import org.commonmark.parser.Parser

// Parse once per reply. Only native views consume these values. No HTML
// renderer, network image loader or file resolver is involved.
internal sealed interface ReplyBlock {
    data class Text(val runs: List<InlineText>, val level: Int = 0) : ReplyBlock {
        constructor(body: String, level: Int = 0) : this(listOf(InlineText(body)), level)
    }
    data class Code(val language: String, val body: String) : ReplyBlock
    data class Grid(val rows: List<List<List<InlineText>>>, val alignment: List<Int>) : ReplyBlock
    data class Group(val marker: String, val blocks: List<ReplyBlock>) : ReplyBlock
    data object Rule : ReplyBlock
}

internal data class InlineText(
    val text: String,
    val code: Boolean = false,
    val bold: Boolean = false,
    val link: String? = null,
    val italic: Boolean = false,
    val strike: Boolean = false,
)

private val parser = Parser.builder()
    .extensions(listOf(TablesExtension.create(), StrikethroughExtension.create(), TaskListItemsExtension.create()))
    .includeSourceSpans(IncludeSourceSpans.BLOCKS)
    .maxOpenBlockParsers(24)
    .maxInlineNesting(32)
    .build()

private fun Node.children() = generateSequence(firstChild) { it.next }
private val lineBreak = Regex("<br\\s*/?>", RegexOption.IGNORE_CASE)

private fun Node.runs(): List<InlineText> = buildList {
    fun collect(node: Node, style: InlineText) {
        when (node) {
            is Text -> add(style.copy(text = node.literal))
            is Code -> add(style.copy(text = node.literal, code = true))
            is HardLineBreak, is SoftLineBreak -> add(style.copy(text = "\n"))
            is HtmlInline -> add(style.copy(text = if (lineBreak.matches(node.literal)) "\n" else node.literal))
            else -> {
                val nested = when (node) {
                    is StrongEmphasis -> style.copy(bold = true)
                    is Emphasis -> style.copy(italic = true)
                    is Strikethrough -> style.copy(strike = true)
                    is Link -> style.copy(link = node.destination.takeIf {
                        it.startsWith("https://") || it.startsWith("http://")
                    })
                    is Image -> style.copy(italic = true, link = null)
                    else -> style
                }
                if (node is Image && node.firstChild == null) add(nested.copy(text = "Image"))
                node.children().forEach { collect(it, nested) }
            }
        }
    }
    collect(this@runs, InlineText(""))
}

// Keep leading numbers and list markers in UI labels. This also preserves
// intentional newlines in question descriptions and command previews.
private val labelParser = Parser.builder()
    .enabledBlockTypes(emptySet())
    .extensions(listOf(StrikethroughExtension.create()))
    .maxInlineNesting(32)
    .build()

internal fun inlineText(text: String): List<InlineText> = buildList {
    for (paragraph in labelParser.parse(text).children()) {
        if (isNotEmpty()) add(InlineText("\n\n"))
        addAll(paragraph.runs())
    }
}

internal fun List<InlineText>.plain() = joinToString("") { it.text }

// Some agents omit GFM's required escape for pipes inside table code spans.
// Repair only recognized tables, never source code or ordinary paragraphs.
private val inlineCode = Regex("`[^`\\n]+`")
private val barePipe = Regex("(?<!\\\\)\\|")
private fun TableBlock.tableBlocks(source: String): List<ReplyBlock> {
    var changed = false
    val lines = sourceSpans.map { span ->
        val line = source.substring(span.inputIndex, span.inputIndex + span.length)
        inlineCode.replace(line) { match ->
            val escaped = barePipe.replace(match.value) { "\\|" }
            if (escaped != match.value) changed = true
            escaped
        }
    }
    // A paragraph immediately following the last row is a lazy continuation
    // in GFM. Agents frequently omit that blank line before their conclusion.
    val end = lines.indexOfFirst { '|' !in it }.takeIf { it >= 2 } ?: lines.size
    val table = if (changed || end < lines.size) {
        parser.parse(lines.take(end).joinToString("\n")).firstChild as? TableBlock ?: this
    } else this
    val result = listOf(table.grid())
    if (end == lines.size) return result
    val tail = parser.parse(lines.drop(end).joinToString("\n"))
    return result + ReplyBlock.Text(tail.runs())
}

private fun TableBlock.grid(): ReplyBlock.Grid {
    val rows = children().flatMap { it.children() }.map { row ->
        row.children().filterIsInstance<TableCell>().toList()
    }.toList()
    val alignment = rows.first().map {
        when (it.alignment) {
            TableCell.Alignment.RIGHT -> 1
            TableCell.Alignment.CENTER -> 0
            else -> -1
        }
    }
    return ReplyBlock.Grid(rows.map { cells -> cells.map { it.runs() } }, alignment)
}

internal fun replyBlocks(source: String): List<ReplyBlock> {
    fun blocks(parent: Node): List<ReplyBlock> = buildList {
        for (node in parent.children()) when (node) {
            is Heading -> add(ReplyBlock.Text(node.runs(), node.level))
            is Paragraph -> add(ReplyBlock.Text(node.runs()))
            is ThematicBreak -> add(ReplyBlock.Rule)
            is BlockQuote -> add(ReplyBlock.Group(">", blocks(node)))
            is ListBlock -> {
                var number = (node as? OrderedList)?.markerStartNumber ?: 1
                for (item in node.children()) {
                    val task = item.firstChild as? TaskListItemMarker
                    val marker = when {
                        task != null -> if (task.isChecked) "☑" else "☐"
                        node is OrderedList -> "${number++}${node.markerDelimiter}"
                        else -> "•"
                    }
                    add(ReplyBlock.Group(marker, blocks(item)))
                }
            }
            is FencedCodeBlock -> {
                val language = node.info.trim().substringBefore(' ').substringBefore('\t')
                val body = if (node.closingFenceLength == null && source.endsWith('\n')) node.literal
                    else node.literal.removeSuffix("\n")
                add(ReplyBlock.Code(language, body))
            }
            is IndentedCodeBlock -> add(ReplyBlock.Code("", node.literal.removeSuffix("\n")))
            is HtmlBlock -> add(ReplyBlock.Code("html", node.literal.trimEnd('\n')))
            is TableBlock -> addAll(node.tableBlocks(source))
        }
    }
    return blocks(parser.parse(source))
}

// Share width between columns by satisfying the shortest ones first. Long
// labels can then use what remains. If the minimums don't fit, allow panning.
internal fun tableWidths(preferred: IntArray, available: Int, wrapAt: Int): IntArray {
    val widths = IntArray(preferred.size)
    var remaining = available
    val order = preferred.indices.sortedBy { preferred[it] }
    for ((index, column) in order.withIndex()) {
        val share = remaining / (order.size - index)
        widths[column] = preferred[column].coerceAtMost(share.coerceAtLeast(wrapAt))
        remaining -= widths[column]
    }
    return widths
}
