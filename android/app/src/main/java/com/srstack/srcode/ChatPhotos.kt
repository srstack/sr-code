package com.srstack.srcode

import android.app.Activity
import android.graphics.Bitmap
import android.util.LruCache
import android.view.Gravity
import android.widget.ImageView
import android.widget.LinearLayout
import java.io.File
import java.util.concurrent.Executors

// Scoped to one open conversation. Only fetch references on the session's
// authenticated image route, never arbitrary URLs found in message text.
internal class ChatPhotos(private val host: Activity, private val api: ApiClient, private val session: String) {
    private val executor = Executors.newFixedThreadPool(2)
    private val cache = object : LruCache<Upload, Bitmap>(6 * 1024 * 1024) {
        override fun sizeOf(key: Upload, value: Bitmap) = value.allocationByteCount
    }
    private val waiting = mutableMapOf<Upload, MutableSet<ImageView>>()

    fun close() {
        executor.shutdownNow()
        waiting.clear()
        cache.evictAll()
    }

    private fun load(file: Upload, view: ImageView) {
        if (executor.isShutdown) return
        cache.get(file)?.let { view.setImageBitmap(it); return }
        waiting[file]?.let { it.add(view); return }
        waiting[file] = mutableSetOf(view)
        executor.execute {
            val bitmap = runCatching {
                val temp = File.createTempFile("thumb", null, host.cacheDir)
                try {
                    api.download(session, file, temp)
                    preview(temp, 480)
                } finally { temp.delete() }
            }.getOrNull()
            host.runOnUiThread {
                val targets = waiting.remove(file) ?: return@runOnUiThread
                if (bitmap != null) cache.put(file, bitmap)
                for (target in targets) {
                    if (bitmap != null) target.setImageBitmap(bitmap)
                    else target.contentDescription = "Open image · ${file.name}"
                }
            }
        }
    }

    fun append(parent: LinearLayout, photos: List<Upload>) = with(host) {
        val width = if (photos.size == 1) 192 else 106
        for (pair in photos.chunked(2)) {
            val strip = horizontal()
            for (file in pair) {
                if (strip.childCount > 0) strip.space(4)
                val tile = icon(R.drawable.ic_photo, null).apply {
                    background = round(soft, 14)
                    clipToOutline = true
                    scaleType = ImageView.ScaleType.CENTER_CROP
                    contentDescription = "View image · ${file.name}"
                    setOnClickListener {
                        host.showImage(file.name) { api.download(session, file, it) }
                    }
                }
                tile.addOnAttachStateChangeListener(object : android.view.View.OnAttachStateChangeListener {
                    override fun onViewAttachedToWindow(v: android.view.View) = load(file, tile)
                    override fun onViewDetachedFromWindow(v: android.view.View) { waiting[file]?.remove(tile) }
                })
                strip.addView(tile, dp(width), dp(if (photos.size == 1) 148 else width))
            }
            parent.space(4)
            parent.addView(strip, LinearLayout.LayoutParams(WRAP, WRAP).apply { gravity = Gravity.END })
        }
    }
}
