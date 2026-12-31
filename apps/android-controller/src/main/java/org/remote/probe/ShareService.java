package org.remote.probe;

import android.Manifest;
import android.app.Activity;
import android.app.KeyguardManager;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.media.projection.MediaProjection;
import android.media.projection.MediaProjectionManager;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.PowerManager;

// All fields except the transport's internal state are confined to the main
// looper in :sharing. Permission results never go into a sticky service
// intent, persisted preferences, or another process.
public final class ShareService extends Service {
    private static final String CHANNEL = "visible-screen-share-v1";
    private static final String STOP = "org.remote.probe.END_SHARE";
    private static final int NOTICE = 318;
    private static Pending waiting;
    private static ShareService active;
    private static String status = "共享已结束";
    private record Pending(ShareRoom room, Intent permission, boolean playback) { }

    private final Handler main = new Handler(Looper.getMainLooper());
    private ShareRoom room;
    private long handle;
    private boolean listening, started, ended;
    private MediaProjection projection;
    private ShareEncoder encoder;
    private ShareAudio sound;
    private boolean allowPlayback;
    private SharePointer pointer;
    private boolean pointerRevoked, visible = true;
    private final Runnable pollPointer = this::drawPointer;
    private int width, height;
    private final BroadcastReceiver screen = new BroadcastReceiver() {
        @Override public void onReceive(Context context, Intent intent) {
            if (Intent.ACTION_SCREEN_OFF.equals(intent.getAction())) stop("已在息屏时停止共享");
        }
    };
    private final MediaProjection.Callback callback = new MediaProjection.Callback() {
        @Override public void onStop() { stop("系统已停止共享"); }
        @Override public void onCapturedContentResize(int w, int h) {
            if (width != w || height != h) revokePointer();
            width = w;
            height = h;
            if (encoder != null) encoder.resize(w, h);
        }
        @Override public void onCapturedContentVisibilityChanged(boolean shown) {
            visible = shown;
            if (!shown) revokePointer();
        }
    };

    static boolean notifications(Context context) {
        var manager = context.getSystemService(NotificationManager.class);
        manager.createNotificationChannel(new NotificationChannel(CHANNEL, "屏幕共享", NotificationManager.IMPORTANCE_LOW));
        return notificationsEnabled(manager);
    }

    static boolean running() { return active != null || waiting != null; }
    static String label() { return status; }

    static boolean canListen() { return active != null && active.allowPlayback; }

    static boolean marking() { return active != null && active.pointer != null; }

    static boolean canMark() {
        if (active == null || !active.started || active.pointerRevoked || !active.visible) return false;
        try { return SharePointer.supported(active, active.width, active.height); }
        catch (RuntimeException unsupported) { return false; }
    }

    // A confirmation belongs to exactly one projection. A delayed dialog
    // result can never enable marking for a replacement invitation.
    static long pointerSession() { return canMark() ? active.handle : 0; }

    static boolean allowPointer(long session) {
        if (session == 0 || session != pointerSession() || marking() || !active.unlocked()) return false;
        try {
            var overlay = new SharePointer(active, active.main);
            if (!ShareTransport.setPointer(session, true)) return false;
            active.pointer = overlay;
            active.updateNotice();
            active.main.post(active.pollPointer);
            return true;
        } catch (RuntimeException unsupported) {
            if (active != null) active.revokePointer();
            return false;
        }
    }

    static void stopPointer() { if (active != null) active.revokePointer(); }

    private void revokePointer() {
        if (pointer == null) return;
        pointerRevoked = true;
        main.removeCallbacks(pollPointer);
        pointer.clear();
        pointer = null;
        if (!ended) {
            ShareTransport.setPointer(handle, false);
            updateNotice();
        }
    }

    private void drawPointer() {
        if (ended || pointer == null) return;
        long value = ShareTransport.takePointer(handle);
        if (value != 0) {
            if (!canMark() || !unlocked()) { revokePointer(); return; }
            try { pointer.point(value - 1); }
            catch (RuntimeException unavailable) { revokePointer(); return; }
        }
        main.postDelayed(pollPointer, 80);
    }

    static void mute() {
        if (active == null || !active.allowPlayback) return;
        active.allowPlayback = false;
        ShareTransport.revokeAudio(active.handle);
        active.updateSound(0);
        active.updateNotice();
    }

    static boolean begin(Activity source, ShareRoom room, Intent permission, boolean playback) {
        if (running() || !notifications(source) || !room.current()) return false;
        status = "正在连接观看者…";
        Pending pending = new Pending(room, permission, playback);
        waiting = pending;
        try {
            source.startForegroundService(new Intent(source, ShareService.class));
            new Handler(Looper.getMainLooper()).postDelayed(() -> {
                if (waiting == pending) finishSharing();
            }, 8000);
            return true;
        } catch (RuntimeException failure) {
            waiting = null;
            return false;
        }
    }

    static void finishSharing() {
        if (waiting != null) {
            waiting.room().cancel();
            waiting = null;
            status = "共享未开始";
        }
        if (active != null) active.stop("已停止共享");
    }

    private Notification notification() {
        int flags = PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT;
        var stop = PendingIntent.getService(this, 1, new Intent(this, ShareService.class).setAction(STOP), flags);
        var show = PendingIntent.getActivity(this, 2, new Intent(this, ShareActivity.class)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_SINGLE_TOP), flags);
        var builder = new Notification.Builder(this, CHANNEL)
                .setSmallIcon(android.R.drawable.ic_menu_view)
                .setContentTitle("Remote · 正在共享手机屏幕")
                .setContentText(sound != null && !sound.finished ? "正在发送应用声音，点此返回或停止共享"
                        : allowPlayback ? "本次允许共享应用声音，点此返回或停止共享" : "仅供观看，点此返回或停止共享")
                .setContentIntent(show).setDeleteIntent(stop).setOngoing(true).setOnlyAlertOnce(true)
                .setCategory(Notification.CATEGORY_SERVICE)
                .addAction(new Notification.Action.Builder(null, "停止共享", stop).build());
        if (pointer != null) builder.setSubText("已允许远端标注");
        if (Build.VERSION.SDK_INT >= 31) builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        return builder.build();
    }

    private void updateNotice() {
        getSystemService(NotificationManager.class).notify(NOTICE, notification());
    }

    private boolean playbackPermission() {
        return checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED;
    }

    private void updateSound(int state) {
        int request = handle != 0 ? ShareTransport.audioRequest(handle) : 0;
        if (allowPlayback && !playbackPermission()) {
            allowPlayback = false;
            ShareTransport.revokeAudio(handle);
            updateNotice();
        }
        if (!allowPlayback && request > 0) {
            ShareTransport.audioError(handle, request);
            request = 0;
        }
        if (state <= 0) request = 0;
        if (sound != null && (sound.request != request || sound.finished)) {
            sound.close();
            if (!sound.finished) return;
            sound = null;
            updateNotice();
        }
        if (request > 0 && sound == null && allowPlayback) {
            sound = new ShareAudio(projection, handle, request);
            updateNotice();
            sound.start();
        }
    }

    private boolean unlocked() {
        return getSystemService(PowerManager.class).isInteractive() &&
                !getSystemService(KeyguardManager.class).isKeyguardLocked();
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null || STOP.equals(intent.getAction())) {
            finishSharing();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (active != null) return START_NOT_STICKY;
        Pending pending = waiting;
        waiting = null;
        if (pending == null || ended) {
            if (pending != null) pending.room().cancel();
            stopSelf();
            return START_NOT_STICKY;
        }
        room = pending.room();
        allowPlayback = pending.playback() && playbackPermission();
        active = this;
        try {
            if (!notifications(this) || !unlocked() || !room.current()) throw new IllegalStateException();
            startForeground(NOTICE, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION);
            IntentFilter off = new IntentFilter(Intent.ACTION_SCREEN_OFF);
            if (Build.VERSION.SDK_INT >= 33) registerReceiver(screen, off, Context.RECEIVER_NOT_EXPORTED);
            else registerReceiver(screen, off);
            listening = true;
            projection = getSystemService(MediaProjectionManager.class)
                    .getMediaProjection(Activity.RESULT_OK, pending.permission());
            projection.registerCallback(callback, main);
            final long id = handle = ShareTransport.open(allowPlayback);
            if (id == 0) throw new IllegalStateException();
            new Thread(() -> {
                try { room.answer(id); }
                catch (Exception | LinkageError denied) { main.post(() -> stop("未能连接观看者")); }
            }, "share-answer").start();
            main.post(this::monitor);
        } catch (RuntimeException | LinkageError unavailable) {
            stop("手机暂时无法共享屏幕");
        }
        return START_NOT_STICKY;
    }

    private void monitor() {
        if (ended) return;
        if (!unlocked() || !notificationsEnabled(getSystemService(NotificationManager.class))) { stop("手机不再允许共享"); return; }
        int state = ShareTransport.state(handle);
        if (state < 0) { stop("观看者已离开或网络中断"); return; }
        if (pointer != null && (state == 0 || !canMark())) revokePointer();
        if (state > 0 && encoder == null) {
            started = true;
            encoder = new ShareEncoder(this, projection, handle, () -> main.post(() -> stop("手机编码器不可用")));
            encoder.resize(width, height);
        }
        if (encoder != null) encoder.update(state);
        updateSound(state);
        status = state > 0 ? (sound != null && !sound.finished ? "正在共享手机屏幕和应用声音" : "正在共享手机屏幕")
                : started ? "正在等待网络恢复…" : "正在连接观看者…";
        main.postDelayed(this::monitor, 350);
    }

    private static boolean notificationsEnabled(NotificationManager manager) {
        var channel = manager.getNotificationChannel(CHANNEL);
        return manager.areNotificationsEnabled() && channel != null &&
                channel.getImportance() >= NotificationManager.IMPORTANCE_LOW;
    }

    private void stop(String reason) {
        if (ended) return;
        ended = true;
        revokePointer();
        main.removeCallbacksAndMessages(null);
        if (sound != null) sound.close();
        if (handle != 0) ShareTransport.close(handle);
        if (room != null) room.cancel();
        if (encoder != null) encoder.close();
        if (projection != null) {
            projection.unregisterCallback(callback);
            try { projection.stop(); } catch (RuntimeException ignored) { /* already revoked */ }
        }
        if (listening) unregisterReceiver(screen);
        if (active == this) { active = null; status = reason; }
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
    }

    @Override public void onTaskRemoved(Intent rootIntent) { stop("已退出共享"); }
    @Override public void onDestroy() {
        stop("共享已结束");
        super.onDestroy();
    }
    @Override public IBinder onBind(Intent intent) { return null; }
}
