package com.srstack.srcode

import org.json.JSONArray
import org.json.JSONObject
import java.io.BufferedReader
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder

class ApiException(val status: Int, message: String) : IOException(message)

class ApiClient(private val server: ServerConfig) {
    fun sessions(): List<SessionItem> {
        val array = request("GET", "/api/sessions").jsonArray()
        return buildList {
            for (index in 0 until array.length()) {
                val item = array.getJSONObject(index)
                add(
                    SessionItem(
                        id = item.getString("id"),
                        title = item.optString("title"),
                        cwd = item.optString("cwd"),
                        backend = item.optString("backend"),
                        status = item.optString("status"),
                        autoApprove = item.optBoolean("auto_approve"),
                    ),
                )
            }
        }
    }

    fun login(password: String, code: String): Boolean {
        val form = buildString {
            append("password=")
            append(URLEncoder.encode(password, "UTF-8"))
            append("&code=")
            append(URLEncoder.encode(code, "UTF-8"))
            append("&next=%2F")
        }
        val response = request("POST", "/login", form = form, allowedStatuses = intArrayOf(200, 303, 401, 429))
        if (response.status == 303) {
            val cookie = response.headers["Set-Cookie"]?.firstOrNull()
            if (!cookie.isNullOrBlank()) {
                server.cookie = cookieFromHeader(cookie)
                return true
            }
        }
        if (response.status == 401 || response.status == 429 || response.status == 200) return false
        return false
    }

    fun models(): ModelCatalog {
        val root = request("GET", "/api/models").jsonObject()
        val backends = root.getJSONArray("backends").toStrings()
        val catalogs = root.getJSONObject("models")
        val models = mutableMapOf<String, List<ModelOption>>()
        backends.forEach { backend ->
            val options = catalogs.optJSONArray(backend) ?: JSONArray()
            models[backend] = buildList {
                for (index in 0 until options.length()) {
                    val model = options.getJSONObject(index)
                    add(
                        ModelOption(
                            id = model.getString("id"),
                            label = model.optString("display_name").ifBlank { model.getString("id") },
                            efforts = model.optJSONArray("thinking_levels")?.toStrings() ?: emptyList(),
                            defaultEffort = model.optString("default_effort"),
                        ),
                    )
                }
            }
        }
        return ModelCatalog(backends, models)
    }

    fun createSession(cwd: String, prompt: String, backend: String, model: String): String {
        val body = JSONObject()
            .put("auto_approve", true)
            .put("cwd", cwd)
            .put("initial_message", prompt)
            .put("backend", backend)
            .put("model", model)
        return request("POST", "/api/sessions", body = body, expectedStatus = 202).jsonObject().getString("id")
    }

    fun transcript(sessionId: String): List<TurnItem> {
        val array = request("GET", "/api/sessions/${encode(sessionId)}/transcript?limit=200").jsonArray()
        return buildList {
            for (index in 0 until array.length()) {
                val turn = array.getJSONObject(index)
                val partsJson = turn.optJSONArray("parts") ?: JSONArray()
                val parts = buildList {
                    for (partIndex in 0 until partsJson.length()) {
                        val part = partsJson.getJSONObject(partIndex)
                        add(
                            TurnPart(
                                type = part.optString("type"),
                                content = part.optString("content"),
                                toolName = part.optString("toolName"),
                                toolCommand = part.optString("toolCommand"),
                                toolDetail = part.optString("toolDetail"),
                            ),
                        )
                    }
                }
                add(TurnItem(turn.optString("role"), turn.optString("content"), parts))
            }
        }
    }

    fun send(sessionId: String, text: String) {
        request(
            "POST",
            "/api/sessions/${encode(sessionId)}/send",
            body = JSONObject().put("text", text),
            expectedStatus = 202,
        )
    }

    fun interactions(sessionId: String): List<PendingInteraction> {
        val array = request("GET", "/api/interactions").jsonArray()
        return buildList {
            for (index in 0 until array.length()) {
                val item = array.getJSONObject(index)
                if (item.optString("session_id") != sessionId) continue
                add(
                    PendingInteraction(
                        id = item.getString("id"),
                        sessionId = item.optString("session_id"),
                        toolName = item.optString("tool_name").ifBlank { "Permission requested" },
                        toolInput = item.opt("tool_input")?.toString() ?: "",
                        allowAlways = item.optBoolean("allow_always"),
                    ),
                )
            }
        }
    }

    fun respond(id: String, allow: Boolean, sessionScope: Boolean) {
        val body = JSONObject()
            .put("behavior", if (allow) "allow" else "deny")
            .put("scope", if (sessionScope) "session" else "once")
            .put("reason", "via Android")
        request("POST", "/api/interactions/${encode(id)}/respond", body = body)
    }

    private fun encode(value: String): String = URLEncoder.encode(value, "UTF-8")

    private fun request(
        method: String,
        path: String,
        body: JSONObject? = null,
        form: String? = null,
        expectedStatus: Int = 200,
        allowedStatuses: IntArray = intArrayOf(expectedStatus),
    ): ApiResponse {
        val connection = URL(server.url + path).openConnection() as HttpURLConnection
        return try {
            connection.requestMethod = method
            connection.connectTimeout = 15_000
            connection.readTimeout = 30_000
            connection.instanceFollowRedirects = false
            connection.setRequestProperty("Accept", "application/json")
            if (server.cookie.isNotBlank()) {
                connection.setRequestProperty("Cookie", server.cookie)
            }
            val payload = when {
                body != null -> body.toString().toByteArray(Charsets.UTF_8)
                form != null -> form.toByteArray(Charsets.UTF_8)
                else -> null
            }
            if (payload != null) {
                connection.doOutput = true
                connection.setRequestProperty(
                    "Content-Type",
                    if (body != null) "application/json; charset=utf-8" else "application/x-www-form-urlencoded",
                )
                connection.setFixedLengthStreamingMode(payload.size)
                connection.outputStream.use { it.write(payload) }
            }
            val status = connection.responseCode
            val stream = if (status >= 400) connection.errorStream else connection.inputStream
            val text = stream?.bufferedReader()?.use(BufferedReader::readText).orEmpty()
            val headers = connection.headerFields.filterKeys { it != null }
            if (status !in allowedStatuses) {
                val message = try {
                    JSONObject(text).optString("error")
                } catch (_: Exception) {
                    text
                }
                throw ApiException(status, message.ifBlank { "HTTP $status" })
            }
            ApiResponse(status, text, headers)
        } finally {
            connection.disconnect()
        }
    }
}

private data class ApiResponse(
    val status: Int,
    val body: String,
    val headers: Map<String, List<String>>,
) {
    fun jsonObject(): JSONObject = if (body.isBlank()) JSONObject() else JSONObject(body)
    fun jsonArray(): JSONArray = if (body.isBlank()) JSONArray() else JSONArray(body)
}

private fun JSONArray.toStrings(): List<String> =
    buildList {
        for (index in 0 until length()) add(getString(index))
    }
