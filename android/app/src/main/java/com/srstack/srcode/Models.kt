package com.srstack.srcode

data class ServerConfig(
    val id: String,
    val name: String,
    val url: String,
    var cookie: String = "",
)

data class SessionItem(
    val id: String,
    val title: String,
    val cwd: String,
    val backend: String,
    val status: String,
    val autoApprove: Boolean,
)

data class TurnPart(
    val type: String,
    val content: String,
    val toolName: String,
    val toolCommand: String,
    val toolDetail: String,
)

data class TurnItem(
    val role: String,
    val content: String,
    val parts: List<TurnPart>,
)

data class ModelOption(
    val id: String,
    val label: String,
    val efforts: List<String>,
    val defaultEffort: String,
)

data class ModelCatalog(
    val backends: List<String>,
    val models: Map<String, List<ModelOption>>,
)

data class PendingInteraction(
    val id: String,
    val sessionId: String,
    val toolName: String,
    val toolInput: String,
    val allowAlways: Boolean,
)
