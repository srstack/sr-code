package com.srstack.srcode

import android.app.Activity
import android.graphics.Typeface
import android.text.SpannableStringBuilder
import android.text.Spanned
import android.text.style.BackgroundColorSpan
import android.text.style.ForegroundColorSpan
import android.text.style.RelativeSizeSpan
import android.text.style.StyleSpan
import android.text.style.TypefaceSpan

private val inline = Regex("""`([^`]+)`|\*\*([^*]+)\*\*""")
private val heading = Regex("""^#{1,6} +""")

// Keep transcript content inert. Only highlight common Markdown and diff lines.
fun Activity.transcriptText(source: String, tool: Boolean = false): CharSequence {
    val result = SpannableStringBuilder()
    fun style(start: Int, span: Any) {
        if (start < result.length) result.setSpan(span, start, result.length, Spanned.SPAN_EXCLUSIVE_EXCLUSIVE)
    }
    var fenced = false
    for (line in source.lineSequence()) {
        if (!tool && line.startsWith("```")) {
            fenced = !fenced
            continue
        }
        if (result.isNotEmpty()) result.append('\n')
        val start = result.length
        if (tool || fenced) {
            result.append(line)
            if (fenced) {
                style(start, TypefaceSpan("monospace"))
                style(start, RelativeSizeSpan(.88f))
                style(start, BackgroundColorSpan(soft))
            }
            if (line.startsWith("+")) style(start, ForegroundColorSpan(color(R.color.green)))
            if (line.startsWith("-")) style(start, ForegroundColorSpan(color(R.color.danger)))
            continue
        }
        val body = line.replaceFirst(heading, "")
        var offset = 0
        for (match in inline.findAll(body)) {
            result.append(body.substring(offset, match.range.first))
            val from = result.length
            if (match.groups[1] != null) {
                result.append(match.groupValues[1])
                style(from, TypefaceSpan("monospace"))
                style(from, BackgroundColorSpan(soft))
            } else {
                result.append(match.groupValues[2])
                style(from, StyleSpan(Typeface.BOLD))
            }
            offset = match.range.last + 1
        }
        result.append(body.substring(offset))
        if (body != line) {
            style(start, StyleSpan(Typeface.BOLD))
            style(start, RelativeSizeSpan(1.12f))
        }
    }
    return result
}
