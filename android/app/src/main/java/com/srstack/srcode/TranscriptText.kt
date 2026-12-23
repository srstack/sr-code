package com.srstack.srcode

import android.app.Activity
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Intent
import android.graphics.Color
import android.graphics.text.LineBreaker
import android.graphics.Typeface
import android.net.Uri
import android.os.Build
import android.text.Layout
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.TextPaint
import android.text.method.LinkMovementMethod
import android.text.style.ClickableSpan
import android.text.style.ForegroundColorSpan
import android.text.style.RelativeSizeSpan
import android.text.style.StrikethroughSpan
import android.text.style.StyleSpan
import android.text.style.TypefaceSpan
import android.view.Gravity
import android.view.View
import android.widget.HorizontalScrollView
import android.widget.TableLayout
import android.widget.TableRow
import android.widget.TextView

private fun SpannableStringBuilder.style(start: Int, span: Any, end: Int = length) {
    if (start < end) setSpan(span, start, end, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
}

internal fun Activity.richText(runs: List<InlineText>, size: Float, strong: Boolean = false, interactive: Boolean = true): TextView {
    val body = SpannableStringBuilder()
    var linked = false
    for (piece in runs) {
        val from = body.length
        body.append(piece.text)
        if (piece.code) {
            body.style(from, TypefaceSpan("monospace"))
            body.style(from, RelativeSizeSpan(.88f))
            if (piece.link == null) body.style(from, ForegroundColorSpan(color(R.color.inline_code)))
        }
        if (piece.bold) body.style(from, StyleSpan(Typeface.BOLD))
        if (piece.italic) body.style(from, StyleSpan(Typeface.ITALIC))
        if (piece.strike) body.style(from, StrikethroughSpan())
        if (!interactive) continue
        val link = piece.link ?: continue
        linked = true
        body.style(from, object : ClickableSpan() {
            override fun updateDrawState(ds: TextPaint) {
                ds.color = accent
                ds.isUnderlineText = true
            }

            override fun onClick(widget: View) {
                val uri = Uri.parse(link)
                if (uri.host.isNullOrEmpty() || uri.scheme !in setOf("http", "https")) return
                runCatching { startActivity(Intent(Intent.ACTION_VIEW, uri).addCategory(Intent.CATEGORY_BROWSABLE)) }
                    .onFailure { toast("Unable to open link") }
            }
        })
    }
    return label("", size).apply {
        if (strong) typeface = Typeface.DEFAULT_BOLD
        includeFontPadding = true
        setLineSpacing(0f, if (strong) 1.25f else 1.42f)
        if (Build.VERSION.SDK_INT >= 29) breakStrategy = LineBreaker.BREAK_STRATEGY_SIMPLE
        hyphenationFrequency = Layout.HYPHENATION_FREQUENCY_NONE
        setTextIsSelectable(interactive)
        text = body
        if (linked) movementMethod = LinkMovementMethod.getInstance()
    }
}

private fun Activity.prose(block: ReplyBlock.Text): View {
    val size = when (block.level) {
        0 -> 17f
        1 -> 23f
        2 -> 20f
        else -> 18f
    }
    return richText(block.runs, size, block.level != 0)
}

private fun Activity.grid(block: ReplyBlock.Grid): View {
    val table = TableLayout(this).apply { isStretchAllColumns = true }
    val desired = IntArray(block.alignment.size)
    val columns = List(desired.size) { mutableListOf<TableRow.LayoutParams>() }
    for ((index, cells) in block.rows.withIndex()) {
        if (index > 0) table.addView(View(this).apply { setBackgroundColor(edge) }, MATCH, dp(1))
        table.addView(TableRow(this).apply {
            setBackgroundColor(when {
                index == 0 -> soft
                index % 2 == 0 -> color(R.color.canvas)
                else -> paper
            })
            for ((column, cell) in cells.withIndex()) {
                val align = when (block.alignment[column]) {
                    1 -> Gravity.END
                    0 -> Gravity.CENTER_HORIZONTAL
                    else -> Gravity.START
                }
                // Break long two-part column labels at the space before splitting a word.
                val label = cell.singleOrNull()
                val heading = index == 0 && cells.size >= 4 && label != null && !label.code &&
                    label.text.length >= 9 && label.text.count { it == ' ' } == 1
                val display = if (heading) listOf(label.copy(text = label.text.replace(' ', '\n'))) else cell
                val view = richText(display, 14f, index == 0).apply {
                    gravity = Gravity.CENTER_VERTICAL or align
                    setLineSpacing(0f, 1.28f)
                    val inset = dp(if (cells.size < 4) 12 else 9)
                    setPadding(inset, dp(13), inset, dp(13))
                }
                val width = kotlin.math.ceil(Layout.getDesiredWidth(view.text, view.paint)).toInt()
                desired[column] = maxOf(desired[column], width + view.paddingLeft + view.paddingRight)
                val params = TableRow.LayoutParams(WRAP, MATCH)
                columns[column].add(params)
                addView(view, params)
            }
        })
    }
    val wrapAt = dp(88)
    return object : HorizontalScrollView(this) {
        override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
            val space = MeasureSpec.getSize(widthMeasureSpec) - paddingLeft - paddingRight
            val widths = tableWidths(desired, space, wrapAt)
            for (column in columns.indices) {
                for (params in columns[column]) params.width = widths[column]
            }
            super.onMeasure(widthMeasureSpec, heightMeasureSpec)
        }
    }.apply {
        isFillViewport = true
        background = round(paper, 12, edge)
        clipToOutline = true
        setPadding(dp(1), dp(1), dp(1), dp(1))
        addView(table, WRAP, WRAP)
    }
}

private val syntax = Regex("""//.*|#.*|"[^"\n]*"|'[^'\n]*'|\b(?:as|async|await|break|case|catch|class|const|continue|def|default|else|enum|false|for|from|fun|func|function|go|if|import|in|interface|let|map|new|nil|null|package|private|public|return|select|static|struct|switch|throw|true|try|type|val|var|void|while|yield)\b|\b\d+(?:\.\d+)?\b""")

private fun prettyCode(value: String, language: String): CharSequence {
    val result = SpannableStringBuilder(value)
    val diff = language == "diff" || language == "patch"
    val highlight = !diff && language.isNotEmpty() && language !in listOf("text", "output", "log")
    var offset = 0
    for (line in value.lineSequence()) {
        val tint = when {
            !highlight && line.startsWith("+") -> 0xff83e6b4
            !highlight && line.startsWith("-") -> 0xffffa6ac
            !highlight && line.startsWith("@@") -> 0xff94c9ff
            else -> null
        }
        if (tint != null) result.style(offset, ForegroundColorSpan(tint.toInt()), offset + line.length)
        else if (highlight && line.length < 4096) {
            for (match in syntax.findAll(line)) {
                val color = when (match.value.first()) {
                    '#', '/' -> 0xffa4b5cc
                    '"', '\'' -> 0xff9be4bc
                    in '0'..'9' -> 0xffffcf8c
                    else -> 0xffbcb1ff
                }
                result.style(offset + match.range.first, ForegroundColorSpan(color.toInt()), offset + match.range.last + 1)
            }
        }
        if (result.length > 120000 && offset > 120000) break
        offset += line.length + 1
    }
    return result
}

internal fun Activity.codePanel(
    value: String,
    language: String,
    wrapped: Boolean = true,
    onWrap: (Boolean) -> Unit = {},
): View {
    val panel = vertical().apply {
        background = round(0xff182335.toInt(), 13)
        clipToOutline = true
    }
    val hint = 0xffc2d1ea.toInt()
    val code = label("", 15f, 0xffeef3ff.toInt()).apply {
        typeface = Typeface.MONOSPACE
        includeFontPadding = true
        setLineSpacing(0f, 1.45f)
        setPadding(dp(16), dp(16), dp(16), dp(18))
        setTextIsSelectable(true)
        textDirection = View.TEXT_DIRECTION_LTR
        if (Build.VERSION.SDK_INT >= 29) breakStrategy = LineBreaker.BREAK_STRATEGY_SIMPLE
        hyphenationFrequency = Layout.HYPHENATION_FREQUENCY_NONE
        text = prettyCode(value, language.lowercase())
    }
    val scroll = HorizontalScrollView(this).apply {
        isFillViewport = true
        addView(code, WRAP, WRAP)
    }
    fun wrap(enabled: Boolean) {
        if (enabled) {
            scroll.removeView(code)
            panel.removeView(scroll)
            panel.addView(code, MATCH, WRAP)
        } else {
            panel.removeView(code)
            scroll.addView(code, WRAP, WRAP)
            panel.addView(scroll, MATCH, WRAP)
        }
    }
    panel.addView(horizontal().apply {
        background = round(0xff233249.toInt(), 13).apply {
            val radius = dp(13).toFloat()
            cornerRadii = floatArrayOf(radius, radius, radius, radius, 0f, 0f, 0f, 0f)
        }
        setPadding(dp(14), 0, dp(4), 0)
        stretch(label(language.ifBlank { "Code" }, 13f, hint, true).single())
        addView(label("Wrap", 13f, hint, true).apply {
            gravity = Gravity.CENTER
            background = ripple(Color.TRANSPARENT, 8)
            setPadding(dp(12), 0, dp(12), 0)
            minHeight = dp(44)
            fun update(enabled: Boolean) {
                isSelected = enabled
                setTextColor(if (enabled) Color.WHITE else hint)
                text = if (enabled) "Unwrap" else "Wrap"
                contentDescription = if (enabled) "Unwrap code" else "Wrap code"
            }
            update(wrapped)
            setOnClickListener {
                val enabled = !isSelected
                update(enabled)
                wrap(enabled)
                onWrap(enabled)
            }
        })
        addView(iconAction(R.drawable.ic_copy, "Copy code") {
            getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("Code", value))
            toast("Code copied")
        }.apply {
            setColorFilter(hint)
            background = ripple(Color.TRANSPARENT, 10)
            setPadding(dp(12), dp(12), dp(12), dp(12))
        }, dp(44), dp(44))
    })
    panel.addView(scroll, MATCH, WRAP)
    if (wrapped) wrap(true)
    return panel
}

internal fun Activity.replyView(source: String, unwrapped: MutableSet<Int> = mutableSetOf()): View {
    var codeIndex = 0
    fun render(blocks: List<ReplyBlock>, depth: Int): View = vertical().apply {
        var previous: ReplyBlock? = null
        for (block in blocks) {
            if (previous != null) {
                space(when {
                    block is ReplyBlock.Text && block.level > 0 -> 26
                    block is ReplyBlock.Group && previous is ReplyBlock.Group -> 12
                    depth > 0 -> 12
                    else -> 17
                })
            }
            val child = when (block) {
                is ReplyBlock.Text -> prose(block)
                is ReplyBlock.Code -> {
                    val position = codeIndex++
                    codePanel(block.body, block.language, position !in unwrapped) { enabled ->
                        if (enabled) unwrapped.remove(position) else unwrapped.add(position)
                    }
                }
                is ReplyBlock.Grid -> grid(block)
                ReplyBlock.Rule -> View(context).apply { setBackgroundColor(edge) }.also {
                    it.minimumHeight = dp(1)
                }
                is ReplyBlock.Group -> horizontal().apply {
                    gravity = Gravity.TOP
                    if (depth < 4) {
                        if (block.marker == ">") {
                            addView(View(context).apply { background = round(accent, 2) }, dp(3), MATCH)
                            space(11)
                        } else {
                            addView(label(block.marker, 16f, accent, true).apply {
                                minWidth = dp(22)
                                maxWidth = dp(64)
                                setPadding(0, 0, dp(6), 0)
                            })
                        }
                    }
                    stretch(render(block.blocks, depth + 1))
                }
            }
            addView(child, MATCH, WRAP)
            previous = block
        }
    }
    return render(replyBlocks(source), 0)
}
