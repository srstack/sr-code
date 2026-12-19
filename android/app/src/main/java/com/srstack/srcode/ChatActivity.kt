package com.srstack.srcode

import android.app.Activity
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView

class ChatActivity : Activity() {
    private lateinit var store: ServerStore
    private lateinit var server: ServerConfig
    private lateinit var sessionId: String
    private lateinit var title: TextView
    private lateinit var transcript: LinearLayout
    private lateinit var interactions: LinearLayout
    private lateinit var input: EditText
    private lateinit var send: android.widget.Button
    private val handler = Handler(Looper.getMainLooper())
    private var loading = false
    private var transcriptHash = 0
    private var interactionHash = 0
    private val poller = object : Runnable {
        override fun run() {
            load()
            handler.postDelayed(this, 5000)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = ServerStore(this)
        server = store.get(intent.getStringExtra("server_id").orEmpty()) ?: run {
            finish()
            return
        }
        sessionId = intent.getStringExtra("session_id").orEmpty()
        val root = vertical()
        title = label(sessionId.take(12), 18f)
        root.addView(title)
        interactions = vertical().apply { setPadding(0, 0, 0, 0) }
        root.addView(interactions)
        transcript = vertical().apply { setPadding(0, 0, 0, 0) }
        val scroll = ScrollView(this).apply {
            addView(transcript)
        }
        root.addView(scroll, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f))
        input = input("Message", multiline = true)
        root.addView(input)
        send = action("Send") { sendMessage() }
        root.addView(send)
        setContentView(root)
    }

    override fun onResume() {
        super.onResume()
        handler.post(poller)
    }

    override fun onPause() {
        handler.removeCallbacks(poller)
        super.onPause()
    }

    private fun load() {
        if (loading) return
        loading = true
        val api = ApiClient(server)
        background({
            val turns = api.transcript(sessionId)
            val pending = api.interactions(sessionId)
            turns to pending
        }, { (turns, pending) ->
            loading = false
            if (turns.hashCode() != transcriptHash) {
                transcriptHash = turns.hashCode()
                renderTranscript(turns)
            }
            if (pending.hashCode() != interactionHash) {
                interactionHash = pending.hashCode()
                renderInteractions(pending)
            }
        }, { error ->
            loading = false
            handleApiError(error, server, store) { load() }
        })
    }

    private fun renderTranscript(turns: List<TurnItem>) {
        transcript.removeAllViews()
        if (turns.isEmpty()) {
            transcript.addView(label("No messages yet"))
            return
        }
        turns.forEach { turn ->
            val role = if (turn.role == "user") "You" else "Assistant"
            transcript.addView(label(role, 13f))
            if (turn.content.isNotBlank()) {
                transcript.addView(message(turn.content))
            }
            turn.parts.forEach { part ->
                val text = when {
                    part.type == "text" -> part.content
                    part.toolName.isNotBlank() -> listOf(
                        part.toolName,
                        part.toolCommand,
                        part.toolDetail,
                    ).filter { it.isNotBlank() }.joinToString("\n")
                    part.content.isNotBlank() -> part.type + "\n" + part.content
                    else -> ""
                }
                if (text.isNotBlank()) transcript.addView(message(text))
            }
        }
    }

    private fun message(value: String): TextView = label(value, 16f).apply {
        setTextIsSelectable(true)
        setPadding(dp(10), dp(8), dp(10), dp(8))
    }

    private fun renderInteractions(pending: List<PendingInteraction>) {
        interactions.removeAllViews()
        pending.forEach { item ->
            interactions.addView(label(item.toolName, 17f))
            if (item.toolInput.isNotBlank()) {
                interactions.addView(message(truncated(item.toolInput, 2000)))
            }
            val buttons = horizontal()
            buttons.addWeighted(action("Allow") { respond(item, allow = true, sessionScope = false) })
            buttons.addWeighted(action("Deny") { respond(item, allow = false, sessionScope = false) })
            if (item.allowAlways) {
                buttons.addWeighted(action("Allow always") { respond(item, allow = true, sessionScope = true) })
            }
            interactions.addView(buttons)
        }
    }

    private fun respond(item: PendingInteraction, allow: Boolean, sessionScope: Boolean) {
        background({
            ApiClient(server).respond(item.id, allow, sessionScope)
        }, {
            load()
        }, { error ->
            handleApiError(error, server, store) { respond(item, allow, sessionScope) }
        })
    }

    private fun sendMessage() {
        val text = input.text.toString().trim()
        if (text.isEmpty()) {
            input.error = "Message is required"
            return
        }
        send.isEnabled = false
        background({
            ApiClient(server).send(sessionId, text)
        }, {
            input.text.clear()
            send.isEnabled = true
            load()
        }, { error ->
            send.isEnabled = true
            handleApiError(error, server, store) { sendMessage() }
        })
    }
}
