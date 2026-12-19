package com.srstack.srcode

import android.app.Activity
import android.app.AlertDialog
import android.graphics.Color
import android.text.InputType
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast

fun Activity.dp(value: Int): Int = (value * resources.displayMetrics.density).toInt()

fun Activity.vertical(): LinearLayout = LinearLayout(this).apply {
    orientation = LinearLayout.VERTICAL
    setPadding(dp(20), dp(12), dp(20), dp(12))
}

fun Activity.horizontal(): LinearLayout = LinearLayout(this).apply {
    orientation = LinearLayout.HORIZONTAL
    gravity = Gravity.CENTER_VERTICAL
}

fun Activity.label(value: String, size: Float = 16f): TextView = TextView(this).apply {
    text = value
    textSize = size
    setTextColor(Color.rgb(32, 35, 42))
    setPadding(0, dp(6), 0, dp(6))
}

fun Activity.action(value: String, onClick: () -> Unit): Button = Button(this).apply {
    text = value
    isAllCaps = false
    setOnClickListener { onClick() }
}

fun Activity.input(hint: String, multiline: Boolean = false): EditText = EditText(this).apply {
    this.hint = hint
    textSize = 16f
    inputType = if (multiline) {
        InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_FLAG_MULTI_LINE
    } else {
        InputType.TYPE_CLASS_TEXT
    }
    minLines = if (multiline) 4 else 1
}

fun Activity.errorText(): TextView = label("", 14f).apply {
    setTextColor(Color.rgb(180, 35, 45))
    visibility = View.GONE
}

fun <T> Activity.background(block: () -> T, onSuccess: (T) -> Unit, onError: (Exception) -> Unit) {
    Thread {
        try {
            val result = block()
            runOnUiThread {
                if (!isFinishing) onSuccess(result)
            }
        } catch (error: Exception) {
            runOnUiThread {
                if (!isFinishing) onError(error)
            }
        }
    }.start()
}

fun Activity.showError(error: Exception) {
    AlertDialog.Builder(this)
        .setTitle("Request failed")
        .setMessage(error.message ?: error.javaClass.simpleName)
        .setPositiveButton("OK", null)
        .show()
}

fun Activity.handleApiError(error: Exception, server: ServerConfig, store: ServerStore, retry: () -> Unit) {
    if (error is ApiException && error.status == 401) {
        showLogin(server, store, retry)
    } else {
        showError(error)
    }
}

fun Activity.showLogin(server: ServerConfig, store: ServerStore, onSuccess: () -> Unit) {
    val form = vertical()
    val password = input("Password").apply {
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
    }
    val code = input("2FA code (if enabled)").apply {
        inputType = InputType.TYPE_CLASS_NUMBER
    }
    val error = errorText()
    form.addView(password)
    form.addView(code)
    form.addView(error)
    val dialog = AlertDialog.Builder(this)
        .setTitle("Sign in to ${server.name}")
        .setView(form)
        .setPositiveButton("Sign in", null)
        .setNegativeButton("Cancel", null)
        .create()
    dialog.setOnShowListener {
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener {
            error.visibility = View.GONE
            background({
                val client = ApiClient(server)
                client.login(password.text.toString(), code.text.toString())
            }, { success ->
                if (success) {
                    store.updateCookie(server.id, server.cookie)
                    dialog.dismiss()
                    onSuccess()
                } else {
                    error.text = "Invalid credentials"
                    error.visibility = View.VISIBLE
                }
            }, { failure ->
                error.text = failure.message
                error.visibility = View.VISIBLE
            })
        }
    }
    dialog.show()
}

fun Activity.toast(value: String) {
    Toast.makeText(this, value, Toast.LENGTH_SHORT).show()
}

fun ViewGroup.addWeighted(view: View, weight: Float = 1f) {
    addView(view, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, weight))
}
