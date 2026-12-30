package org.romate.probe;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.media.projection.MediaProjectionManager;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PersistableBundle;
import android.os.SystemClock;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import static org.romate.probe.SessionAppearance.*;

// Not exported. A new viewer always needs a new invitation, a local button
// press, and a fresh system MediaProjection dialog.
public final class ShareActivity extends Activity {
    private static final int NOTIFY = 11, CAPTURE = 12, PLAYBACK = 13;
    private final Handler main = new Handler(Looper.getMainLooper());
    private ShareRoom pending;
    private TextView phase, help, code;
    private Button action, end, sound, pointer;
    private boolean playback;
    private int permissionRound = -1;
    private int generation;
    private long confirmUntil;
    private boolean authorizing, sharing;
    private final Runnable tick = this::check;

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        var ui = new SessionAppearance(this);
        var page = new ScrollView(this);
        page.setBackgroundColor(CANVAS);
        var body = new LinearLayout(this);
        body.setOrientation(LinearLayout.VERTICAL);
        page.addView(body);
        page.setOnApplyWindowInsetsListener((view, insets) -> {
            var bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
            int gap = ui.dp(18);
            body.setPadding(bars.left + gap, bars.top + gap, bars.right + gap, bars.bottom + gap);
            return insets;
        });
        body.addView(ui.label("手机屏幕共享", 23, INK, true));
        var card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(ui.dp(16), ui.dp(20), ui.dp(16), ui.dp(20));
        card.setBackground(ui.shape(SURFACE, BORDER, 14));
        add(body, card, ui.dp(20));
        phase = ui.label("", 18, INK, true);
        phase.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        card.addView(phase);
        code = ui.label("", 26, ACCENT, true);
        code.setLetterSpacing(0.07f);
        add(card, code, ui.dp(10));
        help = ui.label("", 14, MUTED, false);
        help.setLineSpacing(ui.dp(4), 1);
        add(card, help, ui.dp(12));
        action = ui.button("", true, false);
        end = ui.button("", false, true);
        add(card, action, ui.dp(20));
        add(card, end, ui.dp(10));
        sound = ui.button("", false, false);
        sound.setSaveEnabled(false);
        add(card, sound, ui.dp(10));
        pointer = ui.button("允许本次标注", false, false);
        pointer.setSaveEnabled(false);
        pointer.setFilterTouchesWhenObscured(true);
        pointer.setOnClickListener(v -> choosePointer());
        pointer.setVisibility(View.GONE);
        add(card, pointer, ui.dp(10));
        var safety = ui.label("只邀请你信任的人。共享时，对方能看到所选范围内的画面，包括消息和验证码。请先关闭敏感内容。可从通知栏停止共享，锁屏会自动结束。", 13, MUTED, false);
        safety.setLineSpacing(ui.dp(4), 1);
        add(body, safety, ui.dp(16));
        setContentView(page);
        ui.lightBars(getWindow());
        sharing = ShareService.running();
        if (sharing) showSharing();
        else idle("邀请他人观看");
    }

    private void add(LinearLayout parent, View child, int top) {
        var params = new LinearLayout.LayoutParams(-1, -2);
        params.topMargin = top;
        parent.addView(child, params);
    }

    private void idle(String message) {
        authorizing = false;
        confirmUntil = 0;
        sharing = false;
        playback = false;
        permissionRound = -1;
        sound.setVisibility(View.GONE);
        pointer.setVisibility(View.GONE);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        phase.setText(message);
        code.setText("");
        code.setVisibility(View.GONE);
        help.setText("用一次性邀请将画面分享给 Android 或 Windows。对方不能操作手机、读取剪贴板或传文件。默认只传画面，核对代码后可单独允许应用声音。");
        action.setText("生成观看邀请");
        action.setEnabled(true);
        action.setOnClickListener(v -> request());
        end.setText("返回");
        end.setOnClickListener(v -> finish());
    }

    private void request() {
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED) {
            help.setText("请允许显示正在共享的通知。你可以随时在通知栏停止共享。");
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, NOTIFY);
            return;
        }
        if (!ShareService.notifications(this)) {
            idle("请在系统设置中允许共享通知");
            return;
        }
        int id = ++generation;
        action.setEnabled(false);
        phase.setText("正在准备邀请…");
        end.setText("取消邀请");
        end.setOnClickListener(v -> cancel("已取消"));
        try { register(id, new ShareRoom(getApplicationContext())); }
        catch (Exception unavailable) { idle("当前安装包未配置共享服务"); }
    }

    private void register(int id, ShareRoom room) {
        if (id != generation || isDestroyed() || isFinishing()) { room.cancel(); return; }
        pending = room;
        new Thread(() -> {
            try {
                room.register();
                main.post(() -> {
                    if (generation != id || pending != room) return;
                    phase.setText("等待对方连接");
                    help.setText("邀请约 3 分钟有效，只能使用一次。请私下发给对方。在 Android 的「设置 → 使用邀请」或 Windows 的「观看手机共享」中粘贴并连接，返回这里核对双方代码。");
                    action.setText("复制一次性邀请");
                    action.setEnabled(true);
                    action.setOnClickListener(v -> copy(room));
                });
                String check = room.waitForViewer();
                main.post(() -> {
                    if (generation != id || pending != room) return;
                    confirmUntil = SystemClock.elapsedRealtime() + 60000;
                    code.setText(check);
                    code.setVisibility(View.VISIBLE);
                    phase.setText("请核对双方代码");
                    help.setText("请与对方核对上方 8 位代码，确认一致后，在 60 秒内同意并选择系统允许共享的范围。");
                    action.setText("同意并选择共享范围");
                    action.setEnabled(true);
                    action.setOnClickListener(v -> authorize());
                    sound.setVisibility(View.VISIBLE);
                    sound.setEnabled(true);
                    sound.setText("共享应用声音 · 关闭");
                    sound.setOnClickListener(v -> choosePlayback());
                    end.setText("拒绝");
                    end.setOnClickListener(v -> cancel("已拒绝观看请求"));
                });
            } catch (Exception problem) {
                main.post(() -> { if (id == generation && pending == room) cancel("邀请不可用或已过期"); });
            }
        }, "share-room").start();
    }

    private void copy(ShareRoom room) {
        String invite = room.invitation();
        if (invite == null) return;
        var clip = ClipData.newPlainText("Romate 一次性观看邀请", invite);
        var extras = new PersistableBundle();
        extras.putBoolean("android.content.extra.IS_SENSITIVE", true);
        clip.getDescription().setExtras(extras);
        getSystemService(ClipboardManager.class).setPrimaryClip(clip);
        Toast.makeText(this, "邀请已复制，请只发给预期的观看者", Toast.LENGTH_SHORT).show();
    }

    private void choosePlayback() {
        if (authorizing || pending == null) return;
        if (playback) {
            playback = false;
            sound.setText("共享应用声音 · 关闭");
            return;
        }
        final int round = generation;
        new AlertDialog.Builder(this)
                .setTitle("本次允许共享应用声音？")
                .setMessage("即使只投屏一个应用，对方也可能听到其他应用和后台播放的媒体、游戏声音。\n\n系统要求录音权限。仅使用系统允许的播放捕获，不采集麦克风。对方手动开启声音后才开始传送。")
                .setNegativeButton("保持静音", null)
                .setPositiveButton("本次允许", (dialog, which) -> {
                    if (round != generation || pending == null || authorizing) return;
                    if (checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED) {
                        enablePlayback();
                        return;
                    }
                    permissionRound = round;
                    requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, PLAYBACK);
                }).show();
    }

    private void enablePlayback() {
        if (pending == null || !pending.current() || authorizing || confirmUntil <= SystemClock.elapsedRealtime()) return;
        playback = true;
        sound.setText("共享应用声音 · 本次允许");
    }

    private void authorize() {
        if (pending == null || !pending.current() || confirmUntil <= SystemClock.elapsedRealtime()) {
            cancel("邀请已过期");
            return;
        }
        authorizing = true;
        action.setEnabled(false);
        sound.setEnabled(false);
        try {
            var manager = getSystemService(MediaProjectionManager.class);
            startActivityForResult(manager.createScreenCaptureIntent(), CAPTURE);
        } catch (RuntimeException e) { cancel("本机无法启动屏幕共享"); }
    }

    @Override public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(request, permissions, results);
        if (request == PLAYBACK) {
            if (generation != permissionRound) return;
            permissionRound = -1;
            if (results.length == 1 && results[0] == PackageManager.PERMISSION_GRANTED) enablePlayback();
            else Toast.makeText(this, "未授权声音，仍可仅共享画面", Toast.LENGTH_SHORT).show();
            return;
        }
        if (request != NOTIFY) return;
        if (results.length == 1 && results[0] == PackageManager.PERMISSION_GRANTED) request();
        else idle("需要允许显示共享通知");
    }

    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        if (request != CAPTURE || !authorizing) return;
        authorizing = false;
        if (result != RESULT_OK || data == null || pending == null || !pending.current()
                || confirmUntil <= SystemClock.elapsedRealtime()) {
            cancel("本次共享未开始");
            return;
        }
        if (!ShareService.begin(this, pending, data, playback)) { cancel("无法启动共享服务"); return; }
        pending = null;
        generation++;
        sharing = true;
        showSharing();
    }

    private void showSharing() {
        code.setText("");
        code.setVisibility(View.GONE);
        phase.setText(ShareService.label());
        help.setText("可以切换到需要演示的应用。对方只能观看，你可以在这里或系统通知中结束。");
        sound.setVisibility(ShareService.canListen() ? View.VISIBLE : View.GONE);
        sound.setEnabled(true);
        sound.setText("停止共享声音");
        sound.setOnClickListener(v -> {
            ShareService.mute();
            sound.setVisibility(View.GONE);
        });
        action.setEnabled(true);
        action.setText("切换到手机桌面");
        action.setOnClickListener(v -> moveTaskToBack(true));
        end.setText("停止共享");
        end.setOnClickListener(v -> {
            ShareService.finishSharing();
            idle("已停止共享");
        });
        // The invitation and verification code have been removed.
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
    }

    private void choosePointer() {
        if (!sharing) return;
        if (ShareService.marking()) {
            ShareService.stopPointer();
            pointer.setVisibility(View.GONE);
            return;
        }
        long session = ShareService.pointerSession();
        if (session == 0) return;
        new AlertDialog.Builder(this)
                .setTitle("允许对方短暂标注位置？")
                .setMessage("请确认正在共享整个手机屏幕。对方可以用红圈指出位置，每次显示 1.5 秒。红圈来自观看者，不能替你点击。请勿按提示确认转账、密码或授权。\n\n仅限这次共享，可以随时关闭。")
                .setNegativeButton("不允许", null)
                .setPositiveButton("仅本次允许", (dialog, which) -> {
                    if (!sharing || !ShareService.allowPointer(session)) {
                        Toast.makeText(this, "当前无法标注，仍可继续观看", Toast.LENGTH_SHORT).show();
                    }
                }).show();
    }

    private void check() {
        if (sharing) {
            if (!ShareService.running()) idle(ShareService.label());
            else if (!ShareService.label().contentEquals(phase.getText())) phase.setText(ShareService.label());
            sound.setVisibility(ShareService.canListen() ? View.VISIBLE : View.GONE);
            boolean marking = ShareService.marking();
            pointer.setVisibility(marking || ShareService.canMark() ? View.VISIBLE : View.GONE);
            pointer.setText(marking ? "停止远端标注" : "允许本次标注");
        } else if (pending != null && confirmUntil != 0 &&
                (!pending.current() || SystemClock.elapsedRealtime() >= confirmUntil)) {
            cancel("观看请求已过期");
        }
        main.postDelayed(tick, 500);
    }

    private void cancel(String message) {
        generation++;
        if (pending != null) pending.decline();
        pending = null;
        idle(message);
    }

    @Override protected void onResume() {
        super.onResume();
        main.removeCallbacks(tick);
        check();
    }

    @Override protected void onPause() {
        main.removeCallbacks(tick);
        super.onPause();
    }

    @Override protected void onDestroy() {
        generation++;
        if (pending != null) pending.decline();
        pending = null;
        super.onDestroy();
    }
}
