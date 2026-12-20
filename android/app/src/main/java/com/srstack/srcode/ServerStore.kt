package com.srstack.srcode

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

class ServerStore(context: Context) {
    private val prefs = context.getSharedPreferences("servers", Context.MODE_PRIVATE)

    fun list(): List<ServerConfig> {
        val raw = prefs.getString("items", "[]") ?: "[]"
        val array = JSONArray(raw)
        return buildList {
            for (index in 0 until array.length()) {
                val item = array.getJSONObject(index)
                add(
                    ServerConfig(
                        id = item.getString("id"),
                        name = item.getString("name"),
                        url = item.getString("url"),
                        cookie = item.optString("cookie"),
                    ),
                )
            }
        }
    }

    fun get(id: String): ServerConfig? = list().firstOrNull { it.id == id }

    fun current(): ServerConfig? {
        val items = list()
        return items.firstOrNull { it.id == prefs.getString("current", "") } ?: items.firstOrNull()
    }

    fun add(name: String, url: String): ServerConfig {
        val server = ServerConfig(UUID.randomUUID().toString(), name.trim(), normalizeBaseUrl(url))
        val items = list().toMutableList()
        items.add(server)
        save(items, server.id)
        return server
    }

    fun update(id: String, name: String, url: String) {
        val normalized = normalizeBaseUrl(url)
        val items = list().map {
            if (it.id == id && it.url != normalized) saveWorkspacePins(id, emptyList())
            if (it.id == id) it.copy(name = name.trim(), url = normalized, cookie = if (normalized == it.url) it.cookie else "") else it
        }
        save(items, id)
    }

    fun delete(id: String) {
        val items = list().filterNot { it.id == id }
        saveWorkspacePins(id, emptyList())
        save(items, items.firstOrNull()?.id ?: "")
    }

    fun workspacePins(id: String): List<String> {
        val raw = prefs.getString("workspacePins.$id", null) ?: return emptyList()
        val array = JSONArray(raw)
        return List(array.length()) { array.getString(it) }.distinct()
    }

    fun saveWorkspacePins(id: String, paths: List<String>) {
        val value = if (paths.isEmpty()) null else JSONArray(paths).toString()
        prefs.edit().putString("workspacePins.$id", value).apply()
    }

    fun select(id: String) {
        prefs.edit().putString("current", id).apply()
    }

    fun updateCookie(server: ServerConfig): Boolean {
        val items = list().toMutableList()
        val index = items.indexOfFirst { it.id == server.id && it.url == server.url }
        if (index < 0) return false
        items[index] = items[index].copy(cookie = server.cookie)
        save(items, prefs.getString("current", "") ?: server.id)
        return true
    }

    private fun save(items: List<ServerConfig>, current: String) {
        val array = JSONArray()
        items.forEach { server ->
            array.put(
                JSONObject()
                    .put("id", server.id)
                    .put("name", server.name)
                    .put("url", server.url)
                    .put("cookie", server.cookie),
            )
        }
        prefs.edit()
            .putString("items", array.toString())
            .putString("current", current)
            .apply()
    }
}
