package com.srstack.srcode

import android.app.AlertDialog
import android.content.Intent
import android.graphics.Color
import android.net.Uri
import android.view.Gravity
import android.widget.LinearLayout

// Both entry points use the same session snapshot. Never look up a row by
// position after a poll, as a reply may have moved it to another position.
internal fun MainActivity.sessionActions(
    server: ServerConfig,
    item: SessionItem,
    inChat: Boolean,
    onChanged: (deleted: Boolean) -> Unit,
) {
    val api = ApiClient(server)
    val name = sessionTitle(item)
    fun runAction(delete: Boolean = false, change: () -> Unit) {
        background(change, { onChanged(delete) }, ::chatError)
    }

    fun confirmDelete() {
        val prompt = AlertDialog.Builder(this)
            .setTitle("Delete session?")
            .setMessage("$name\n${item.cwd}\n\nThis stops any active turn and permanently deletes this session and its subagent transcripts.")
            .setNegativeButton("Cancel", null)
            .setPositiveButton("Delete") { _, _ -> runAction(delete = true) { api.deleteSession(item.id) } }
            .show()
        prompt.getButton(AlertDialog.BUTTON_POSITIVE).setTextColor(color(R.color.danger))
    }

    sheet("Session options") { dialog ->
        addView(label(name, 16f, ink, true))
        space(6)
        addView(label(item.cwd, 14f, muted).apply { setTextIsSelectable(true) })
        space(12)
        fun LinearLayout.option(title: String, danger: Boolean = false, click: () -> Unit) {
            addView(action(title, false) { dialog.dismiss(); click() }.apply {
                gravity = Gravity.START or Gravity.CENTER_VERTICAL
                background = ripple(Color.TRANSPARENT)
                setPadding(dp(4), 0, dp(4), 0)
                setTextColor(if (danger) color(R.color.danger) else ink)
            })
        }
        if (!item.subagent) option(if (item.archived) "Restore session" else "Archive session") {
            toggleArchive(item)
        }
        if (item.unread) option("Mark as read") { runAction { api.markRead(item.id, item.unreadAt) } }
        if (!item.readOnly) {
            option(if (item.autoApprove) "Ask before tool calls" else "Auto-approve tool calls") {
                runAction { api.autoApprove(item.id, !item.autoApprove) }
            }
        }
        if (inChat) {
            option("Open session in browser") {
                val url = Uri.parse(server.url + "/#/s/" + Uri.encode(item.id))
                try { startActivity(Intent(Intent.ACTION_VIEW, url)) }
                catch (_: android.content.ActivityNotFoundException) { toast("No browser installed") }
            }
            option("Refresh") { onChanged(false) }
        }
        if (!item.readOnly) {
            addView(android.view.View(context).apply { setBackgroundColor(edge) }, MATCH, dp(1))
            option("Delete session…", danger = true) {
                if (sendStatus(item.id) != null) toast("Wait for the message to finish sending") else confirmDelete()
            }
            // Bind Stop to the turn observed at menu open, even if a new
            // turn starts before the user taps it.
            fun stop(turn: String) {
                if (turn.isNotBlank()) option("Stop current turn", danger = true) {
                    runAction { api.stop(item.id, turn) }
                }
            }
            if (item.activeTurn.isNotBlank()) stop(item.activeTurn)
            else if (item.running || item.review) {
                background({ api.sessionInfo(item.id).activeTurn }, { turn ->
                    if (dialog.isShowing) stop(turn)
                }, { if (dialog.isShowing) toast(it.message ?: "Unable to check active turn") })
            }
        }
    }
}
