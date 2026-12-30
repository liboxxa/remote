package org.romate.probe;

import android.app.Activity;
import android.app.PendingIntent;
import android.app.PictureInPictureParams;
import android.app.RemoteAction;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.PackageManager;
import android.graphics.drawable.Icon;
import android.os.Build;
import android.util.Rational;

import java.util.ArrayList;
import java.util.UUID;

// Visible system PiP only. Do not use an overlay, service or background
// permission. Action intents expire with this one view of one session.
final class MiniSession implements AutoCloseable {
    private final Activity owner;
    private final String action = "org.romate.probe.MINI." + UUID.randomUUID();
    private final BroadcastReceiver commands;
    private final PendingIntent toggle, disconnect;
    private boolean closed;

    static boolean supported(Activity activity) {
        return activity.getPackageManager().hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE);
    }

    MiniSession(Activity owner, Runnable sound, Runnable stop) {
        this.owner = owner;
        commands = new BroadcastReceiver() {
            @Override public void onReceive(Context context, Intent command) {
                if (closed || !action.equals(command.getAction()) || !owner.isInPictureInPictureMode()) return;
                switch (command.getIntExtra("command", 0)) {
                    case 1 -> sound.run();
                    case 2 -> stop.run();
                }
            }
        };
        toggle = createCommand(1);
        disconnect = createCommand(2);
        var filter = new IntentFilter(action);
        if (Build.VERSION.SDK_INT >= 33) owner.registerReceiver(commands, filter, Context.RECEIVER_NOT_EXPORTED);
        else owner.registerReceiver(commands, filter);
    }

    private PendingIntent createCommand(int id) {
        var command = new Intent(action).setPackage(owner.getPackageName()).putExtra("command", id);
        return PendingIntent.getBroadcast(owner, id, command, PendingIntent.FLAG_IMMUTABLE);
    }

    private RemoteAction item(int icon, String label, PendingIntent command) {
        return new RemoteAction(Icon.createWithResource(owner, icon), label, label, command);
    }

    PictureInPictureParams params(int width, int height, boolean available, boolean playing) {
        var actions = new ArrayList<RemoteAction>();
        if (available) actions.add(item(playing ? android.R.drawable.ic_lock_silent_mode :
                android.R.drawable.ic_lock_silent_mode_off, playing ? "静音" : "播放声音", toggle));
        actions.add(item(android.R.drawable.ic_menu_close_clear_cancel, "断开远控", disconnect));
        var builder = new PictureInPictureParams.Builder().setActions(actions);
        if (width > 0 && height > 0) {
            double aspect = Math.max(0.42, Math.min(2.38, (double) width / height));
            builder.setAspectRatio(new Rational((int) Math.round(1000 * aspect), 1000));
        }
        if (Build.VERSION.SDK_INT >= 33) builder.setTitle("Romate · 仅观看");
        return builder.build();
    }

    @Override public void close() {
        if (closed) return;
        closed = true;
        owner.unregisterReceiver(commands);
        toggle.cancel();
        disconnect.cancel();
    }
}
