package com.srstack.srcode

import android.app.Activity
import android.content.ContentResolver
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.os.Bundle
import android.view.View
import android.widget.ImageView
import android.widget.LinearLayout
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream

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

    fun write(out: OutputStream, boundary: String, session: String?) {
        val type = resolver.getType(uri)
        val extension = imageTypes[type] ?: throw IOException("Choose a PNG, JPEG, GIF or WebP image")
        fun line(value: String) = out.write((value + "\r\n").toByteArray())
        if (session != null) {
            line("--$boundary")
            line("Content-Disposition: form-data; name=\"session\"")
            line("")
            line(session)
        }
        line("--$boundary")
        line("Content-Disposition: form-data; name=\"file\"; filename=\"image.$extension\"")
        line("Content-Type: $type")
        line("")
        open().use { it.copyImageTo(out) }
        line("")
        line("--$boundary--")
    }
}

// Memory usage depends on the preview dimensions, not a camera's full resolution.
private fun preview(file: File): Bitmap {
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(file.path, options)
    val size = maxOf(options.outWidth, options.outHeight)
    options.inSampleSize = 1
    while (size / options.inSampleSize > 1600) options.inSampleSize *= 2
    options.inJustDecodeBounds = false
    return BitmapFactory.decodeFile(file.path, options) ?: throw IOException("Cannot preview this image")
}

fun Activity.showImage(name: String, fetch: (File) -> Unit) {
    sheet(name) { dialog ->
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

abstract class ComposerActivity : Activity() {
    protected var attachment: PickedImage? = null
        private set
    protected lateinit var attachmentRow: LinearLayout
    protected lateinit var pick: ImageView

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        attachmentRow = horizontal()
        pick = iconAction(R.drawable.ic_photo, "Attach image") {
            val intent = Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
                addCategory(Intent.CATEGORY_OPENABLE)
                type = "image/*"
                putExtra(Intent.EXTRA_MIME_TYPES, imageTypes.keys.toTypedArray())
            }
            try { startActivityForResult(intent, PICK_IMAGE) }
            catch (_: android.content.ActivityNotFoundException) { toast("No image picker installed") }
        }
        selectImage(state?.getString("image")?.let { Uri.parse(it) })
    }

    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == PICK_IMAGE && resultCode == RESULT_OK) selectImage(data?.data)
    }

    override fun onSaveInstanceState(out: Bundle) {
        super.onSaveInstanceState(out)
        out.putString("image", attachment?.uri?.toString())
    }

    protected fun selectImage(uri: Uri?) {
        val image = uri?.takeIf { it.scheme == "content" }?.let { PickedImage(contentResolver, it) }
        attachment = image
        attachmentRow.removeAllViews()
        attachmentRow.visibility = if (image == null) View.GONE else View.VISIBLE
        if (image != null) {
            attachmentRow.stretch(action("Preview attached image", false) {
                showImage("Selected image") { file ->
                    image.open().use { source -> file.outputStream().use { source.copyImageTo(it) } }
                }
            })
            attachmentRow.space(8)
            attachmentRow.addView(iconAction(R.drawable.ic_close, "Remove image") { selectImage(null) })
        }
        onAttachmentChanged()
    }

    protected open fun onAttachmentChanged() = Unit
    private companion object { const val PICK_IMAGE = 17 }
}
