package org.romate.probe;

import android.content.Context;
import android.hardware.display.DisplayManager;
import android.hardware.display.VirtualDisplay;
import android.media.MediaCodec;
import android.media.MediaCodecInfo;
import android.media.MediaCodecList;
import android.media.MediaFormat;
import android.media.projection.MediaProjection;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.SystemClock;
import android.util.DisplayMetrics;
import android.view.Display;
import android.view.Surface;

import java.nio.ByteBuffer;
import java.util.ArrayList;
import java.util.Comparator;

// Surface-to-encoder. The app does not read pixels, save a recording,
// capture microphone audio or request access to protected surfaces.
final class ShareEncoder extends MediaCodec.Callback implements DisplayManager.DisplayListener {
    private static final String AVC = MediaFormat.MIMETYPE_VIDEO_AVC;
    private final HandlerThread thread = new HandlerThread("phone-video");
    private final Handler worker;
    private final DisplayManager displays;
    private final MediaProjection projection;
    private final Runnable failed;
    private final long handle;
    private final ByteBuffer refresh = ByteBuffer.allocateDirect(ShareTransport.MAX_FRAME);
    private volatile boolean closed;
    private VirtualDisplay display;
    private Surface surface;
    private MediaCodec codec;
    private int width, height, kbps = 1280;
    private byte[] header = new byte[0];
    private long lastRefresh, lastRate;
    private boolean keyNeeded, sending = true;

    ShareEncoder(Context context, MediaProjection projection, long handle, Runnable failed) {
        displays = context.getSystemService(DisplayManager.class);
        this.projection = projection;
        this.handle = handle;
        this.failed = failed;
        thread.start();
        worker = new Handler(thread.getLooper());
        if (Build.VERSION.SDK_INT < 34) displays.registerDisplayListener(this, worker);
    }

    @Override public void onDisplayAdded(int id) { }
    @Override public void onDisplayRemoved(int id) { }
    @Override public void onDisplayChanged(int id) { if (id == Display.DEFAULT_DISPLAY) resize(0, 0); }

    void resize(int w, int h) {
        if (!closed) worker.post(() -> {
            if (closed) return;
            try { configure(w, h); }
            catch (Exception problem) { failed.run(); }
        });
    }

    private void configure(int w, int h) throws Exception {
        var metrics = new DisplayMetrics();
        displays.getDisplay(Display.DEFAULT_DISPLAY).getRealMetrics(metrics);
        if (w < 1 || h < 1) { w = metrics.widthPixels; h = metrics.heightPixels; }
        if (w < 1 || h < 1 || w > 16384 || h > 16384) throw new IllegalArgumentException();
        double scale = Math.min(1, Math.min(1280.0 / Math.max(w, h), 720.0 / Math.min(w, h)));
        int x = Math.max(96, (int) (w * scale) / 16 * 16);
        int y = Math.max(96, (int) (h * scale) / 16 * 16);
        if (x == width && y == height) return;
        if (display != null) display.setSurface(null);
        releaseCodec();
        width = x;
        height = y;
        var candidates = new ArrayList<MediaCodecInfo>();
        for (var info : new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos()) {
            if (!info.isEncoder() || info.isAlias()) continue;
            for (var type : info.getSupportedTypes()) if (AVC.equalsIgnoreCase(type)) candidates.add(info);
        }
        candidates.sort(Comparator.comparing(info -> !info.isHardwareAccelerated()));
        for (var info : candidates) {
            try {
                MediaFormat f = MediaFormat.createVideoFormat(AVC, width, height);
                f.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface);
                f.setInteger(MediaFormat.KEY_PROFILE, MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline);
                f.setInteger(MediaFormat.KEY_BIT_RATE, kbps * 1000);
                f.setInteger(MediaFormat.KEY_FRAME_RATE, 24);
                f.setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 3);
                f.setFloat(MediaFormat.KEY_MAX_FPS_TO_ENCODER, 24f);
                f.setLong(MediaFormat.KEY_REPEAT_PREVIOUS_FRAME_AFTER, 400000);
                if (info.getCapabilitiesForType(AVC).getEncoderCapabilities()
                        .isBitrateModeSupported(MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_CBR)) {
                    f.setInteger(MediaFormat.KEY_BITRATE_MODE, MediaCodecInfo.EncoderCapabilities.BITRATE_MODE_CBR);
                }
                codec = MediaCodec.createByCodecName(info.getName());
                codec.setCallback(this, worker);
                codec.configure(f, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE);
                surface = codec.createInputSurface();
                codec.start();
                break;
            } catch (Exception unavailable) { releaseCodec(); }
        }
        if (codec == null) throw new IllegalStateException("No AVC surface encoder");
        if (closed) return;
        // Android 14+ allows a single createVirtualDisplay per grant.
        if (display == null) {
            display = projection.createVirtualDisplay("Romate", width, height, metrics.densityDpi,
                    DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, surface, null, worker);
            if (display == null) throw new IllegalStateException("No projection display");
        } else {
            display.resize(width, height, metrics.densityDpi);
            display.setSurface(surface);
        }
    }

    void update(int state) {
        if (closed) return;
        worker.post(() -> {
            if (closed || codec == null) return;
            if (state == 0) { sending = false; return; }
            keyNeeded |= !sending || (state & ShareTransport.KEYFRAME) != 0;
            sending = true;
            int rate = state & 65535;
            long now = SystemClock.elapsedRealtime();
            if (Math.abs(rate - kbps) * 10 >= kbps && now - lastRate >= 900) {
                var change = new Bundle();
                change.putInt(MediaCodec.PARAMETER_KEY_VIDEO_BITRATE, rate * 1000);
                try { codec.setParameters(change); kbps = rate; }
                catch (RuntimeException unsupported) { /* codec retains current rate */ }
                lastRate = now;
            }
            if (keyNeeded && now - lastRefresh >= 800) {
                var request = new Bundle();
                request.putInt(MediaCodec.PARAMETER_KEY_REQUEST_SYNC_FRAME, 0);
                try { codec.setParameters(request); }
                catch (RuntimeException unsupported) { /* periodic refresh remains enabled */ }
                keyNeeded = false;
                lastRefresh = now;
            }
        });
    }

    @Override public void onInputBufferAvailable(MediaCodec sender, int index) { }
    @Override public void onError(MediaCodec sender, MediaCodec.CodecException error) {
        if (!closed && sender == codec) failed.run();
    }

    @Override public void onOutputFormatChanged(MediaCodec sender, MediaFormat format) {
        if (closed || sender != codec) return;
        var buffer = ByteBuffer.allocate(16384);
        for (String key : new String[]{"csd-0", "csd-1"}) {
            ByteBuffer config = format.getByteBuffer(key);
            if (config == null) continue;
            if (config.remaining() > buffer.remaining()) { failed.run(); return; }
            buffer.put(config.duplicate());
        }
        if (buffer.position() > 0) {
            header = new byte[buffer.position()];
            buffer.flip().get(header);
        }
    }

    @Override public void onOutputBufferAvailable(MediaCodec sender, int index, MediaCodec.BufferInfo info) {
        if (sender != codec) return;
        try {
            if (closed || info.size <= 0) return;
            ByteBuffer src = sender.getOutputBuffer(index);
            if (src == null || info.size > src.remaining()) { failed.run(); return; }
            if ((info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0) {
                if (info.size > 16384) { failed.run(); return; }
                header = new byte[info.size];
                src.get(header);
                return;
            }
            if (!sending) return;
            boolean key = (info.flags & MediaCodec.BUFFER_FLAG_KEY_FRAME) != 0;
            int prefix = key ? header.length : 0;
            if (info.size > ShareTransport.MAX_FRAME - prefix) { failed.run(); return; }
            if (prefix != 0 || !src.isDirect()) {
                refresh.clear();
                if (key) refresh.put(header);
                refresh.put(src).flip();
                src = refresh;
            }
            if (!ShareTransport.frame(handle, src, src.position(), src.remaining(), info.presentationTimeUs)) {
                keyNeeded = true;
            }
        } catch (RuntimeException error) { if (!closed) failed.run(); }
        finally {
            try { sender.releaseOutputBuffer(index, false); }
            catch (RuntimeException error) { if (!closed) failed.run(); }
        }
    }

    private void releaseCodec() {
        var previous = codec;
        codec = null;
        if (previous != null) {
            try { previous.release(); } catch (RuntimeException ignored) { }
        }
        if (surface != null) { surface.release(); surface = null; }
        header = new byte[0];
    }

    void close() {
        closed = true;
        if (Build.VERSION.SDK_INT < 34) displays.unregisterDisplayListener(this);
        worker.postAtFrontOfQueue(() -> {
            try { if (display != null) display.release(); }
            finally {
                releaseCodec();
                thread.quitSafely();
            }
        });
    }
}
