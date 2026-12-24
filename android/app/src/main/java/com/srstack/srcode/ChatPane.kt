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

// The stop shortcut only takes the send button's place for an empty composer.
internal fun stopTarget(session: SessionItem?, hasDraft: Boolean, sending: Boolean): String? {
    if (session == null || !session.running || session.readOnly || hasDraft || sending) return null
    return session.activeTurn.takeIf { it.isNotBlank() }
}

internal class ChatPane(
    private val host: MainActivity,
    private val server: ServerConfig,
    val target: Bundle,
    draft: Bundle?,
) {
    val sessionId = requireNotNull(target.getString("session_id"))
    private val api = ApiClient(server)
    private val photos = ChatPhotos(host, api, sessionId)
    private var backend = target.getString("backend").orEmpty()
    private var closed = false
    private val back = host.toolbarButton(R.drawable.ic_back, "Back") { host.closeChat() }
    private val sidebar = host.toolbarButton(R.drawable.ic_panel, "Hide sidebar") { host.toggleSidebar() }
    private lateinit var stop: ImageView
    private var stopping = false
    private var delivery = Delivery()
    private lateinit var insert: TextView
    private var nextModel = draft?.getString("nextModel").orEmpty()
    fun selectVariant(model: String) {
        nextModel = model
        onAttachmentChanged()
    }
    private var changingQueue = false
    private var queueSheet: Dialog? = null
    private lateinit var queueBar: TextView
    private lateinit var heading: TextView
    private lateinit var subtitle: TextView
    private lateinit var review: TextView
    private lateinit var input: EditText
    private lateinit var send: ImageView
    private lateinit var progress: TextView
    private lateinit var composer: LinearLayout
    private lateinit var list: ListView
    private val messages = Messages()
    private lateinit var earlier: TextView
    private lateinit var jump: TextView
    private var info: SessionItem? = null
    private var conversation = Transcript(emptyList(), "", 0)
    private var pending: PendingInteraction? = null
    private var dialog: Dialog? = null
    private var reader: Dialog? = null
    private var responding = false
    private var limit = 60
    private var following = true
    private var scrolling = false
    private var jumpPending = false
    private var active = false
    private var generation = 0
    private var readStamp = ""
    private val handler = Handler(Looper.getMainLooper())
    private val refresh = Runnable { load() }

    fun setPaneMode(wide: Boolean, visible: Boolean) {
        back.visibility = if (wide && visible) View.GONE else View.VISIBLE
        sidebar.visibility = if (wide) View.VISIBLE else View.GONE
        val title = if (visible) "Hide sidebar" else "Show sidebar"
        if (sidebar.contentDescription != title) {
            sidebar.contentDescription = title
            sidebar.tooltipText = title
        }
    }

    val view: View = with(host) {
        val root = object : LinearLayout(host) {
            override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
                // A keyboard resize must constrain the editor before LinearLayout
                // assigns the rest of the height to the conversation.
                val height = MeasureSpec.getSize(heightMeasureSpec) - paddingTop - paddingBottom
                val reviewLines = if (height < dp(460)) 1 else 2
                if (review.maxLines != reviewLines) review.maxLines = reviewLines
                var available = height
                if (attachmentRow.visibility == VISIBLE) available -= dp(84)
                if (review.visibility == VISIBLE) available -= dp(48)
                if (insert.visibility == VISIBLE) available -= dp(48)
                if (queueBar.visibility == VISIBLE) available -= dp(48)
                if (progress.visibility == VISIBLE) available -= progress.lineHeight
                val lines = draftLines(available, input.lineHeight)
                val cap = input.lineHeight * lines + input.compoundPaddingTop + input.compoundPaddingBottom + dp(4)
                if (input.maxHeight != cap) input.maxHeight = cap
                super.onMeasure(widthMeasureSpec, heightMeasureSpec)
            }
        }.apply {
            orientation = LinearLayout.VERTICAL
            setPadding(0, dp(6), 0, dp(10))
            setBackgroundColor(paper)
        }
        root.isFocusableInTouchMode = true
        heading = label(target.getString("title").orEmpty().ifBlank { sessionId.take(12) }, 17f, ink, true).single()
        subtitle = label("Connecting…", 13f, muted).single()
        jump = label("", 14f, accent, true).apply {
            gravity = Gravity.CENTER
            minHeight = dp(44)
            background = ripple(paper, 22, edge)
            elevation = dp(4).toFloat()
            setPadding(dp(12), 0, dp(12), 0)
            visibility = View.GONE
            setOnClickListener {
                // Stop any fling before positioning the footer.
                list.smoothScrollBy(0, 0)
                bottom()
            }
        }
        root.addView(horizontal().apply {
            setPadding(dp(6), dp(4), dp(6), dp(10))
            addView(back, dp(44), dp(44))
            addView(sidebar, dp(44), dp(44))
            space(4)
            stretch(vertical().apply { addView(heading); space(2); addView(subtitle) })
            addView(toolbarButton(R.drawable.ic_search, "Find in conversation") { findMessages() }, dp(44), dp(44))
            addView(toolbarButton(R.drawable.ic_more, "Session options") { options() }, dp(44), dp(44))
        })
        root.addView(dividerLine(), MATCH, 1)
        earlier = action("Load earlier messages", false) { limit += 60; load() }
        earlier.visibility = View.GONE
        list = ListView(this).apply {
            divider = null
            selector = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            setPadding(0, dp(12), 0, dp(12))
            clipToPadding = false
            isVerticalScrollBarEnabled = true
            addHeaderView(vertical().apply { addView(earlier) }, null, false)
            // A tiny final row provides a stable target below even a multi-screen reply.
            addFooterView(View(context).apply { minimumHeight = 1 }, null, true)
            adapter = messages
            addOnLayoutChangeListener { _, l, t, r, b, oldL, oldT, oldR, oldB ->
                if (following && (r - l != oldR - oldL || b - t != oldB - oldT)) bottom()
                else if (following && !jumpPending && !scrolling && nearBottom(this)) acknowledge()
            }
            setOnScrollListener(object : AbsListView.OnScrollListener {
                override fun onScrollStateChanged(view: AbsListView, state: Int) {
                    scrolling = state != AbsListView.OnScrollListener.SCROLL_STATE_IDLE
                    if (state == AbsListView.OnScrollListener.SCROLL_STATE_TOUCH_SCROLL) jumpPending = false
                    if (!scrolling) acknowledge()
                }
                override fun onScroll(view: AbsListView, first: Int, count: Int, total: Int) {
                    if (scrolling && !jumpPending) following = nearBottom(view)
                    if (following) jump.visibility = View.GONE
                    else if (jump.visibility != View.VISIBLE) showJump(false)
                }
            })
        }
        root.stretch(FrameLayout(host).apply {
            addView(list, MATCH, MATCH)
            addView(jump, FrameLayout.LayoutParams(WRAP, WRAP, Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL).apply {
                bottomMargin = dp(12)
            })
        })
        review = action("", false) { pending?.let { showReview(it) } }.apply {
            visibility = View.GONE
            setTextColor(color(R.color.amber))
            background = ripple((color(R.color.amber) and 0xffffff) or 0x16000000)
            maxLines = 2
            ellipsize = android.text.TextUtils.TruncateAt.END
        }
        val dock = vertical().apply {
            setPadding(dp(12), dp(6), dp(12), 0)
            addView(review)
        }
        root.addView(dock)
        progress = label("", 13f, muted).apply { visibility = View.GONE }
        dock.addView(progress)
        queueBar = action("", false) { showQueue() }.apply {
            visibility = View.GONE
            gravity = Gravity.CENTER_VERTICAL
            setSingleLine()
            ellipsize = android.text.TextUtils.TruncateAt.END
            setCompoundDrawablesRelativeWithIntrinsicBounds(null, null, getDrawable(R.drawable.ic_next)?.mutate(), null)
            compoundDrawablePadding = dp(8)
        }
        dock.addView(queueBar)
        insert = action("Insert into current turn", false) { sendMessage(true) }.apply { visibility = View.GONE }
        dock.addView(insert)
        dock.addView(attachmentRow)
        send = iconAction(R.drawable.ic_up, "Send message", true) { sendMessage() }
        stop = toolbarButton(R.drawable.ic_stop, "Stop current turn") {
            val turn = stop.tag as? String ?: return@toolbarButton
            stopping = true
            onAttachmentChanged()
            background({ api.stop(sessionId, turn) }, {
                stopping = false
                applyDelivery(it)
                load()
            }, { error ->
                stopping = false
                onAttachmentChanged()
                host.chatError(error)
            })
        }.apply {
            visibility = View.GONE
            setColorFilter(ink)
            background = ripple(paper, 22, edge)
        }
        input = input("Message ${agentDisplayName(backend)}", true).apply {
            isVerticalScrollBarEnabled = true
            setOnFocusChangeListener(null)
            background = null
            setPadding(dp(10), dp(12), dp(4), dp(12))
            setText(draft?.getString("draft").orEmpty())
            setSelection(length())
            onChange { onAttachmentChanged() }
        }
        composer = horizontal().apply {
            gravity = Gravity.BOTTOM
            background = round(color(R.color.canvas), 26, edge)
            setPadding(dp(4), dp(4), dp(6), dp(4))
            addView(pick, dp(44), dp(46))
            stretch(input)
            addView(stop, dp(44), dp(44))
            addView(send, dp(44), dp(44))
            visibility = if (target.getBoolean("read_only", false)) View.GONE else View.VISIBLE
        }
        dock.addView(composer, LinearLayout.LayoutParams(MATCH, WRAP).apply { topMargin = dp(6) })
        root
    }

    fun saveDraft() = Bundle().apply {
        putString("draft", input.text.toString())
        putString("nextModel", nextModel)
        host.saveImages(this)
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
        photos.close()
        reader?.dismiss()
        queueSheet?.dismiss()
        dialog?.dismiss()
        // The picker belongs to the activity and moves with the active composer.
        composer.removeView(host.pick)
        (host.attachmentRow.parent as? ViewGroup)?.removeView(host.attachmentRow)
    }

    private fun <T> background(block: () -> T, success: (T) -> Unit, failure: (Exception) -> Unit) {
        host.background(block, { if (!closed) success(it) }, { if (!closed) failure(it) })
    }

    private fun nearBottom(view: AbsListView): Boolean =
        view.childCount > 0 && view.lastVisiblePosition == view.count - 1 &&
            view.getChildAt(view.childCount - 1).bottom <= view.height - view.paddingBottom + 1

    private fun showJump(hasNew: Boolean) {
        jump.setText(if (hasNew) R.string.new_messages else R.string.latest_messages)
        jump.contentDescription = if (hasNew) "New messages" else "Latest messages"
        jump.visibility = View.VISIBLE
    }

    private fun bottom() {
        following = true
        jump.visibility = View.GONE
        if (jumpPending) return
        jumpPending = true
        list.post {
            if (closed || !jumpPending) return@post
            jumpPending = false
            if (!following || list.count <= 2 || list.height == 0) return@post
            // Let ListView fill upwards from the footer. scrollListBy clamps the
            // distance to a viewport, so it cannot finish a large reply in one call.
            list.setSelectionFromTop(list.count - 1, list.height - list.paddingTop - list.paddingBottom - 1)
        }
    }

    private fun load() {
        if (!active) return
        handler.removeCallbacks(refresh)
        val ticket = ++generation
        val count = limit
        background({
            val session = try { api.sessionInfo(sessionId) } catch (error: ApiException) {
                if (error.status == 404) null else throw error
            }
            // A missing transcript or a slow approvals request must not
            // prevent the user from seeing and resuming a paused queue.
            host.runOnUiThread {
                if (!closed && ticket == generation && session != null) {
                    info = session
                    applyDelivery(session.delivery)
                }
            }
            val next = api.transcript(sessionId, count)
            // A review outage shouldn't hide the transcript the user needs
            // to check before retrying an unconfirmed message.
            val requests = try { api.interactions(sessionId) } catch (error: java.io.IOException) {
                if (error is ApiException && error.status == 401) throw error
                null
            }
            Triple(next, requests, session)
        }, { (next, requests, session) ->
            if (ticket != generation) return@background
            info = session
            subtitle.setOnClickListener(null)
            if (session != null) {
                backend = session.backend
                heading.text = sessionTitle(session)
                composer.visibility = if (session.readOnly) View.GONE else View.VISIBLE
            }
            subtitle.text = listOfNotNull(agentDisplayName(backend), when {
                delivery.blocked -> delivery.caption
                requests == null -> "Reviews unavailable"
                requests.isNotEmpty() -> "Review"
                delivery.active.isNotEmpty() -> delivery.activity?.label(System.currentTimeMillis()) ?: "Running"
                session?.running == true -> "Running"
                next.turns.isEmpty() -> "Waiting for messages"
                session?.readOnly == true -> "Read only"
                else -> session?.model?.ifBlank { "Ready" }
            }).joinToString("  ·  ")
            subtitle.setTextColor(when {
                delivery.blocked || requests == null || requests.isNotEmpty() -> host.color(R.color.amber)
                delivery.active.isNotEmpty() || session?.running == true -> host.color(R.color.green)
                else -> host.muted
            })
            if (requests != null) updateReview(requests)
            onAttachmentChanged()
            if (conversation != next) {
                val old = conversation
                val follow = old.turns.isEmpty() || following
                val first = list.firstVisiblePosition
                val offset = list.getChildAt(0)?.top ?: 0
                conversation = next
                if (session != null) host.rememberSnippet(session, next.turns.lastOrNull { it.role == "assistant" || it.role == "user" })
                earlier.visibility = if (next.total > next.turns.size) View.VISIBLE else View.GONE
                messages.notifyDataSetChanged()
                val inserted = old.total - old.turns.size - (next.total - next.turns.size)
                if (follow) bottom() else {
                    list.setSelectionFromTop((first + inserted).coerceAtLeast(0), offset - list.paddingTop)
                    if (next.turns.lastOrNull() != old.turns.lastOrNull()) {
                        showJump(true)
                    }
                }
            }
            renderQueue()
            list.post { acknowledge() }
            handler.postDelayed(refresh, if (session?.running == true || delivery.active.isNotEmpty()) 2500L else 5000L)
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
        if (!active || jumpPending || !following || stamp.isEmpty() || stamp == readStamp || !nearBottom(list) || list.childCount == 0) return
        readStamp = stamp
        background({ api.markRead(sessionId, stamp) }, { host.readReceipt(sessionId, stamp) }, { if (readStamp == stamp) readStamp = "" })
    }

    private fun updateReview(requests: List<PendingInteraction>) {
        val next = requests.firstOrNull()
        if (next != pending) dialog?.dismiss()
        pending = next
        review.visibility = if (next == null) View.GONE else View.VISIBLE
        if (next != null) {
            val prompt = if (next.toolName == "AskUserQuestion") {
                runCatching { JSONObject(next.toolInput).getJSONArray("questions").getJSONObject(0).getString("question") }
                    .getOrNull()?.takeIf { it.isNotBlank() } ?: "Reply needed"
            } else "Review  ·  ${next.toolName}"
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

    private fun applyDelivery(next: Delivery) {
        if (delivery != next) {
            if (!delivery.sameQueue(next)) queueSheet?.dismiss()
            delivery = next
        }
        renderQueue()
        onAttachmentChanged()
    }

    private fun renderQueue() {
        val preview = delivery.preview(conversation)
        queueBar.visibility = if (preview == null) View.GONE else View.VISIBLE
        if (preview == null) return
        val tint = if (delivery.blocked) host.color(R.color.amber) else host.accent
        queueBar.setTextColor(tint)
        queueBar.compoundDrawablesRelative[2]?.setTint(tint)
        queueBar.background = host.ripple((tint and 0xffffff) or 0x16000000)
        queueBar.text = host.getString(R.string.queue_preview, delivery.caption, preview.lineSequence().first())
        queueBar.available(!changingQueue)
    }

    private fun showQueue() {
        if (closed || changingQueue || queueSheet?.isShowing == true) return
        val snapshot = delivery
        queueSheet = host.messageQueue(snapshot) { id, action, text ->
            if (closed || changingQueue) return@messageQueue
            if (!delivery.sameQueue(snapshot)) {
                host.toast("Queue changed. Check the current messages.")
                return@messageQueue
            }
            changingQueue = true
            queueBar.available(false)
            onAttachmentChanged()
            background({ api.updateQueue(sessionId, id, action, snapshot.active, text) }, { next ->
                changingQueue = false
                applyDelivery(next)
                if (action == QueueAction.Resume) bottom()
                if (action == QueueAction.Insert) host.toast("Inserted into current turn")
                load()
            }, { error ->
                changingQueue = false
                renderQueue()
                onAttachmentChanged()
                load()
                host.chatError(error)
            })
        }
    }

    fun refreshDelivery() = load()

    fun blocked(state: Delivery) {
        applyDelivery(state)
        if (state.items.isNotEmpty()) showQueue() else host.toast("Stopping. Your draft was kept.")
        load()
    }

    fun onAttachmentChanged() {
        val status = host.sendStatus(sessionId)
        val ready = input.text.isNotBlank() || host.attachments.isNotEmpty()
        val failed = ready && host.sendFailed(sessionId)
        progress.text = if (failed) "Delivery unconfirmed. Check before resending." else status
        progress.setTextColor(if (failed) host.color(R.color.danger) else host.muted)
        progress.visibility = if (status != null || failed) View.VISIBLE else View.GONE
        val target = stopTarget(info, ready, status != null)?.takeIf { it == delivery.active }
        stop.tag = target
        stop.visibility = if (target != null) View.VISIBLE else View.GONE
        stop.available(!stopping && !delivery.stopping)
        send.visibility = if (target != null) View.GONE else View.VISIBLE
        insert.visibility = if (delivery.canSteer && delivery.active.isNotBlank() && !delivery.blocked && ready)
            View.VISIBLE else View.GONE
        insert.available(status == null && !changingQueue && !stopping)
        val queued = delivery.active.isNotBlank()
        val hint = when {
            nextModel.isNotBlank() -> "Next · " + nextModel.substringAfterLast('/')
            delivery.stopping -> "Stopping…"
            delivery.blocked -> "Queue paused"
            queued -> "Queue a follow-up…"
            else -> "Message " + agentDisplayName(backend)
        }
        if (input.hint != hint) input.hint = hint
        send.contentDescription = when {
            delivery.blocked -> "View queue"
            queued -> "Queue message"
            else -> "Send message"
        }
        send.available(status == null && ready && !changingQueue && !stopping && !delivery.stopping)
    }

    private fun sendMessage(steer: Boolean = false) {
        val draft = input.text.toString()
        val images = host.attachments
        if (draft.isBlank() && images.isEmpty()) return
        if (delivery.blocked) {
            showQueue()
            return
        }
        host.sendMessage(server, sessionId, draft, images, delivery.active, steer, nextModel)
    }

    fun sent(draft: String, images: List<PickedImage>, state: Delivery, model: String) {
        if (nextModel == model) nextModel = ""
        applyDelivery(state)
        if (input.text.toString() == draft) input.text.clear()
        val sent = images.map { it.uri }.toSet()
        host.setImages(host.attachments.filterNot { it.uri in sent })
        onAttachmentChanged()
        bottom()
        load()
    }

    private fun findMessages() {
        val start = conversation.total - conversation.turns.size
        reader = host.searchMessages(conversation.turns, ::openReview) { position, term ->
            val index = start + position - (conversation.total - conversation.turns.size)
            if (closed || index !in conversation.turns.indices) return@searchMessages
            list.smoothScrollBy(0, 0)
            following = false
            jumpPending = false
            list.revealMessage(index + list.headerViewsCount, term)
            showJump(false)
        }
    }

    private fun openReview(scope: String, term: String) {
        reader = host.sessionReview(api, sessionId, scope, term, ::canQuote, { uuid ->
            background({ api.forkSession(sessionId, uuid) }, host::openSession, host::chatError)
        }) { item ->
            if (canQuote()) {
                when (item.kind) {
                    "user" -> {
                        if (input.text.isNotEmpty()) input.append("\n\n")
                        input.append(item.text)
                        input.setSelection(input.length())
                        input.requestFocus()
                    }
                    "file" -> appendQuote(item.title + "\n" + item.text)
                    else -> appendQuote(item.text)
                }
            }
        }
    }

    private fun canQuote() = !closed && composer.visibility == View.VISIBLE

    private fun appendQuote(text: String) {
        if (!canQuote()) return
        input.append(quotedDraft(text, input.text))
        input.setSelection(input.length())
        input.requestFocus()
        input.post {
            if (input.hasFocus()) host.getSystemService(android.view.inputmethod.InputMethodManager::class.java)
                .showSoftInput(input, 0)
        }
    }

    private fun reply(content: String, unwrapped: MutableSet<Int>) =
        host.replyView(content, unwrapped).also { it.enableQuotes(::canQuote, ::appendQuote) }

    private fun options() {
        val session = info
        if (session != null) host.sessionOptions(session, inChat = true)
        else background({ api.sessionInfo(sessionId) }, { host.sessionOptions(it, inChat = true) }, host::chatError)
    }

    private inner class Messages : BaseAdapter() {
        // Keep expansion through polling, row reuse and loading earlier turns.
        // A present key means the turn is expanded. Its set tracks open details.
        private val expanded = mutableMapOf<Int, MutableSet<Int>>()
        private val unwrapped = mutableMapOf<Pair<Int, Int>, MutableSet<Int>>()

        override fun getCount() = conversation.turns.size
        override fun getItem(position: Int) = conversation.turns[position]
        override fun getItemId(position: Int) = position.toLong()
        override fun isEnabled(position: Int) = false
        override fun areAllItemsEnabled() = false
        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View = with(host) {
            val turn = getItem(position)
            val row = convertView as? LinearLayout ?: vertical(20, 15)
            val index = conversation.total - count + position
            val open = expanded[index]
            val key = Triple(index, turn, open != null)
            if (row.tag == key) return row
            row.tag = key
            row.removeAllViews()
            if (turn.role == "system") {
                val compact = turn.content.startsWith("Context compacted")
                val part = TurnPart("system", turn.content, if (compact) "Context compacted" else "System event", "", "")
                row.addView(tool(part, open != null) { show ->
                    if (show) expanded[index] = mutableSetOf() else expanded.remove(index)
                })
                return row
            }
            val user = turn.role == "user"
            if (user) {
                val (text, files) = splitUploads(turn.content.ifEmpty { turn.parts.joinToString("\n") { it.content } })
                val bubble = label(text, 17f, ink).apply {
                    setTextIsSelectable(true)
                    includeFontPadding = true
                    setLineSpacing(0f, 1.35f)
                    background = round(soft, 20)
                    setPadding(dp(18), dp(14), dp(18), dp(14))
                }
                if (text.isNotBlank()) row.addView(bubble, LinearLayout.LayoutParams(WRAP, WRAP).apply {
                    gravity = Gravity.END
                    marginStart = dp(44)
                })
                photos.append(row, files.filter { it.image })
                for (file in files.filterNot { it.image }) {
                    row.addView(label(file.name, 14f, muted).apply { gravity = Gravity.END })
                }
                if (turn.time > 0) {
                    row.space(5)
                    row.addView(label(chatTime(turn.time), 12f, muted).apply { gravity = Gravity.END })
                }
                return row
            }
            val activity = turn.activitySummary()
            val patches = turn.reviewPatches(position == conversation.turns.lastIndex && info?.running == true)
            val text = (listOf(turn.content) + turn.parts.filter { it.type == "text" }.map { it.content })
                .filter { it.isNotBlank() }.joinToString("\n")
            val actions = horizontal().apply {
                minimumHeight = dp(44)
                if (activity != null) {
                    val steps = turn.parts.count { it.isActivity && it.type != "thinking" }
                    val summary = when {
                        open != null -> "Hide activity"
                        steps == 0 -> "Reasoning"
                        steps == 1 -> "1 step"
                        else -> "$steps steps"
                    }
                    stretch(horizontal().apply {
                        minimumHeight = dp(44)
                        background = ripple(Color.TRANSPARENT)
                        val failed = activity.failed
                        val title = if (failed == 0) summary else "$summary · $failed failed"
                        addView(icon(R.drawable.ic_down).apply {
                            rotation = if (open == null) -90f else 0f
                        }, dp(18), dp(18))
                        space(5)
                        stretch(label(title, 14f, if (failed == 0) muted else color(R.color.danger)))
                        contentDescription = (if (open == null) "Show " else "Hide ") + activity.label +
                            if (failed > 0) ", $failed failed" else ""
                        setOnClickListener {
                            if (open == null) {
                                expanded[index] = mutableSetOf()
                                // The toggle moves above the tools. Reveal it even
                                // when the answer spans several screens.
                                following = false
                                jumpPending = false
                                showJump(false)
                            } else expanded.remove(index)
                            notifyDataSetChanged()
                            if (open == null && row.top < list.paddingTop) {
                                list.setSelectionFromTop(position + list.headerViewsCount, 0)
                            }
                        }
                    })
                } else {
                    stretch(label(chatTime(turn.time), 13f, muted))
                }
                if (patches.isNotEmpty()) {
                    val count = patches.distinctBy { it.path }.size
                    addView(label("Review", 14f, accent, true).apply {
                        contentDescription = "Review changes in $count " + if (count == 1) "file" else "files"
                        gravity = Gravity.CENTER
                        minimumHeight = dp(44)
                        setPadding(dp(10), 0, dp(10), 0)
                        background = ripple(Color.TRANSPARENT)
                        setOnClickListener { reader = host.reviewChanges(patches, canQuote(), ::appendQuote) }
                    })
                }
                if (text.isNotEmpty()) addView(toolbarButton(R.drawable.ic_copy, "Copy reply") {
                    getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText("Reply", text))
                    toast("Reply copied")
                }.apply { setColorFilter(muted) }, dp(44), dp(44))
            }
            // Keep the answer first. With activity open, put the collapse
            // control above the tools so a long command cannot bury it.
            if (open != null) {
                row.addView(actions)
                if (activity != null) {
                    val stamp = chatTime(turn.time)
                    val detail = if (stamp.isBlank()) activity.label else stamp + "  ·  " + activity.label
                    row.addView(label(detail, 14f, muted))
                }
            }
            if (turn.content.isNotBlank()) {
                if (row.childCount > 0) row.space(16)
                row.addView(reply(turn.content, unwrapped.getOrPut(index to -1) { mutableSetOf() }))
            }
            for ((partIndex, part) in turn.parts.withIndex()) {
                if (part.isActivity && open == null) continue
                if (row.childCount > 0) row.space(if (part.isActivity) 12 else 16)
                if (part.isActivity && open != null) {
                    row.addView(tool(part, partIndex in open) { show ->
                        if (show) open.add(partIndex) else open.remove(partIndex)
                    })
                } else row.addView(reply(part.content, unwrapped.getOrPut(index to partIndex) { mutableSetOf() }))
            }
            if (turn.tokens > 0 && backend == "agy") {
                row.space(8)
                row.addView(label("%,d tokens".format(turn.tokens), 13f, muted))
            }
            if (open == null && (activity != null || text.isNotEmpty())) {
                if (row.childCount > 0) row.space(10)
                row.addView(actions)
            }
            return row
        }
    }

    private fun Activity.tool(part: TurnPart, initiallyOpen: Boolean, onToggle: (Boolean) -> Unit) = vertical(12, 12).apply {
        background = round(color(R.color.canvas), 14, edge)
        val name = part.toolName.ifBlank { part.type.replaceFirstChar { it.uppercase() } }
        val content = listOf(part.content, part.toolDetail).filter { it.isNotBlank() }.distinct().joinToString("\n")
        val detail = vertical().apply { visibility = View.GONE }
        val expandable = content.isNotEmpty() || part.toolCommand.isNotBlank()
        val arrow = icon(R.drawable.ic_down)
        addView(horizontal().apply {
            addView(icon(R.drawable.ic_terminal, accent), dp(18), dp(18))
            space(8)
            stretch(label(name, 14f, ink, true).single())
            if (part.failed) addView(label("Failed", 13f, color(R.color.danger), true))
            if (expandable) addView(arrow, dp(18), dp(18))
        })
        if (expandable) {
            val command = part.toolCommand.takeIf { it.isNotBlank() }?.let {
                space(7)
                label(it, 13f, muted).single().apply { typeface = Typeface.MONOSPACE }.also { addView(it) }
            }
            addView(detail, MATCH, WRAP)
            fun show(expand: Boolean) {
                if (expand && detail.childCount == 0) {
                    if (part.toolCommand.isNotBlank()) {
                        detail.space(10)
                        detail.addView(codePanel(part.toolCommand, "Shell"))
                    }
                    if (content.isNotEmpty()) {
                        detail.space(10)
                        detail.addView(if (part.type == "thinking") replyView(content) else codePanel(content, "Output"))
                    }
                }
                command?.visibility = if (expand) View.GONE else View.VISIBLE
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
