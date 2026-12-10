package org.romate.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.net.Uri;
import android.os.SystemClock;
import android.provider.Settings;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import java.io.File;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

final class UpdatePanel {
    private static final long CHECK_INTERVAL = 12L * 60 * 60 * 1000;
    private final Activity activity;
    private final SessionAppearance appearance;
    private final Button settings;
    private final ExecutorService work = Executors.newSingleThreadExecutor();
    private ReleaseUpdates updater;
    private ReleaseUpdates.Release latest;
    private long nextCheck;
    private boolean busy, foreground, destroyed;
    private String status = "", announced;
    private AlertDialog dialog;
    private TextView versions, details;
    private Button check, install;
    private File downloaded;
    private ReleaseUpdates.Release downloadedRelease;

    UpdatePanel(Activity activity, SessionAppearance appearance, Button settings) {
        this.activity = activity;
        this.appearance = appearance;
        this.settings = settings;
        try { updater = new ReleaseUpdates(activity); }
        catch (Exception failure) { status = "更新服务配置无效。"; }
    }

    void markForeground(boolean active) {
        foreground = active;
        if (active) maybeCheck();
    }

    void maybeCheck() {
        if (foreground && SystemClock.elapsedRealtime() >= nextCheck) check(true);
    }

    void close() {
        destroyed = true;
        work.shutdownNow();
        if (downloaded != null) downloaded.delete();
    }

    String menuTitle() { return hasUpdate() ? "版本与更新 · 有更新" : "版本与更新"; }

    private boolean hasUpdate() { return updater != null && updater.isNewer(latest); }

    void open() {
        if (dialog != null) return;
        var panel = new LinearLayout(activity);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setPadding(appearance.dp(20), appearance.dp(8), appearance.dp(20), appearance.dp(10));
        versions = appearance.label("", 15, SessionAppearance.INK, false);
        panel.addView(versions);
        details = appearance.label("", 14, SessionAppearance.MUTED, false);
        var scroll = new ScrollView(activity);
        scroll.setFillViewport(false);
        scroll.addView(details);
        var scroller = new LinearLayout.LayoutParams(-1, appearance.dp(124));
        scroller.topMargin = appearance.dp(10);
        panel.addView(scroll, scroller);
        dialog = new AlertDialog.Builder(activity).setTitle("版本与更新").setView(panel)
                .setNegativeButton("关闭", null).setNeutralButton("检查更新", null)
                .setPositiveButton("下载并安装", null).create();
        dialog.setOnDismissListener(ignored -> dialog = null);
        dialog.show();
        check = dialog.getButton(AlertDialog.BUTTON_NEUTRAL);
        install = dialog.getButton(AlertDialog.BUTTON_POSITIVE);
        check.setOnClickListener(ignored -> check(false));
        install.setOnClickListener(ignored -> prepare());
        render();
    }

    private void render() {
        settings.setText(hasUpdate() ? "设置 · 有更新" : "设置");
        if (dialog == null) return;
        boolean configured = updater != null && updater.configured();
        versions.setText("当前版本  " + (updater == null ? "—" : updater.installedVersion()) +
                "\n最新版本  " + (latest == null ? "—" : latest.version()));
        String message = status.isEmpty() && !configured ? "此安装包尚未配置更新渠道。" : status;
        if (latest != null && !latest.notes().isEmpty()) message += "\n\n" + latest.notes();
        details.setText(message);
        check.setEnabled(configured && !busy);
        install.setVisibility(hasUpdate() ? View.VISIBLE : View.GONE);
        install.setEnabled(!busy);
        install.setText(downloadedRelease == latest ? "安装更新" : "下载并安装");
    }

    private void check(boolean background) {
        if (destroyed || busy || updater == null || !updater.configured()) return;
        busy = true;
        nextCheck = SystemClock.elapsedRealtime() + CHECK_INTERVAL;
        status = "正在检查更新…";
        render();
        work.execute(() -> {
            try {
                var release = updater.check();
                activity.runOnUiThread(() -> {
                    if (destroyed) return;
                    busy = false;
                    if (downloadedRelease != null && !downloadedRelease.equals(release)) {
                        downloaded.delete();
                        downloaded = null;
                        downloadedRelease = null;
                    }
                    latest = downloadedRelease == null ? release : downloadedRelease;
                    status = hasUpdate() ? "发现新版本。" : "当前版本已是最新，或高于此发布渠道。";
                    if (background && foreground && hasUpdate() && !latest.version().equals(announced)) {
                        announced = latest.version();
                        Toast.makeText(activity, "Romate 有新版本 " + announced, Toast.LENGTH_LONG).show();
                    }
                    render();
                });
            } catch (Exception failure) {
                failed("无法验证最新版本，请稍后重试。");
            }
        });
    }

    private void prepare() {
        if (destroyed || busy || !hasUpdate()) return;
        if (!activity.getPackageManager().canRequestPackageInstalls()) {
            try {
                activity.startActivity(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                        Uri.parse("package:" + activity.getPackageName())));
                status = "允许此来源安装后，返回并继续更新。";
            } catch (ActivityNotFoundException | SecurityException unavailable) {
                status = "系统限制了此来源的安装。";
            }
            render();
            return;
        }
        if (downloadedRelease == latest && downloaded.isFile()) {
            launchInstaller();
            return;
        }
        var release = latest;
        busy = true;
        status = "正在下载并校验安装包…";
        render();
        work.execute(() -> {
            try {
                var file = updater.download(release);
                activity.runOnUiThread(() -> {
                    if (destroyed) { file.delete(); return; }
                    if (downloaded != null) downloaded.delete();
                    downloaded = file;
                    downloadedRelease = release;
                    busy = false;
                    status = "安装包已通过校验。";
                    if (foreground && dialog != null) launchInstaller();
                    else render();
                });
            } catch (Exception failure) {
                failed("下载或校验未成功，请重试。");
            }
        });
    }

    private void launchInstaller() {
        var file = downloaded;
        busy = true;
        status = "正在打开系统安装确认…";
        render();
        work.execute(() -> {
            try {
                updater.install(file);
                activity.runOnUiThread(() -> {
                    if (destroyed) return;
                    busy = false;
                    status = "请在系统安装界面确认更新。";
                    render();
                });
            } catch (Exception failure) {
                failed("无法准备系统安装，请重试。");
            }
        });
    }

    private void failed(String message) {
        activity.runOnUiThread(() -> {
            if (destroyed) return;
            busy = false;
            status = message;
            render();
        });
    }
}
