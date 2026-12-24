package com.srstack.srcode

import android.app.Activity
import android.app.AlertDialog
import android.app.Dialog
import android.widget.LinearLayout

internal fun Activity.messageQueue(state: Delivery, change: (String, Boolean) -> Unit): Dialog =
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
                change(first.id, true)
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
            val remove = action("Remove from queue", false) {
                AlertDialog.Builder(this@messageQueue)
                    .setTitle("Remove this message?")
                    .setMessage(truncated(item.displayText(), 180))
                    .setNegativeButton("Cancel", null)
                    .setPositiveButton("Remove") { _, _ ->
                        dialog.dismiss()
                        change(item.id, false)
                    }.show()
            }
            addView(remove)
            space(14)
        }
    }
