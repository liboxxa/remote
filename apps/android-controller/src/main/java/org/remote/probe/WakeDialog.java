package org.remote.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.DialogInterface;
import android.net.ConnectivityManager;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.os.SystemClock;
import android.text.InputFilter;
import android.text.InputType;
import android.view.WindowManager;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import java.io.IOException;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.util.Locale;
import java.util.concurrent.Executor;

final class WakeDialog {
    private static long nextAllowed;
    private final Activity owner;
    private final AccountVault vault;
    private final DeviceHome.Device device;
    private final Executor worker;
    private final SessionAppearance ui;
    private AlertDialog dialog;
    private TextView hint;
    private EditText input;
    private String saved = "";
    private volatile boolean closed;

    void dismiss() {
        closed = true;
        dialog.dismiss();
    }

    WakeDialog(Activity owner, AccountVault vault, DeviceHome.Device device, Executor worker, SessionAppearance ui) {
        this.owner = owner;
        this.vault = vault;
        this.device = device;
        this.worker = worker;
        this.ui = ui;
    }

    void show() {
        var panel = new LinearLayout(owner);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setPadding(ui.dp(20), ui.dp(12), ui.dp(20), ui.dp(12));
        panel.addView(ui.label("请在目标电脑的「设置 → 本机远程开机」复制开机码，粘贴后保存。"
                + "仅唤醒你有权管理的电脑。发送时两台设备须在同一局域网内。", 14, SessionAppearance.MUTED, false));
        input = new EditText(owner);
        input.setSingleLine();
        input.setSaveEnabled(false);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS |
                InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD);
        input.setHint("粘贴开机码");
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(56)});
        panel.addView(input);
        hint = ui.label("设备 ID   " + device.code(), 13, SessionAppearance.MUTED, false);
        panel.addView(hint);
        var actions = new LinearLayout(owner);
        actions.setPadding(0, ui.dp(10), 0, 0);
        var forget = ui.button("清除", false, true);
        var save = ui.button("保存", false, false);
        actions.addView(forget, new LinearLayout.LayoutParams(0, ui.dp(46), 1));
        actions.addView(save, new LinearLayout.LayoutParams(0, ui.dp(46), 1));
        panel.addView(actions);
        var scroll = new ScrollView(owner);
        scroll.addView(panel);
        dialog = new AlertDialog.Builder(owner).setTitle("远程开机").setView(scroll)
                .setNegativeButton("关闭", null).setPositiveButton("发送唤醒", null).create();
        dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.setOnDismissListener(ignored -> closed = true);
        dialog.show();
        dialog.getWindow().setBackgroundDrawable(ui.glass());
        var wake = dialog.getButton(DialogInterface.BUTTON_POSITIVE);
        Runnable update = () -> {
            wake.setEnabled(!saved.isEmpty() && saved.equals(value()));
            forget.setEnabled(!saved.isEmpty());
            save.setEnabled(!value().isEmpty() && !saved.equals(value()));
        };
        input.addTextChangedListener(new android.text.TextWatcher() {
            @Override public void beforeTextChanged(CharSequence s, int a, int b, int c) {}
            @Override public void onTextChanged(CharSequence s, int a, int b, int c) { update.run(); }
            @Override public void afterTextChanged(android.text.Editable s) {}
        });
        update.run();
        input.setEnabled(false);
        worker.execute(() -> {
            String card = vault.loadWakeCard(device.key());
            owner.runOnUiThread(() -> {
                if (!dialog.isShowing()) return;
                if (WakePacket.build(device.code(), card) != null) input.setText(saved = card);
                input.setEnabled(true);
                update.run();
            });
        });
        forget.setOnClickListener(v -> {
            vault.forgetWakeCard(device.key());
            input.setText(saved = "");
            hint.setText("已清除开机码。");
        });
        save.setOnClickListener(v -> {
            String card = value();
            if (WakePacket.build(device.code(), card) == null) {
                hint.setText("开机码与设备 ID 不符或内容不完整。");
                return;
            }
            input.setEnabled(false);
            save.setEnabled(false);
            forget.setEnabled(false);
            worker.execute(() -> {
                boolean ok;
                try { vault.saveWakeCard(device.key(), card); ok = true; }
                catch (Exception unavailable) { ok = false; }
                boolean done = ok;
                owner.runOnUiThread(() -> {
                    if (!dialog.isShowing()) return;
                    if (done) saved = card;
                    hint.setText(done ? "开机码已保存在本机。" : "无法保存，请检查存储空间。");
                    input.setEnabled(true);
                    update.run();
                });
            });
        });
        wake.setOnClickListener(v -> {
            if (saved.isEmpty() || !saved.equals(value())) return;
            long now = SystemClock.elapsedRealtime();
            if (now < nextAllowed) { hint.setText("请等待 10 秒再试。"); return; }
            byte[] packet = WakePacket.build(device.code(), saved);
            if (packet == null) return;
            Network selected;
            try { selected = owner.getSystemService(ConnectivityManager.class).getActiveNetwork(); }
            catch (RuntimeException ex) { hint.setText("无法读取网络状态，请检查本地网络权限。"); return; }
            if (selected == null) { hint.setText("请先连接目标电脑所在的局域网。"); return; }
            nextAllowed = now + 10000;
            input.setEnabled(false);
            forget.setEnabled(false);
            wake.setEnabled(false);
            hint.setText("正在发送…");
            worker.execute(() -> {
                String message;
                try {
                    transmit(packet, selected, now);
                    message = "已在本地网络发送。请稍后查看目标设备是否上线。";
                } catch (IOException | RuntimeException unavailable) {
                    message = "未能发送，请检查是否连接同一局域网、已关闭 VPN 且允许访问本地网络。";
                }
                String result = message;
                owner.runOnUiThread(() -> {
                    if (!dialog.isShowing()) return;
                    hint.setText(result);
                    input.setEnabled(true);
                    update.run();
                });
            });
        });
    }

    private String value() { return input.getText().toString().trim().toUpperCase(Locale.ROOT); }

    private void transmit(byte[] packet, Network selected, long started) throws IOException {
        var cm = owner.getSystemService(ConnectivityManager.class);
        var network = cm.getActiveNetwork();
        if (closed || !selected.equals(network) || SystemClock.elapsedRealtime()-started > 3000) throw new IOException();
        var caps = cm.getNetworkCapabilities(network);
        var link = cm.getLinkProperties(network);
        if (caps == null || link == null || !caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN) ||
                (!caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) &&
                        !caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))) throw new IOException();
        for (var local : link.getLinkAddresses()) {
            var broadcast = WakePacket.broadcast(local.getAddress(), local.getPrefixLength());
            if (broadcast == null) continue;
            try (var socket = new DatagramSocket(0, local.getAddress())) {
                network.bindSocket(socket);
                socket.setBroadcast(true);
                var datagram = new DatagramPacket(packet, packet.length, broadcast, 9);
                for (int i = 0; i < 3; ++i) {
                    if (closed || SystemClock.elapsedRealtime()-started > 3000) throw new IOException();
                    socket.send(datagram);
                }
                return;
            }
        }
        throw new IOException();
    }
}
