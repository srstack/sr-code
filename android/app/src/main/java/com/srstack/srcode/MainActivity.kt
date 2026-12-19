package com.srstack.srcode

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.os.Bundle
import android.view.View
import android.view.ViewGroup
import android.widget.BaseAdapter
import android.widget.LinearLayout
import android.widget.ListView
import android.widget.TextView

class MainActivity : Activity() {
    private lateinit var store: ServerStore
    private var server: ServerConfig? = null
    private lateinit var status: TextView
    private lateinit var adapter: SessionAdapter

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = ServerStore(this)
        adapter = SessionAdapter()
        val root = vertical()
        val actions = horizontal()
        actions.addWeighted(action("Servers") { showServers() })
        actions.addWeighted(action("New session") { newSession() })
        actions.addWeighted(action("Refresh") { loadSessions() })
        root.addView(actions)
        status = label("Select a server")
        root.addView(status)
        val list = ListView(this).apply {
            adapter = this@MainActivity.adapter
            setOnItemClickListener { _, _, position, _ -> openChat(this@MainActivity.adapter.getItem(position)) }
        }
        root.addView(list, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f))
        setContentView(root)
        server = store.current()
        if (server == null) showServerEditor(null) else loadSessions()
    }

    override fun onResume() {
        super.onResume()
        if (::store.isInitialized && server != null) loadSessions()
    }

    private fun loadSessions() {
        val current = server ?: return
        status.text = "${current.name} · loading…"
        background({ ApiClient(current).sessions() }, { sessions ->
            adapter.replace(sessions)
            status.text = "${current.name} · ${sessions.size} sessions"
        }, { error ->
            status.text = current.name
            handleApiError(error, current, store) { loadSessions() }
        })
    }

    private fun openChat(session: SessionItem) {
        val current = server ?: return
        startActivity(
            Intent(this, ChatActivity::class.java)
                .putExtra("server_id", current.id)
                .putExtra("session_id", session.id),
        )
    }

    private fun newSession() {
        val current = server ?: return
        startActivity(Intent(this, NewSessionActivity::class.java).putExtra("server_id", current.id))
    }

    private fun showServers() {
        val items = store.list()
        val names = items.map { it.name }.toTypedArray()
        AlertDialog.Builder(this)
            .setTitle("Switch server")
            .setItems(names) { _, index ->
                store.select(items[index].id)
                server = items[index]
                adapter.replace(emptyList())
                loadSessions()
            }
            .setNeutralButton("Add") { _, _ -> showServerEditor(null) }
            .setPositiveButton("Edit current") { _, _ -> showServerEditor(server) }
            .setNegativeButton("Delete current") { _, _ -> confirmDelete() }
            .show()
    }

    private fun showServerEditor(existing: ServerConfig?) {
        val form = vertical()
        val name = input("Name").apply { setText(existing?.name ?: "My server") }
        val url = input("https://server.example.com").apply { setText(existing?.url ?: "") }
        form.addView(name)
        form.addView(url)
        val dialog = AlertDialog.Builder(this)
            .setTitle(if (existing == null) "Add server" else "Edit server")
            .setView(form)
            .setPositiveButton("Save", null)
            .setNegativeButton("Cancel", null)
            .create()
        dialog.setOnShowListener {
            dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
                if (name.text.toString().trim().isEmpty()) {
                    name.error = "Name is required"
                    return@setOnClickListener
                }
                try {
                    server = if (existing == null) {
                        store.add(name.text.toString(), url.text.toString())
                    } else {
                        store.update(existing.id, name.text.toString(), url.text.toString())
                        store.get(existing.id)
                    }
                    dialog.dismiss()
                    loadSessions()
                } catch (error: IllegalArgumentException) {
                    url.error = error.message
                }
            }
        }
        dialog.show()
    }

    private fun confirmDelete() {
        val current = server ?: return
        AlertDialog.Builder(this)
            .setTitle("Delete ${current.name}?")
            .setMessage("This removes the server and its saved login from this device.")
            .setPositiveButton("Delete") { _, _ ->
                store.delete(current.id)
                server = store.current()
                adapter.replace(emptyList())
                if (server == null) {
                    status.text = "Select a server"
                    showServerEditor(null)
                } else {
                    loadSessions()
                }
            }
            .setNegativeButton("Cancel", null)
            .show()
    }

    private inner class SessionAdapter : BaseAdapter() {
        private var items: List<SessionItem> = emptyList()

        fun replace(value: List<SessionItem>) {
            items = value
            notifyDataSetChanged()
        }

        override fun getCount(): Int = items.size
        override fun getItem(position: Int): SessionItem = items[position]
        override fun getItemId(position: Int): Long = position.toLong()

        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View {
            val session = getItem(position)
            val row = convertView as? LinearLayout ?: vertical()
            if (row.childCount == 0) {
                row.addView(label("", 17f))
                row.addView(label("", 13f))
            }
            val title = row.getChildAt(0) as TextView
            val detail = row.getChildAt(1) as TextView
            title.text = sessionTitle(session)
            val approval = if (session.autoApprove) "Auto" else "Ask"
            detail.text = "${agentDisplayName(session.backend)} · ${session.status} · $approval\n${session.cwd}"
            return row
        }
    }
}
