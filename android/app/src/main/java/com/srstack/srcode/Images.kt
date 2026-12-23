package com.srstack.srcode

import android.app.Activity
import android.content.ContentResolver
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.os.Bundle
import android.view.Gravity
import android.view.View
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.ImageView
import android.widget.LinearLayout
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.util.concurrent.Executors

private val imageTypes = mapOf("image/jpeg" to "jpg", "image/png" to "png", "image/gif" to "gif", "image/webp" to "webp")

// Match the server upload ceiling. This also bounds temporary preview files.
internal fun InputStream.copyImageTo(out: OutputStream) {
    val buffer = ByteArray(32 * 1024)
    var remaining = 100 * 1024 * 1024
    while (true) {
        val count = read(buffer)
        if (count < 0) return
        if (count > remaining) throw IOException("Image is too large")
        remaining -= count
        out.write(buffer, 0, count)
    }
}

class PickedImage(private val resolver: ContentResolver, val uri: Uri) {
    fun open() = resolver.openInputStream(uri) ?: throw IOException("Cannot open image")

    fun writeFile(out: OutputStream, boundary: String, index: Int) {
        val type = resolver.getType(uri)
        val extension = imageTypes[type] ?: throw IOException("Choose a PNG, JPEG, GIF or WebP image")
        out.line("--$boundary")
        out.line("Content-Disposition: form-data; name=\"file\"; filename=\"image_$index.$extension\"")
        out.line("Content-Type: $type")
        out.line("")
        open().use { it.copyImageTo(out) }
        out.line("")
    }
}

private fun OutputStream.line(value: String) = write((value + "\r\n").toByteArray())

internal fun OutputStream.writeImages(images: List<PickedImage>, boundary: String, session: String?) {
    if (session != null) {
        line("--$boundary")
        line("Content-Disposition: form-data; name=\"session\"")
        line("")
        line(session)
    }
    images.forEachIndexed { i, image -> image.writeFile(this, boundary, i + 1) }
    line("--$boundary--")
}

// Memory usage depends on the preview dimensions, not a camera's full resolution.
private fun PickedImage.thumbnail(): Bitmap? {
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    open().use { BitmapFactory.decodeStream(it, null, options) }
    options.inSampleSize = 1
    while (maxOf(options.outWidth, options.outHeight) / options.inSampleSize > 240) options.inSampleSize *= 2
    options.inJustDecodeBounds = false
    return open().use { BitmapFactory.decodeStream(it, null, options) }
}

internal fun preview(file: File, longest: Int = 1600): Bitmap {
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(file.path, options)
    val size = maxOf(options.outWidth, options.outHeight)
    options.inSampleSize = 1
    while (size / options.inSampleSize > longest) options.inSampleSize *= 2
    options.inJustDecodeBounds = false
    return BitmapFactory.decodeFile(file.path, options) ?: throw IOException("Cannot preview this image")
}

fun Activity.showImage(name: String, replace: (() -> Unit)? = null, fetch: (File) -> Unit) {
    sheet(name) { dialog ->
        if (replace != null) {
            addView(action("Replace image", false) { dialog.dismiss(); replace() })
            space(8)
        }
        val progress = label("Loading image…", 14f, muted)
        addView(progress)
        background({
            val file = File.createTempFile("preview", null, cacheDir)
            try { fetch(file); preview(file) } finally { file.delete() }
        }, { image ->
            if (dialog.isShowing) {
                progress.visibility = View.GONE
                addView(ImageView(this@showImage).apply {
                    contentDescription = name
                    adjustViewBounds = true
                    setImageBitmap(image)
                }, MATCH, WRAP)
            }
        }, { progress.text = it.message })
    }
}

// Some pickers return both a single URI and ClipData for the same selection.
internal fun <T> mergeSelection(current: List<T>, picked: List<T>, replace: T?): List<T> {
    if (replace == null) return (current + picked).distinct()
    val replacement = picked.firstOrNull() ?: return current
    if (replacement in current) return current
    return current.map { if (it == replace) replacement else it }
}

abstract class ComposerActivity : Activity() {
    internal var attachments: List<PickedImage> = emptyList()
        private set
    internal lateinit var attachmentRow: LinearLayout
    internal lateinit var pick: ImageView
    private var replacing: String? = null
    private val thumbnails = Executors.newFixedThreadPool(2)
    @Volatile private var selection = 0

    override fun onDestroy() {
        thumbnails.shutdownNow()
        super.onDestroy()
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        attachmentRow = horizontal()
        pick = toolbarButton(R.drawable.ic_photo, "Attach images") { chooseImages() }
        replacing = state?.getString("replacing")
        restoreImages(state)
    }

    private fun chooseImages(replace: PickedImage? = null) {
        val intent = Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = "image/*"
            putExtra(Intent.EXTRA_ALLOW_MULTIPLE, replace == null)
            putExtra(Intent.EXTRA_MIME_TYPES, imageTypes.keys.toTypedArray())
        }
        replacing = replace?.uri?.toString()
        try { startActivityForResult(intent, PICK_IMAGE) }
        catch (_: android.content.ActivityNotFoundException) { toast("No image picker installed") }
    }

    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != PICK_IMAGE) return
        val target = replacing
        replacing = null
        if (resultCode != RESULT_OK || data == null) return
        val selected = buildList {
            data.clipData?.let { clip ->
                for (i in 0 until clip.itemCount) clip.getItemAt(i).uri?.let { add(it) }
            }
            data.data?.let { add(it) }
        }.filter { it.scheme == "content" }
        if (selected.isEmpty()) return
        val current = attachments.map { it.uri }
        val next = mergeSelection(current, selected, target?.let(Uri::parse))
        if (next != current) setImages(next.map { PickedImage(contentResolver, it) })
    }

    override fun onSaveInstanceState(out: Bundle) {
        super.onSaveInstanceState(out)
        out.putString("replacing", replacing)
        saveImages(out)
    }

    internal fun saveImages(out: Bundle) {
        out.putStringArrayList("images", ArrayList(attachments.map { it.uri.toString() }))
    }

    internal fun restoreImages(draft: Bundle?) {
        setImages(draft?.getStringArrayList("images").orEmpty().map { PickedImage(contentResolver, Uri.parse(it)) })
    }

    internal fun setImages(images: List<PickedImage>) {
        if (isDestroyed) return
        val revision = ++selection
        attachments = images
        attachmentRow.removeAllViews()
        attachmentRow.visibility = if (images.isEmpty()) View.GONE else View.VISIBLE
        if (images.isNotEmpty()) {
            val strip = horizontal()
            val scroll = HorizontalScrollView(this).apply { addView(strip) }
            attachmentRow.stretch(scroll)
            images.forEachIndexed { index, image ->
                val name = "Image ${index + 1}"
                val card = FrameLayout(this)
                val thumb = icon(R.drawable.ic_photo, null).apply {
                    scaleType = ImageView.ScaleType.CENTER_CROP
                    background = round(soft, 12)
                    clipToOutline = true
                    contentDescription = name
                    setOnClickListener {
                        showImage("$name of ${images.size}", { chooseImages(image) }) { file ->
                            image.open().use { source -> file.outputStream().use { source.copyImageTo(it) } }
                        }
                    }
                }
                card.addView(thumb, FrameLayout.LayoutParams(dp(66), dp(66), Gravity.BOTTOM or Gravity.START))
                card.addView(icon(R.drawable.ic_close, ink).apply {
                    contentDescription = "Remove image ${index + 1}"
                    background = ripple(paper, 18, edge)
                    setPadding(dp(8), dp(8), dp(8), dp(8))
                    setOnClickListener { setImages(attachments - image) }
                }, FrameLayout.LayoutParams(dp(34), dp(34), Gravity.TOP or Gravity.END))
                strip.addView(card, dp(76), dp(76))
                strip.space(6)
                thumbnails.execute {
                    if (revision != selection) return@execute
                    val bitmap = runCatching { image.thumbnail() }.getOrNull() ?: return@execute
                    runOnUiThread {
                        if (!isDestroyed && revision == selection) thumb.setImageBitmap(bitmap)
                    }
                }
            }
            strip.addView(action("+ Add", false) { chooseImages() }.apply {
                contentDescription = "Add more images, ${images.size} selected"
                setPadding(dp(10), 0, dp(10), 0)
            })
            attachmentRow.setPadding(0, 0, 0, dp(8))
        }
        onAttachmentChanged()
    }

    protected open fun onAttachmentChanged() = Unit
    private companion object { const val PICK_IMAGE = 17 }
}
