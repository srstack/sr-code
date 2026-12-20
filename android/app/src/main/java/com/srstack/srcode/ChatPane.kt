package com.srstack.srcode

import android.app.Activity
import android.app.Dialog
import android.content.ClipData
import android.content.ClipboardManager
import android.graphics.Color
import android.graphics.Typeface
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.*
import org.json.JSONObject

internal class ChatPane(
    private val host: MainActivity,
    private val server: ServerConfig,
    val target: Bundle,
    draft: Bundle?,
) {
    val sessionId = requireNotNull(target.getString("session_id"))
    private val api = ApiClient(server)
    private var backend = target.getString("backend").orEmpty()
    private var closed = false
    private lateinit var heading: TextView
    private lateinit var subtitle: TextView
    private lateinit var review: TextView
    private lateinit var input: EditText
    private lateinit var send: ImageView
    private lateinit var composer: LinearLayout
    private lateinit var list: ListView
    private val messages = Messages()
    private lateinit var earlier: TextView
    private lateinit var jump: TextView
    private var info: SessionItem? = null
    private var conversation = Transcript(emptyList(), "", 0)
    private var pending: PendingInteraction? = null
    private var dialog: Dialog? = null
    private var responding = false
    private var limit = 60
    private var active = false
    private var generation = 0
    private var readStamp = ""
    private val handler = Handler(Looper.getMainLooper())
    private val refresh = Runnable { load() }

    val view: View = with(host) {
        val root = vertical(14, 10)
        root.isFocusableInTouchMode = true
        heading = label(target.getString("title").orEmpty().ifBlank { sessionId.take(12) }, 17f, ink, true).single()
        subtitle = label("Connecting…", 13f, muted).single()
        root.addView(horizontal().apply {
            addView(iconAction(R.drawable.ic_back, "Back") { closeChat() })
            space(12)
            stretch(vertical().apply { addView(heading); space(3); addView(subtitle) })
            space(8)
            addView(iconAction(R.drawable.ic_more, "Session options") { options() })
        })
        earlier = action("Load earlier messages", false) { limit += 60; load() }
        earlier.visibility = View.GONE
        jump = label("↓   Latest messages", 14f, accent, true).apply {
            gravity = Gravity.CENTER
            minHeight = dp(40)
            visibility = View.GONE
            setOnClickListener { bottom() }
        }
        list = ListView(this).apply {
            divider = null
            selector = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            setPadding(0, dp(12), 0, dp(12))
            clipToPadding = false
            addHeaderView(vertical().apply { addView(earlier) }, null, false)
            adapter = messages
            setOnScrollListener(object : AbsListView.OnScrollListener {
                override fun onScrollStateChanged(view: AbsListView, state: Int) = Unit
                override fun onScroll(view: AbsListView, first: Int, count: Int, total: Int) {
                    if (first + count >= total && nearBottom(view)) {
                        jump.visibility = View.GONE
                        acknowledge()
                    }
                }
            })
        }
        root.stretch(list)
        root.addView(jump)
        review = action("", false) { pending?.let { showReview(it) } }.apply { visibility = View.GONE }
        root.addView(review)
        root.space(8)
        root.addView(attachmentRow)
        send = iconAction(R.drawable.ic_up, "Send message", true) { sendMessage() }
        input = input("Message ${agentDisplayName(backend)}", true).apply {
            maxLines = 5
            setOnFocusChangeListener(null)
            background = null
            setPadding(dp(10), dp(12), dp(4), dp(12))
            setText(draft?.getString("draft").orEmpty())
            onChange { onAttachmentChanged() }
        }
        composer = horizontal().apply {
            background = round(paper, 24, edge)
            setPadding(dp(6), dp(5), dp(6), dp(5))
            addView(pick)
            stretch(input)
            addView(send)
            visibility = if (target.getBoolean("read_only", false)) View.GONE else View.VISIBLE
        }
        root.addView(composer)
        root
    }

    fun saveDraft() = Bundle().apply {
        putString("draft", input.text.toString())
        putString("image", host.attachment?.uri?.toString())
    }

    fun resume() {
        active = true
        load()
    }

    fun pause() {
        active = false
        generation++
        handler.removeCallbacks(refresh)
    }

    fun close() {
        pause()
        closed = true
        dialog?.dismiss()
        // The picker belongs to the activity and moves with the active composer.
        composer.removeView(host.pick)
        (host.attachmentRow.parent as? ViewGroup)?.removeView(host.attachmentRow)
    }

    private fun <T> background(block: () -> T, success: (T) -> Unit, failure: (Exception) -> Unit) {
        host.background(block, { if (!closed) success(it) }, { if (!closed) failure(it) })
    }

    private fun nearBottom(view: AbsListView): Boolean = view.childCount == 0 ||
        (view.lastVisiblePosition == view.count - 1 && view.getChildAt(view.childCount - 1).bottom <= view.height + host.dp(48))

    private fun bottom() {
        jump.visibility = View.GONE
        list.post { list.setSelection(list.count - 1) }
    }

    private fun load() {
        if (!active) return
        handler.removeCallbacks(refresh)
        val ticket = ++generation
        val count = limit
        background({
            val next = api.transcript(sessionId, count)
            val requests = api.interactions(sessionId)
            val session = try { api.sessionInfo(sessionId) } catch (error: ApiException) {
                if (error.status == 404) null else throw error
            }
            Triple(next, requests, session)
        }, { (next, requests, session) ->
            if (ticket != generation) return@background
            info = session
            subtitle.setOnClickListener(null)
            if (session != null) {
                backend = session.backend
                input.hint = "Message ${agentDisplayName(backend)}"
                heading.text = sessionTitle(session)
                composer.visibility = if (session.readOnly) View.GONE else View.VISIBLE
            }
            subtitle.text = listOfNotNull(agentDisplayName(backend), when {
                requests.isNotEmpty() -> "Review"
                session?.running == true -> "Running"
                next.turns.isEmpty() -> "Waiting for messages"
                session?.readOnly == true -> "Read only"
                else -> session?.model?.ifBlank { "Ready" }
            }, session?.queued?.takeIf { it > 0 }?.let { "$it queued" }).joinToString("  ·  ")
            updateReview(requests)
            if (conversation != next) {
                val old = conversation
                val follow = old.turns.isEmpty() || nearBottom(list)
                val first = list.firstVisiblePosition
                val offset = list.getChildAt(0)?.top ?: 0
                conversation = next
                earlier.visibility = if (next.total > next.turns.size) View.VISIBLE else View.GONE
                messages.notifyDataSetChanged()
                val inserted = old.total - old.turns.size - (next.total - next.turns.size)
                if (follow) bottom() else {
                    list.setSelectionFromTop((first + inserted).coerceAtLeast(0), offset - list.paddingTop)
                    if (next.turns.lastOrNull() != old.turns.lastOrNull()) jump.visibility = View.VISIBLE
                }
            }
            list.post { acknowledge() }
            handler.postDelayed(refresh, if (session?.running == true) 2500L else 5000L)
        }, { error ->
            if (ticket != generation) return@background
            subtitle.setText(R.string.disconnected)
            subtitle.setOnClickListener { load() }
            if (error is ApiException && error.status == 401) {
                dialog?.dismiss()
                host.chatError(error)
            } else handler.postDelayed(refresh, 10000)
        })
    }

    private fun acknowledge() {
        val stamp = conversation.unreadAt
        if (!active || stamp.isEmpty() || stamp == readStamp || !nearBottom(list) || list.childCount == 0) return
        readStamp = stamp
        background({ api.markRead(sessionId, stamp) }, {}, { if (readStamp == stamp) readStamp = "" })
    }

    private fun updateReview(requests: List<PendingInteraction>) {
        val next = requests.firstOrNull()
        if (next != pending) dialog?.dismiss()
        pending = next
        review.visibility = if (next == null) View.GONE else View.VISIBLE
        if (next != null) {
            val prompt = if (next.toolName == "AskUserQuestion") "Reply needed" else "Review  ·  ${next.toolName}"
            review.text = if (requests.size == 1) "$prompt   ›" else "$prompt  (1 of ${requests.size})   ›"
            review.available(!responding)
        }
    }

    private fun showReview(item: PendingInteraction) {
        dialog = host.review(item, backend) { body -> respond(item, body) }
    }

    private fun respond(item: PendingInteraction, decision: JSONObject) {
        if (responding || item.id != pending?.id) return
        responding = true
        review.available(false)
        background({ api.respond(item.id, decision) }, {
            responding = false
            if (pending?.id == item.id) updateReview(emptyList())
            load()
        }, { error ->
            responding = false
            review.available(true)
            host.chatError(error)
        })
    }

    fun onAttachmentChanged() {
        send.available(!host.isSending(sessionId) && (input.text.isNotBlank() || host.attachment != null))
    }

    private fun sendMessage() {
        val draft = input.text.toString()
        val image = host.attachment
        if (draft.isBlank() && image == null) return
        host.sendMessage(server, sessionId, draft, image, info?.activeTurn.orEmpty())
    }

    fun sent(draft: String, image: PickedImage?) {
        if (input.text.toString() == draft) input.text.clear()
        if (host.attachment?.uri == image?.uri) host.selectImage(null)
        onAttachmentChanged()
        bottom()
        load()
    }

    private fun options() = with(host) {
        sheet("Session options") { sheet ->
            info?.let { session ->
                addView(label(session.cwd, 14f, muted))
                space(12)
                if (session.activeTurn.isNotBlank() && !session.readOnly) {
                    addView(action("Stop current turn", false) {
                        sheet.dismiss()
                        background({ api.stop(sessionId, session.activeTurn) }, { load() },
                            { host.chatError(it) })
                    }.apply { setTextColor(color(R.color.danger)) })
                    space(10)
                }
                if (!session.readOnly) {
                    addView(action(if (session.autoApprove) "Ask before tool calls" else "Auto-approve tool calls", false) {
                        sheet.dismiss()
                        background({ api.autoApprove(sessionId, !session.autoApprove) }, { load() },
                            { host.chatError(it) })
                    })
                    space(10)
                }
            }
            addView(action("Open session in browser", false) {
                val url = android.net.Uri.parse(server.url + "/#/s/" + android.net.Uri.encode(sessionId))
                try {
                    startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, url))
                    sheet.dismiss()
                } catch (_: android.content.ActivityNotFoundException) { toast("No browser installed") }
            })
            space(10)
            addView(action("Refresh") { sheet.dismiss(); load() })
        }
    }

    private inner class Messages : BaseAdapter() {
        // Keep expansion through polling, row reuse and loading earlier turns.
        // A present key means the turn is expanded. Its set tracks open details.
        private val expanded = mutableMapOf<Int, MutableSet<Int>>()

        override fun getCount() = conversation.turns.size
        override fun getItem(position: Int) = conversation.turns[position]
        override fun getItemId(position: Int) = position.toLong()
        override fun isEnabled(position: Int) = false
        override fun areAllItemsEnabled() = false
        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View = with(host) {
            val turn = getItem(position)
            val row = convertView as? LinearLayout ?: vertical(3, 9)
            val index = conversation.total - count + position
            val open = expanded[index]
            val key = Triple(index, turn, open != null)
            if (row.tag == key) return row
            row.tag = key
            row.removeAllViews()
            val user = turn.role == "user"
            if (user) {
                val (text, files) = splitUploads(turn.content.ifEmpty { turn.parts.joinToString("\n") { it.content } })
                val bubble = message(text, Color.WHITE).apply {
                    background = round(BLUE, 19)
                    setPadding(dp(16), dp(12), dp(16), dp(12))
                }
                if (text.isNotBlank()) row.addView(bubble, LinearLayout.LayoutParams(WRAP, WRAP).apply {
                    gravity = Gravity.END
                    marginStart = dp(44)
                })
                files.forEach { file ->
                    row.space(6)
                    val chip = if (file.image) action("View  ·  " + file.name, false) {
                        showImage(file.name) { api.download(sessionId, file, it) }
                    } else label(file.name, 14f, muted)
                    row.addView(chip, LinearLayout.LayoutParams(WRAP, WRAP).apply { gravity = Gravity.END })
                }
                return row
            }
            row.addView(horizontal().apply {
                addView(agentIcon(backend), dp(32), dp(32))
                space(8)
                stretch(label(agentDisplayName(backend), 15f, ink, true))
                val text = (listOf(turn.content) + turn.parts.filter { it.type == "text" }.map { it.content })
                    .filter { it.isNotBlank() }.joinToString("\n")
                if (text.isNotEmpty()) addView(iconAction(R.drawable.ic_copy, "Copy reply") {
                    getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("Reply", text))
                    toast("Reply copied")
                }, dp(40), dp(40))
            })
            val activity = turn.activitySummary()
            if (activity != null) row.addView(horizontal().apply {
                minimumHeight = dp(44)
                background = ripple(Color.TRANSPARENT)
                addView(icon(R.drawable.ic_down).apply {
                    rotation = if (open == null) -90f else 0f
                }, dp(18), dp(18))
                space(6)
                stretch(label(activity.label, 13f, muted).single())
                if (activity.failed > 0) {
                    space(8)
                    addView(label("${activity.failed} failed", 13f, color(R.color.danger), true))
                }
                contentDescription = (if (open == null) "Show " else "Hide ") + activity.label +
                    if (activity.failed > 0) ", ${activity.failed} failed" else ""
                setOnClickListener {
                    if (open == null) expanded[index] = mutableSetOf() else expanded.remove(index)
                    notifyDataSetChanged()
                }
            })
            if (turn.content.isNotBlank()) { row.space(8); row.addView(message(turn.content)) }
            for ((partIndex, part) in turn.parts.withIndex()) {
                if (part.isActivity && open == null) continue
                row.space(10)
                if (part.isActivity && open != null) {
                    row.addView(tool(part, partIndex in open) { show ->
                        if (show) open.add(partIndex) else open.remove(partIndex)
                    })
                } else row.addView(message(part.content))
            }
            return row
        }
    }

    private fun message(value: String, tint: Int? = null) = host.label("", 16f, tint ?: host.ink).apply {
        text = if (tint == null) host.transcriptText(value) else value
        setLineSpacing(host.dp(3).toFloat(), 1f)
        setTextIsSelectable(true)
    }

    private fun Activity.tool(part: TurnPart, initiallyOpen: Boolean, onToggle: (Boolean) -> Unit) = vertical(12, 12).apply {
        background = round(paper, 14, edge)
        val name = part.toolName.ifBlank { part.type.replaceFirstChar { it.uppercase() } }
        val content = listOf(part.content, part.toolDetail).filter { it.isNotBlank() }.distinct().joinToString("\n")
        val detail = label("", 13f).apply {
            setTextIsSelectable(true)
            typeface = Typeface.MONOSPACE
            visibility = View.GONE
            setPadding(0, dp(10), 0, 0)
        }
        val expandable = content.isNotEmpty() || part.toolCommand.isNotBlank()
        val arrow = icon(R.drawable.ic_down)
        addView(horizontal().apply {
            addView(icon(R.drawable.ic_terminal, accent), dp(18), dp(18))
            space(8)
            stretch(label(name, 14f, ink, true).single())
            if (part.failed) addView(label("Failed", 13f, color(R.color.danger), true))
            if (expandable) addView(arrow, dp(18), dp(18))
        })
        val command = part.toolCommand.takeIf { it.isNotBlank() }?.let {
            space(7)
            label(it, 13f, muted).apply { typeface = Typeface.MONOSPACE }.also { addView(it) }
        }
        if (expandable) {
            if (content.isNotEmpty()) addView(detail)
            fun show(expand: Boolean) {
                command?.setSingleLine(!expand)
                command?.ellipsize = if (expand) null else android.text.TextUtils.TruncateAt.END
                if (expand && content.isNotEmpty() && detail.text.isEmpty()) detail.text = transcriptText(content, tool = true)
                detail.visibility = if (expand) View.VISIBLE else View.GONE
                arrow.rotation = if (expand) 180f else 0f
            }
            show(initiallyOpen)
            setOnClickListener {
                val expand = detail.visibility == View.GONE
                show(expand)
                onToggle(expand)
            }
        }
    }
}
