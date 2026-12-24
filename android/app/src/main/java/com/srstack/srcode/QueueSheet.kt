package com.srstack.srcode

import android.app.Activity
import android.app.AlertDialog
import android.app.Dialog
import android.widget.LinearLayout

internal fun Activity.messageQueue(state: Delivery, change: (String, QueueAction, String) -> Unit): Dialog =
    sheet(state.caption) { dialog ->
        fun LinearLayout.message(title: String, text: String) {
            addView(label(title, 14f, muted, true))
            space(6)
            addView(label(text, 16f).apply {
                setLineSpacing(0f, 1.3f)
                setTextIsSelectable(true)
            })
            space(12)
        }
        if (state.resumable) {
            val first = state.items.first()
            val warning = if (first.unconfirmed) {
                "Delivery unconfirmed. Check the conversation first. Retrying may send the first message twice."
            } else "Resume to send the waiting messages in order. Your current draft stays in the input."
            addView(label(warning, 15f, if (first.unconfirmed) color(R.color.amber) else muted))
            space(12)
            addView(action(if (first.unconfirmed) "Retry and resume" else "Resume queue") {
                dialog.dismiss()
                change(first.id, QueueAction.Resume, "")
            })
            space(18)
        }
        if (state.active.isNotEmpty() && state.prompt.isNotBlank()) {
            message("In progress", messageText(state.prompt))
        }
        for ((index, item) in state.items.withIndex()) {
            addView(dividerLine(), MATCH, 1)
            space(14)
            val model = if (item.model.isBlank()) "" else " · " + item.model
            message("Message " + (index + 1) + model, item.displayText())
            val options = state.actionsFor(item)
            fun applyAction(action: QueueAction, text: String = "") {
                dialog.dismiss()
                change(item.id, action, text)
            }
            if (item.unconfirmed) addView(label("Check delivery before retrying.", 14f, color(R.color.amber)))
            addView(horizontal().apply {
                if (QueueAction.Insert in options) stretch(action("Insert", false) { applyAction(QueueAction.Insert) })
                if (QueueAction.Next in options) stretch(action("Send next", false) { applyAction(QueueAction.Next) })
                addView(action("•••", false) {
                    sheet("Message " + (index + 1)) { more ->
                        if (QueueAction.Edit in options) addView(action("Edit message", false) {
                            more.dismiss()
                            val (body, files) = splitUploads(item.text)
                            val editor = input("Message", multiline = true).apply { setText(body); setSelection(body.length) }
                            AlertDialog.Builder(this@messageQueue)
                                .setTitle("Edit queued message")
                                .setMessage(files.takeIf { it.isNotEmpty() }?.joinToString(" · ") { "📎 " + it.name })
                                .setView(editor)
                                .setNegativeButton("Cancel", null)
                                .setPositiveButton("Save") { _, _ ->
                                    val next = editor.text.toString()
                                    if (next.isNotBlank() || files.isNotEmpty()) applyAction(QueueAction.Edit, next)
                                    else toast("A queued message cannot be empty")
                                }.show()
                        })
                        addView(action("Remove from queue", false) {
                            more.dismiss()
                            AlertDialog.Builder(this@messageQueue)
                                .setTitle("Remove this message?")
                                .setMessage(truncated(item.displayText(), 180))
                                .setNegativeButton("Cancel", null)
                                .setPositiveButton("Remove") { _, _ -> applyAction(QueueAction.Remove) }.show()
                        })
                    }
                }.apply { contentDescription = "Message options" })
            })
            space(14)
        }
    }
