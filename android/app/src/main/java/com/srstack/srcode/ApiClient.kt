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
    private fun session(item: JSONObject): SessionItem {
        val eventAt = timestamp(item.optString("last_event_at"))
        return SessionItem(
            id = item.getString("id"),
            title = item.optString("title"),
            cwd = item.optString("cwd"),
            backend = item.optString("backend"),
            status = item.optString("status"),
            autoApprove = item.optBoolean("auto_approve"),
            archived = item.optBoolean("archived"),
            subagent = item.optBoolean("is_subagent"),
            parentId = item.optString("parent_id"),
            automation = item.optBoolean("is_automation"),
            unreadAt = item.optString("unread_at"),
            readOnly = item.optBoolean("read_only"),
            updatedAt = timestamp(item.optString("last_input_at")),
            lastEventAt = eventAt,
            startedAt = timestamp(item.optString("started_at")),
            model = item.optJSONObject("runtime")?.optString("model").orEmpty(),
            delivery = item.optJSONObject("send_state")?.delivery() ?: Delivery(),
        )
    }

    fun sessions(includeChildrenAndArchived: Boolean = false): List<SessionItem> {
        val path = if (includeChildrenAndArchived) "/api/sessions?include_archived=1&include_subagents=1" else "/api/sessions"
        val array = request("GET", path).jsonArray()
        return List(array.length()) { session(array.getJSONObject(it)) }.sortedWith(recentSessions)
    }

    fun sessionInfo(id: String) = session(request("GET", "/api/sessions/${encode(id)}").jsonObject())

    fun markRead(id: String, stamp: String) {
        request("POST", "/api/sessions/${encode(id)}/read",
            body = JSONObject().put("unread_at", stamp), expectedStatus = 204)
    }

    fun autoApprove(id: String, enabled: Boolean) {
        request("POST", "/api/sessions/${encode(id)}/auto-approve", body = JSONObject().put("enabled", enabled))
    }

    fun deleteSession(id: String) {
        request("DELETE", "/api/sessions/${encode(id)}")
    }

    fun archive(id: String, enabled: Boolean) {
        request(if (enabled) "POST" else "DELETE", "/api/sessions/${encode(id)}/archive")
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
            val cookie = response.headers.entries.filter { it.key.equals("Set-Cookie", true) }
                .flatMap { it.value }.firstOrNull { it.startsWith("usher_auth=") }
            if (!cookie.isNullOrBlank()) {
                server.cookie = cookieFromHeader(cookie)
                return true
            }
        }
        if (response.status == 429) throw ApiException(429, "Too many attempts. Try again later.")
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
                    if (model.optBoolean("current_only")) continue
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
        val defaults = root.optJSONObject("defaults")
        return ModelCatalog(backends, models, backends.associateWith { defaults?.optString(it).orEmpty() })
    }

    fun createSession(cwd: String, prompt: String, backend: String, model: String, autoApprove: Boolean, images: List<PickedImage>): String {
        val body = JSONObject()
            .put("auto_approve", autoApprove)
            .put("cwd", cwd)
            .put("initial_message", prompt)
            .put("backend", backend)
            .put("model", model)
        return request("POST", "/api/sessions", body = body, images = images, expectedStatus = 202).jsonObject().getString("id")
    }

    fun transcript(sessionId: String, limit: Int): Transcript {
        val response = request("GET", "/api/sessions/${encode(sessionId)}/transcript?limit=$limit")
        val array = response.jsonArray()
        val turns = buildList {
            for (index in 0 until array.length()) {
                val turn = array.getJSONObject(index)
                val partsJson = turn.optJSONArray("parts") ?: JSONArray()
                val parts = buildList {
                    for (partIndex in 0 until partsJson.length()) {
                        val part = partsJson.getJSONObject(partIndex)
                        val patches = mutableListOf<RecordedPatch>()
                        add(
                            TurnPart(
                                type = part.optString("type"),
                                content = part.optString("content"),
                                toolName = part.optString("toolName"),
                                toolCommand = part.optString("toolCommand").ifBlank { part.optString("toolTarget") },
                                toolDetail = toolDetail(part, patches),
                                patches = patches,
                                failed = part.optBoolean("failed"),
                            ),
                        )
                    }
                }
                add(TurnItem(turn.optString("role"), turn.optString("content"), parts, timestamp(turn.optString("ts"))))
            }
        }
        return Transcript(turns, response.header("X-Transcript-Unread"),
            response.header("X-Transcript-Total").toIntOrNull() ?: turns.size)
    }

    private fun toolDetail(part: JSONObject, patches: MutableList<RecordedPatch>) = buildList {
        add(part.optString("toolDetail"))
        val edits = part.optJSONArray("toolEdits") ?: return@buildList
        for (i in 0 until edits.length()) {
            val edit = edits.getJSONObject(i)
            val path = edit.optString("path")
            val patch = edit.optString("patch")
            val truncated = edit.optBoolean("truncated")
            if (path.isNotBlank() && patch.isNotBlank()) patches.add(RecordedPatch(path, patch, truncated))
            add(path)
            add(patch.ifBlank { edit.optString("written") })
            if (truncated) add("…")
        }
    }.filter { it.isNotBlank() }.joinToString("\n")

    fun stop(sessionId: String, turn: String): Delivery {
        require(turn.isNotBlank())
        return request("DELETE", "/api/sessions/${encode(sessionId)}/send?turn=${encode(turn)}")
            .jsonObject().getJSONObject("state").delivery()
    }

    fun updateQueue(sessionId: String, item: String, resume: Boolean): Delivery {
        val path = "/api/sessions/${encode(sessionId)}/queue/${encode(item)}"
        val response = if (resume) request("POST", "$path/resume") else request("DELETE", path)
        return response.jsonObject().getJSONObject("state").delivery()
    }

    fun send(sessionId: String, text: String, after: String, images: List<PickedImage>, uploading: (Int) -> Unit): SendResult {
        // Recheck before uploading. A stopped or failed turn can have left
        // a paused FIFO since the last poll, including on another device.
        val current = sessionInfo(sessionId).delivery
        if (current.blocked) return SendResult.Blocked(current)
        if (after.isNotBlank() && current.active != after) {
            throw ApiException(409, "The active turn changed. Check the conversation before sending.")
        }
        val references = images.mapIndexed { index, image ->
            uploading(index + 1)
            val result = request("POST", "/api/sessions/${encode(sessionId)}/upload", images = listOf(image))
            "[file: " + result.jsonObject().getString("path") + "]"
        }
        val prompt = (listOf(text) + references).filter { it.isNotBlank() }.joinToString("\n")
        val response = request(
            "POST",
            "/api/sessions/${encode(sessionId)}/send",
            body = JSONObject().put("text", prompt).put("after", current.active),
            expectedStatus = 202,
        ).jsonObject()
        return SendResult.Accepted(response.getJSONObject("state").delivery(), response.optBoolean("queued"))
    }

    fun interactions(sessionId: String? = null): List<PendingInteraction> {
        val array = request("GET", "/api/interactions").jsonArray()
        return buildList {
            for (index in 0 until array.length()) {
                val item = array.getJSONObject(index)
                if (sessionId != null && item.optString("session_id") != sessionId) continue
                val options = item.optJSONArray("options") ?: JSONArray()
                add(
                    PendingInteraction(
                        id = item.getString("id"),
                        sessionId = item.optString("session_id"),
                        toolName = item.optString("tool_name").ifBlank { "Permission requested" },
                        toolInput = item.opt("tool_input")?.toString() ?: "",
                        allowAlways = item.optBoolean("allow_always"),
                        options = List(options.length()) {
                            val opt = options.getJSONObject(it)
                            PermissionOption(opt.getString("optionId"), opt.optString("name"), opt.getString("kind"))
                        },
                    ),
                )
            }
        }
    }

    fun respond(id: String, body: JSONObject) {
        request("POST", "/api/interactions/${encode(id)}/respond", body = body)
    }

    private fun encode(value: String): String = URLEncoder.encode(value, "UTF-8")

    private fun connect(path: String) = (URL(normalizeBaseUrl(server.url) + path).openConnection() as HttpURLConnection).apply {
        connectTimeout = 15_000
        readTimeout = 30_000
        instanceFollowRedirects = false
        useCaches = false
        if (server.cookie.isNotBlank()) setRequestProperty("Cookie", server.cookie)
    }

    fun download(sessionId: String, file: Upload, destination: java.io.File) {
        val query = "batch=${encode(file.batch)}&name=${encode(file.name)}"
        val connection = connect("/api/sessions/${encode(sessionId)}/image?$query")
        try {
            if (connection.responseCode != 200) throw IOException("Image unavailable")
            connection.inputStream.use { source -> destination.outputStream().use { source.copyImageTo(it) } }
        } finally {
            connection.disconnect()
        }
    }

    private fun request(
        method: String,
        path: String,
        body: JSONObject? = null,
        form: String? = null,
        images: List<PickedImage> = emptyList(),
        expectedStatus: Int = 200,
        allowedStatuses: IntArray = intArrayOf(expectedStatus),
    ): ApiResponse {
        val connection = connect(path)
        return try {
            connection.requestMethod = method
            connection.setRequestProperty("Accept", "application/json")
            val payload = when {
                body != null -> body.toString().toByteArray(Charsets.UTF_8)
                form != null -> form.toByteArray(Charsets.UTF_8)
                else -> null
            }
            if (images.isNotEmpty()) {
                val boundary = java.util.UUID.randomUUID().toString()
                connection.doOutput = true
                connection.setRequestProperty("Content-Type", "multipart/form-data; boundary=$boundary")
                connection.setChunkedStreamingMode(32 * 1024)
                connection.outputStream.buffered().use { it.writeImages(images, boundary, body?.toString()) }
            } else if (payload != null) {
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
                    ""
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
    fun header(name: String) = headers.entries.firstOrNull { it.key.equals(name, true) }?.value?.firstOrNull().orEmpty()
    fun jsonObject(): JSONObject = if (body.isBlank()) JSONObject() else JSONObject(body)
    fun jsonArray(): JSONArray = if (body.isBlank()) JSONArray() else JSONArray(body)
}

private fun JSONArray.toStrings(): List<String> =
    buildList {
        for (index in 0 until length()) add(getString(index))
    }

private fun JSONObject.delivery(): Delivery {
    val queue = getJSONArray("queue")
    return Delivery(
        active = optString("active"),
        prompt = optString("active_prompt"),
        paused = optBoolean("paused"),
        stopping = optBoolean("stopping"),
        items = List(queue.length()) { index ->
            val item = queue.getJSONObject(index)
            PendingMessage(item.getString("id"), item.getString("text"), item.optString("model"), item.optBoolean("unconfirmed"))
        },
    )
}
