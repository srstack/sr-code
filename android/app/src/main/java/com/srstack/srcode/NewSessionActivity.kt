package com.srstack.srcode

import android.app.Activity
import android.content.Intent
import android.os.Bundle
import android.view.View
import android.widget.AdapterView
import android.widget.ArrayAdapter
import android.widget.EditText
import android.widget.ScrollView
import android.widget.Spinner

class NewSessionActivity : Activity() {
    private data class Choice(val id: String, val label: String) {
        override fun toString(): String = label
    }

    private lateinit var store: ServerStore
    private lateinit var server: ServerConfig
    private lateinit var catalog: ModelCatalog
    private lateinit var workspace: Spinner
    private lateinit var customWorkspace: EditText
    private lateinit var agent: Spinner
    private lateinit var model: Spinner
    private lateinit var effort: Spinner
    private lateinit var prompt: EditText
    private lateinit var create: android.widget.Button
    private var workspaces = listOf<Choice>()
    private var models = listOf<Choice>()
    private var efforts = listOf<Choice>()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = ServerStore(this)
        server = store.get(intent.getStringExtra("server_id").orEmpty()) ?: run {
            finish()
            return
        }
        val root = vertical()
        root.addView(label("Workspace", 18f))
        workspace = Spinner(this)
        root.addView(workspace)
        customWorkspace = input("Absolute path or ~/project")
        root.addView(customWorkspace)
        root.addView(label("Agent", 18f))
        agent = Spinner(this)
        root.addView(agent)
        root.addView(label("Model", 18f))
        model = Spinner(this)
        root.addView(model)
        root.addView(label("Reasoning effort", 18f))
        effort = Spinner(this)
        root.addView(effort)
        root.addView(label("First task", 18f))
        prompt = input("What should the agent do?", multiline = true)
        root.addView(prompt)
        create = action("Create session") { createSession() }
        create.isEnabled = false
        root.addView(create)
        val scroll = ScrollView(this).apply { addView(root) }
        setContentView(scroll)
        load()
    }

    private fun load() {
        background({
            val api = ApiClient(server)
            api.models() to api.sessions()
        }, { (modelsResult, sessions) ->
            catalog = modelsResult
            val paths = sessions.map { it.cwd }.filter { it.isNotBlank() }.distinct()
            workspaces = paths.map { Choice(it, it) } + Choice(CUSTOM_WORKSPACE, "Custom path…")
            setChoices(workspace, workspaces)
            setChoices(agent, catalog.backends.map { Choice(it, agentDisplayName(it)) })
            customWorkspace.visibility = if (workspaces.size == 1) View.VISIBLE else View.GONE
            workspace.onItemSelectedListener = object : AdapterView.OnItemSelectedListener {
                override fun onItemSelected(parent: AdapterView<*>?, view: View?, position: Int, id: Long) {
                    customWorkspace.visibility = if (workspaces[position].id == CUSTOM_WORKSPACE) View.VISIBLE else View.GONE
                }

                override fun onNothingSelected(parent: AdapterView<*>?) = Unit
            }
            agent.onItemSelectedListener = object : AdapterView.OnItemSelectedListener {
                override fun onItemSelected(parent: AdapterView<*>?, view: View?, position: Int, id: Long) {
                    updateModels(catalog.backends[position])
                }

                override fun onNothingSelected(parent: AdapterView<*>?) = Unit
            }
            model.onItemSelectedListener = object : AdapterView.OnItemSelectedListener {
                override fun onItemSelected(parent: AdapterView<*>?, view: View?, position: Int, id: Long) {
                    updateEfforts(models[position].id)
                }

                override fun onNothingSelected(parent: AdapterView<*>?) = Unit
            }
            if (catalog.backends.isNotEmpty()) updateModels(catalog.backends[0])
            create.isEnabled = catalog.backends.isNotEmpty()
        }, { error ->
            handleApiError(error, server, store) { load() }
        })
    }

    private fun updateModels(backend: String) {
        val options = catalog.models[backend].orEmpty().filterNot { it.id == "default" }
        models = listOf(Choice("default", "Default model")) + options.map { Choice(it.id, it.label) }
        setChoices(model, models)
        if (models.isNotEmpty()) updateEfforts(models[0].id)
    }

    private fun updateEfforts(modelId: String) {
        val backend = catalog.backends[agent.selectedItemPosition]
        val option = catalog.models[backend].orEmpty().firstOrNull { it.id == modelId }
        efforts = if (option == null) {
            listOf(Choice("default", "Agent default"))
        } else {
            listOf(Choice(option.id, "Model default")) + option.efforts.map {
                Choice("${option.id}#$it", it)
            }
        }
        setChoices(effort, efforts)
    }

    private fun setChoices(spinner: Spinner, choices: List<Choice>) {
        spinner.adapter = ArrayAdapter(this, android.R.layout.simple_spinner_dropdown_item, choices)
    }

    private fun createSession() {
        val selectedWorkspace = workspaces[workspace.selectedItemPosition]
        val cwd = if (selectedWorkspace.id == CUSTOM_WORKSPACE) {
            customWorkspace.text.toString().trim()
        } else {
            selectedWorkspace.id
        }
        val task = prompt.text.toString().trim()
        if (cwd.isEmpty()) {
            customWorkspace.error = "Workspace is required"
            return
        }
        if (task.isEmpty()) {
            prompt.error = "First task is required"
            return
        }
        create.isEnabled = false
        val backend = catalog.backends[agent.selectedItemPosition]
        val modelId = efforts[effort.selectedItemPosition].id
        background({
            ApiClient(server).createSession(cwd, task, backend, modelId)
        }, { sessionId ->
            startActivity(
                Intent(this, ChatActivity::class.java)
                    .putExtra("server_id", server.id)
                    .putExtra("session_id", sessionId),
            )
            finish()
        }, { error ->
            create.isEnabled = true
            handleApiError(error, server, store) { createSession() }
        })
    }

    private companion object {
        const val CUSTOM_WORKSPACE = "__custom__"
    }
}
