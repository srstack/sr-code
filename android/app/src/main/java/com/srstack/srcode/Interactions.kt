package com.srstack.srcode

import android.app.Activity
import android.app.Dialog
import android.text.InputType
import android.view.View
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONArray
import org.json.JSONObject

fun Activity.review(item: PendingInteraction, backend: String, respond: (JSONObject) -> Unit): Dialog {
    val ask = item.toolName == "AskUserQuestion"
    val input = runCatching { JSONObject(item.toolInput) }.getOrNull()
    val questions = input?.optJSONArray("questions")
    return sheet(if (ask) "Reply needed" else "Approval required") { dialog ->
        fun submit(body: JSONObject) {
            dialog.dismiss()
            respond(body)
        }
        val nativeQuestion = ask && item.options.isNotEmpty() && item.options.all {
            it.kind == "allow_once" || it.kind == "reject_once"
        }
        if (ask && item.options.isEmpty() && questions != null && questions.length() > 0) {
            input.optString("message").takeIf { it.isNotBlank() }?.let { addView(replyView(it)); space(14) }
            val fields = List(questions.length()) { questionField(this, questions.getJSONObject(it)) }
            addView(action("Submit answers") {
                val answers = JSONObject()
                val values = JSONObject()
                for (field in fields) {
                    val selected = field.read()
                    if (selected.isEmpty()) {
                        if (field.question.optBoolean("optional")) continue
                        toast("Answer all required questions")
                        field.title.requestFocus()
                        return@action
                    }
                    answers.put(field.question.getString("question"), selected.joinToString(", ") { it.first })
                    if (!field.question.isNull("id")) {
                        values.put(field.question.getString("id"), JSONArray(selected.map { it.second }))
                    }
                }
                submit(JSONObject().put("behavior", "allow").put("answers", answers).put("values", values))
            })
            space(8)
            addView(action("Skip", false) { submit(JSONObject().put("behavior", "deny")) })
            return@sheet
        }
        if (nativeQuestion) {
            val raw = input?.optJSONObject("input") ?: input
            val title = input?.optString("message").orEmpty().ifBlank { raw?.optString("question").orEmpty() }
                .ifBlank { raw?.optJSONArray("questions")?.optJSONObject(0)?.optString("question").orEmpty() }
            addView(richText(inlineText(title.ifBlank { "Choose an option" }), 17f, true))
        } else {
            addView(label(item.toolName, 16f, accent, true))
            space(10)
            val detail = input?.toString(2)?.replace("\\/", "/") ?: item.toolInput
            if (detail.isNotBlank()) addView(codePanel(detail, if (input == null) "Input" else "json", wrapped = true))
        }
        space(12)
        val options = item.options.toMutableList()
        if (options.isEmpty() && !ask) {
            options.add(PermissionOption("", "Allow once", "allow_once"))
            if (item.allowAlways) options.add(PermissionOption("", when (backend) {
                "codex" -> "Allow for session"
                "opencode2" -> "Allow for project"
                else -> "Allow always"
            }, "allow_always"))
        }
        if (options.none { it.kind.startsWith("reject_") }) {
            options.add(PermissionOption("", if (ask) "Skip" else "Deny", "reject_once"))
        }
        for (option in options) {
            val allow = option.kind == "allow_once" || option.kind == "allow_always"
            addView(action(option.name.ifBlank { option.id }, !ask && option.kind == "allow_once") {
                val body = JSONObject().put("behavior", if (allow) "allow" else "deny")
                    .put("scope", if (option.kind == "allow_always") "session" else "once")
                if (option.id.isNotEmpty()) body.put("option_id", option.id)
                submit(body)
            }.apply { if (!allow) setTextColor(color(R.color.danger)) })
            space(8)
        }
    }
}

private data class QuestionField(val question: JSONObject, val title: TextView, val read: () -> List<Pair<String, String>>)

private fun Activity.questionField(parent: LinearLayout, q: JSONObject): QuestionField {
    val options = q.optJSONArray("options") ?: JSONArray()
    val multi = q.optBoolean("multiSelect")
    val multipleLines = q.optBoolean("multiline")
    val selected = sortedSetOf<Int>()
    val buttons = mutableListOf<LinearLayout>()
    val title = richText(inlineText(q.optString("question")), 17f, true)
    parent.addView(title)
    if (multi || q.optBoolean("optional")) {
        parent.addView(label(listOfNotNull(if (multi) "Select all that apply" else null,
            if (q.optBoolean("optional")) "Optional" else null).joinToString(" · "), 13f, muted))
    }
    val custom = if (q.optBoolean("custom", true) || options.length() == 0) {
        input(q.optString("placeholder").ifBlank { "Your answer" }, multipleLines).apply {
            if (q.optBoolean("secret")) inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
            if (multipleLines) setText(q.optString("prefill"))
        }
    } else null
    fun repaint() {
        buttons.forEachIndexed { i, view ->
            view.isSelected = i in selected
            view.background = ripple(if (view.isSelected) soft else paper, 12, if (view.isSelected) accent else edge)
            (view.getChildAt(0) as TextView).setTextColor(if (view.isSelected) accent else ink)
        }
    }
    for (i in 0 until options.length()) {
        val opt = options.getJSONObject(i)
        val button = vertical(14, 12).apply {
            addView(richText(inlineText(opt.optString("label")), 16f, true, interactive = false))
            for (key in listOf("description", "preview")) {
                val text = opt.optString(key)
                if (text.isBlank()) continue
                space(5)
                addView(richText(inlineText(text), 14f, interactive = false).apply {
                    setTextColor(muted)
                    setLineSpacing(0f, 1.24f)
                })
            }
            setOnClickListener {
                val remove = i in selected
                if (!multi) selected.clear()
                if (remove) selected.remove(i) else selected.add(i)
                custom?.text?.clear()
                repaint()
            }
        }
        buttons.add(button)
        parent.space(8)
        parent.addView(button)
    }
    repaint()
    if (custom != null) {
        parent.space(8)
        parent.addView(custom)
        custom.onChange { if (it.isNotBlank()) { selected.clear(); repaint() } }
    }
    parent.space(16)
    return QuestionField(q, title) {
        val typed = custom?.text?.toString().orEmpty().let { if (multipleLines) it else it.trim() }
        if (typed.isNotEmpty()) listOf(typed to typed) else selected.map {
            val opt = options.getJSONObject(it)
            val label = opt.getString("label")
            label to if (opt.isNull("value")) label else opt.getString("value")
        }
    }
}
