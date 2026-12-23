package com.srstack.srcode

import android.app.Activity
import android.app.Dialog
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.ColorDrawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.text.InputType
import android.text.TextUtils
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.Window
import android.view.WindowManager
import android.widget.*

const val MATCH = ViewGroup.LayoutParams.MATCH_PARENT
const val WRAP = ViewGroup.LayoutParams.WRAP_CONTENT
const val BLUE = 0xff2458d5.toInt()

fun Activity.dp(value: Int) = (value * resources.displayMetrics.density + .5f).toInt()
fun Activity.color(id: Int) = getColor(id)
val Activity.ink get() = color(R.color.ink)
val Activity.muted get() = color(R.color.muted)
val Activity.paper get() = color(R.color.paper)
val Activity.edge get() = color(R.color.edge)
val Activity.accent get() = color(R.color.accent)
val Activity.soft get() = color(R.color.soft)
fun Activity.round(fill: Int, radius: Int = 14, border: Int? = null) = GradientDrawable().apply {
    cornerRadius = dp(radius).toFloat()
    setColor(fill)
    if (border != null) setStroke(dp(1), border)
}
fun Activity.ripple(fill: Int, radius: Int = 14, border: Int? = null) =
    RippleDrawable(ColorStateList.valueOf(0x252f70ff), round(fill, radius, border), round(Color.WHITE, radius))

fun Activity.groupSurface(fill: Int, top: Boolean, bottom: Boolean): RippleDrawable {
    val start = if (top) dp(18).toFloat() else 0f
    val end = if (bottom) dp(18).toFloat() else 0f
    val shape = GradientDrawable().apply {
        cornerRadii = floatArrayOf(start, start, start, start, end, end, end, end)
        setColor(fill)
    }
    return RippleDrawable(ColorStateList.valueOf(0x252f70ff), shape, null)
}

fun Activity.dividerLine() = View(this).apply { setBackgroundColor(edge) }

fun Activity.vertical(x: Int = 0, y: Int = 0) = LinearLayout(this).apply {
    orientation = LinearLayout.VERTICAL
    setPadding(dp(x), dp(y), dp(x), dp(y))
}

fun Activity.horizontal() = LinearLayout(this).apply {
    orientation = LinearLayout.HORIZONTAL
    gravity = Gravity.CENTER_VERTICAL
}

fun LinearLayout.space(size: Int) {
    val px = (size * resources.displayMetrics.density).toInt()
    addView(Space(context), px, px)
}

fun LinearLayout.stretch(view: View, height: Int = WRAP) {
    val params = if (orientation == LinearLayout.VERTICAL) LinearLayout.LayoutParams(MATCH, 0, 1f)
    else LinearLayout.LayoutParams(0, height, 1f)
    addView(view, params)
}

fun Activity.label(value: String, size: Float = 16f, tint: Int = ink, bold: Boolean = false) = TextView(this).apply {
    text = value
    textSize = size
    setTextColor(tint)
    // Keep room for fallback glyphs (CJK, emoji) and scaled type.
    includeFontPadding = true
    setLineSpacing(0f, 1.16f)
    if (bold) typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)
}

fun TextView.single() = apply {
    maxLines = 1
    ellipsize = TextUtils.TruncateAt.END
}

fun Activity.heading(text: String) = label(text, 27f).apply {
    typeface = Typeface.DEFAULT_BOLD
    letterSpacing = -.035f
}

fun Activity.icon(res: Int, tint: Int? = muted) = ImageView(this).apply {
    setImageResource(res)
    if (tint != null) setColorFilter(tint)
}

fun Activity.agentIcon(agent: String) = icon(when (agent) {
    "claude" -> R.drawable.agent_claude
    "codex" -> R.drawable.agent_codex
    "agy" -> R.drawable.agent_antigravity
    "kimi" -> R.drawable.agent_kimi
    "dsh" -> R.drawable.agent_dsh
    "opencode", "opencode2" -> R.drawable.agent_opencode
    "kiro", "kiro-legacy" -> R.drawable.agent_kiro
    "pi" -> R.drawable.agent_pi
    else -> R.drawable.sr_mark
}, null).apply {
    setPadding(dp(5), dp(5), dp(5), dp(5))
    background = round(Color.WHITE, 10)
}

fun Activity.iconAction(res: Int, title: String, primary: Boolean = false, click: () -> Unit) =
    icon(res, if (primary) Color.WHITE else ink).apply {
        contentDescription = title
        setPadding(dp(11), dp(11), dp(11), dp(11))
        background = ripple(if (primary) BLUE else paper, 24, if (primary) null else edge)
        minimumWidth = dp(46)
        minimumHeight = dp(46)
        setOnClickListener { click() }
    }

fun Activity.toolbarButton(res: Int, title: String, click: () -> Unit) =
    iconAction(res, title, click = click).apply {
        tooltipText = title
        background = ripple(Color.TRANSPARENT, 22)
    }

fun Activity.action(text: String, primary: Boolean = true, click: () -> Unit) =
    label(text, 15f, if (primary) Color.WHITE else accent, true).apply {
        gravity = Gravity.CENTER
        minHeight = dp(48)
        setPadding(dp(16), dp(10), dp(16), dp(10))
        background = ripple(if (primary) BLUE else soft, 14)
        setOnClickListener { click() }
    }

fun View.available(enabled: Boolean) {
    isEnabled = enabled
    alpha = if (enabled) 1f else .5f
}

fun Activity.input(prompt: String, multiline: Boolean = false) = EditText(this).apply {
    hint = prompt
    textSize = 16f
    setTextColor(ink)
    setHintTextColor(muted)
    background = round(paper, 14, edge)
    setPadding(dp(14), dp(12), dp(14), dp(12))
    minHeight = dp(48)
    inputType = InputType.TYPE_CLASS_TEXT or if (multiline) InputType.TYPE_TEXT_FLAG_MULTI_LINE else 0
    if (multiline) {
        gravity = Gravity.TOP or Gravity.START
        setLineSpacing(0f, 1.16f)
    } else setSingleLine()
    setOnFocusChangeListener { _, focused -> background = round(paper, 14, if (focused) accent else edge) }
}

fun Activity.bar(title: String) = horizontal().apply {
    addView(iconAction(R.drawable.ic_back, "Back") { finish() })
    space(12)
    stretch(label(title, 21f, ink, true).single())
}

// Android 15 draws modern activities behind both system bars by default.
fun Activity.showScreen(content: View) {
    if (android.os.Build.VERSION.SDK_INT >= 35 && applicationInfo.targetSdkVersion >= 35) {
        val left = content.paddingLeft
        val top = content.paddingTop
        val right = content.paddingRight
        val bottom = content.paddingBottom
        content.setOnApplyWindowInsetsListener { view, window ->
            val insets = window.getInsets(android.view.WindowInsets.Type.systemBars() or
                android.view.WindowInsets.Type.displayCutout() or android.view.WindowInsets.Type.ime())
            view.setPadding(left + insets.left, top + insets.top, right + insets.right, bottom + insets.bottom)
            window
        }
    }
    setContentView(content)
}

fun Activity.sheet(title: String, scroll: Boolean = true, build: LinearLayout.(Dialog) -> Unit): Dialog {
    val dialog = Dialog(this)
    dialog.requestWindowFeature(Window.FEATURE_NO_TITLE)
    val body = vertical(20, 16).apply {
        background = round(paper, 24)
        isFocusableInTouchMode = true
        addView(horizontal().apply {
            stretch(label(title, 21f, ink, true))
            addView(toolbarButton(R.drawable.ic_close, "Close") { dialog.dismiss() })
        })
        space(16)
        build(dialog)
    }
    dialog.setContentView(if (scroll) ScrollView(this).apply { addView(body) } else body)
    dialog.window?.apply {
        setBackgroundDrawable(ColorDrawable(Color.TRANSPARENT))
        setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN)
    }
    // Use the activity bounds, not display pixels (multi-window and foldables).
    val anchor = window.decorView
    fun resize() {
        val wide = anchor.width >= dp(TWO_PANE_DP)
        dialog.window?.apply {
            setGravity(if (wide) Gravity.CENTER else Gravity.BOTTOM)
            setLayout(if (wide) dp(520) else MATCH, WRAP)
        }
    }
    val listener = View.OnLayoutChangeListener { _, l, _, r, _, oldL, _, oldR, _ ->
        if (r - l != oldR - oldL) resize()
    }
    anchor.addOnLayoutChangeListener(listener)
    dialog.setOnDismissListener { anchor.removeOnLayoutChangeListener(listener) }
    dialog.show()
    resize()
    return dialog
}

fun <T> Activity.background(block: () -> T, onSuccess: (T) -> Unit, onError: (Exception) -> Unit) {
    Thread {
        val result = runCatching(block)
        runOnUiThread {
            if (!isFinishing && !isDestroyed) result.fold(onSuccess) {
                if (it is Exception) onError(it) else throw it
            }
        }
    }.start()
}

fun Activity.toast(value: String) = Toast.makeText(this, value, Toast.LENGTH_SHORT).show()

fun Activity.handleApiError(error: Exception, server: ServerConfig, store: ServerStore, retry: () -> Unit): Dialog? {
    if (error !is ApiException || error.status != 401) {
        toast(error.message ?: "Request failed")
        return null
    }
    return sheet("Sign in") { dialog ->
        addView(label(server.url, 15f, if (server.url.startsWith("https:")) accent else color(R.color.danger), true))
        space(16)
        val password = input("Password").apply {
            inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_PASSWORD
        }
        val code = input("Authenticator code").apply {
            inputType = InputType.TYPE_CLASS_NUMBER or InputType.TYPE_NUMBER_VARIATION_PASSWORD
        }
        val useCode = action("Use authenticator code", false) {}
        useCode.setOnClickListener {
            val showCode = code.visibility != View.VISIBLE
            code.visibility = if (showCode) View.VISIBLE else View.GONE
            password.visibility = if (showCode) View.GONE else View.VISIBLE
            (if (showCode) code else password).requestFocus()
            useCode.text = if (showCode) "Use password" else "Use authenticator code"
        }
        code.visibility = View.GONE
        addView(password)
        addView(code)
        val errorText = label("", 14f, color(R.color.danger))
        addView(errorText)
        val submit = action("Sign in") {}
        submit.setOnClickListener {
            val pw = if (password.visibility == View.VISIBLE) password.text.toString() else ""
            val otp = if (code.visibility == View.VISIBLE) code.text.toString() else ""
            submit.available(false)
            val target = server.copy(cookie = "")
            background({ ApiClient(target).login(pw, otp) }, { ok ->
                if (!dialog.isShowing) return@background
                submit.available(true)
                if (ok && store.updateCookie(target)) {
                    server.cookie = target.cookie
                    dialog.dismiss()
                    retry()
                } else errorText.setText(R.string.login_failed)
            }, {
                submit.available(true)
                errorText.text = it.message
            })
        }
        addView(submit)
        space(10)
        addView(useCode)
    }
}

fun Activity.searchBox(hint: String, changed: (String) -> Unit) = input(hint).apply {
    val lens = getDrawable(R.drawable.ic_search)?.mutate()?.apply { setTint(muted) }
    setCompoundDrawablesRelativeWithIntrinsicBounds(lens, null, null, null)
    compoundDrawablePadding = dp(8)
    onChange(changed)
}

fun EditText.onChange(changed: (String) -> Unit) {
    addTextChangedListener(object : android.text.TextWatcher {
        override fun beforeTextChanged(s: CharSequence?, start: Int, count: Int, after: Int) = Unit
        override fun onTextChanged(s: CharSequence?, start: Int, before: Int, count: Int) = Unit
        override fun afterTextChanged(s: android.text.Editable?) = changed(s.toString())
    })
}
