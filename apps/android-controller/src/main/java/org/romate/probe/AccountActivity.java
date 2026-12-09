package org.romate.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PersistableBundle;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import org.json.JSONArray;

import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.function.Consumer;

public final class AccountActivity extends Activity {
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private final Handler clock = new Handler(Looper.getMainLooper());
    private final Runnable heartbeat = new Runnable() {
        @Override
        public void run() {
            refresh();
            clock.postDelayed(this, 10000);
        }
    };
    private SessionAppearance appearance;
    private LinearLayout card;
    private TextView status;
    private AccountClient account;
    private boolean busy;
    private String lastSnapshot;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        appearance = new SessionAppearance(this);
        var root = new FrameLayout(this);
        root.addView(appearance.backdrop(), new FrameLayout.LayoutParams(-1, -1));
        var scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setOnApplyWindowInsetsListener((view, insets) -> {
            var space = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime());
            view.setPadding(space.left + appearance.dp(18), space.top + appearance.dp(10),
                    space.right + appearance.dp(18), space.bottom + appearance.dp(10));
            return insets;
        });
        var content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setGravity(Gravity.CENTER_HORIZONTAL);
        scroll.addView(content, new ScrollView.LayoutParams(-1, -1));
        int width = Math.min(appearance.dp(440), getResources().getDisplayMetrics().widthPixels - appearance.dp(44));
        var header = new LinearLayout(this);
        header.setGravity(Gravity.CENTER_VERTICAL);
        var heading = appearance.label("账号与在线设备", 22, SessionAppearance.INK, true);
        heading.setAccessibilityHeading(true);
        header.addView(heading, new LinearLayout.LayoutParams(0, -2, 1));
        var back = appearance.button("返回", false, false);
        back.setOnClickListener(view -> finish());
        header.addView(back, new LinearLayout.LayoutParams(-2, appearance.dp(48)));
        content.addView(header, new LinearLayout.LayoutParams(width, -2));

        card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setBackground(appearance.glass());
        card.setPadding(appearance.dp(16), appearance.dp(12), appearance.dp(16), appearance.dp(14));
        var panel = new LinearLayout.LayoutParams(width, -2);
        panel.topMargin = appearance.dp(16);
        content.addView(card, panel);
        status = appearance.label("", 13, SessionAppearance.MUTED, false);
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        content.addView(status, new LinearLayout.LayoutParams(width, -2));
        root.addView(scroll, new FrameLayout.LayoutParams(-1, -1));
        setContentView(root);
        showLogin();
    }

    private void showLogin() {
        card.removeAllViews();
        var server = field("信令服务器 HTTPS 地址", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI, 320);
        var pin = field("证书指纹（可选）", InputType.TYPE_CLASS_TEXT, 64);
        var user = field("账号", InputType.TYPE_CLASS_TEXT, 32);
        var password = field("密码", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD, 128);
        var signup = field("注册令牌", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD, 43);
        signup.setVisibility(View.GONE);
        button("登录", true, () -> signIn(server, pin, user, password, null));
        button("注册", false, () -> {
            if (signup.getVisibility() == View.GONE) {
                signup.setVisibility(View.VISIBLE);
                signup.requestFocus();
            } else {
                signIn(server, pin, user, password, signup);
            }
        });
    }

    private void signIn(EditText server, EditText pin, EditText user, EditText password, EditText signup) {
        if (busy) return;
        String address = server.getText().toString().trim();
        String fingerprint = pin.getText().toString().trim();
        String login = user.getText().toString().trim();
        String secret = password.getText().toString();
        String invite = signup == null ? null : signup.getText().toString().trim();
        password.setText("");
        if (signup != null) signup.setText("");
        work(() -> {
            var client = new AccountClient(address, fingerprint);
            client.authenticate(login, secret, invite);
            return client;
        }, client -> {
            account = client;
            lastSnapshot = null;
            render(new JSONArray());
            refresh();
        }, false);
    }

    private void refresh() {
        if (account == null || busy) return;
        AccountClient current = account;
        work(current::devices, this::render, true);
    }

    private void render(JSONArray devices) {
        String snapshot = devices.toString();
        if (snapshot.equals(lastSnapshot)) return;
        lastSnapshot = snapshot;
        card.removeAllViews();
        if (devices.length() == 0) {
            add(appearance.label("还没有注册的 Windows 设备", 14, SessionAppearance.MUTED, false));
        }
        for (int i = 0; i < devices.length(); i++) {
            var device = devices.optJSONObject(i);
            if (device == null) continue;
            String name = device.optString("name", "Windows");
            String id = device.optString("id");
            String lease = device.optString("lease");
            String proof = device.optString("proof");
            var row = new LinearLayout(this);
            row.setGravity(Gravity.CENTER_VERTICAL);
            row.setPadding(appearance.dp(12), 0, 0, 0);
            row.setBackground(appearance.shape(0x80213648, 0x556b93ac, 14));
            boolean online = device.optBoolean("online");
            var label = appearance.label(name + (online ? " · 在线" : " · 离线"), 14,
                    online ? SessionAppearance.CYAN : SessionAppearance.MUTED, true);
            label.setSingleLine();
            label.setEllipsize(TextUtils.TruncateAt.END);
            row.addView(label, new LinearLayout.LayoutParams(0, -2, 1));
            var remove = appearance.button("移除", false, false);
            remove.setContentDescription("移除 " + name);
            remove.setOnClickListener(view -> {
                if (!busy) confirmRemoval(id, name);
            });
            row.addView(remove, new LinearLayout.LayoutParams(-2, -1));
            add(row);
            if (online && !lease.isEmpty() && !proof.isEmpty()) {
                button("连接 " + name, true, () -> requestConnection(id, lease, proof));
            }
        }
        button("添加 Windows", true, this::addDevice);
        button("刷新", false, this::refresh);
        button("退出登录", false, () -> work(() -> {
            account.signOut();
            return true;
        }, ignored -> {
            account = null;
            showLogin();
        }, true));
    }

    private void requestConnection(String id, String lease, String proof) {
        status.setText("正在请求 Windows…");
        var preferences = getSharedPreferences("bound-windows-v1", MODE_PRIVATE);
        work(() -> account.connectDevice(id, lease, proof, preferences), invitation ->
                startActivity(new Intent(this, DirectorySessionActivity.class)
                        .putExtra(DirectorySessionActivity.INVITATION, invitation)), true);
    }

    private void confirmRemoval(String id, String name) {
        new AlertDialog.Builder(this).setTitle(name).setMessage("移除后，此设备的注册凭证将失效。")
                .setNegativeButton("取消", null)
                .setPositiveButton("移除设备", (dialog, which) -> work(() -> {
                    account.remove(id);
                    return account.devices();
                }, this::render, true)).show();
    }

    private void addDevice() {
        if (busy) return;
        var name = new EditText(this);
        name.setSingleLine();
        name.setHint("Windows 设备名称");
        name.setSaveEnabled(false);
        name.setFilters(new InputFilter[]{new InputFilter.LengthFilter(80)});
        new AlertDialog.Builder(this).setTitle("添加 Windows").setView(name).setNegativeButton("取消", null)
                .setPositiveButton("生成凭证", (dialog, which) -> {
                    String deviceName = name.getText().toString();
                    work(() -> account.registerDevice(deviceName), token -> {
                        var credential = new TextView(this);
                        credential.setPadding(appearance.dp(18), appearance.dp(6), appearance.dp(18), appearance.dp(10));
                        credential.setText("在 Windows 设置 ROMATE_DEVICE_TOKEN 后启动主机。此凭证只展示一次。\n\n" + token);
                        var prompt = new AlertDialog.Builder(this).setTitle("Windows 注册凭证").setView(credential)
                                .setNegativeButton("关闭", null)
                                .setPositiveButton("复制凭证", (closed, select) -> {
                                    var clip = ClipData.newPlainText("Romate", token);
                                    var extra = new PersistableBundle();
                                    extra.putBoolean("android.content.extra.IS_SENSITIVE", true);
                                    clip.getDescription().setExtras(extra);
                                    getSystemService(ClipboardManager.class).setPrimaryClip(clip);
                                }).create();
                        if (prompt.getWindow() != null) prompt.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
                        prompt.show();
                        refresh();
                    }, true);
                }).show();
    }

    private EditText field(String label, int type, int max) {
        var field = new EditText(this);
        field.setSingleLine();
        field.setTextSize(15);
        field.setInputType(type);
        field.setHint(label);
        field.setSaveEnabled(false);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(max)});
        field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        add(field);
        return field;
    }

    private void button(String label, boolean primary, Runnable action) {
        Button button = appearance.button(label, primary, false);
        button.setOnClickListener(view -> {
            if (!busy) action.run();
        });
        add(button);
    }

    private void add(View view) {
        var params = new LinearLayout.LayoutParams(-1, appearance.dp(46));
        params.topMargin = appearance.dp(6);
        card.addView(view, params);
    }

    private <T> void work(Callable<T> request, Consumer<T> finished, boolean authenticated) {
        if (busy) return;
        busy = true;
        worker.execute(() -> {
            try {
                T value = request.call();
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing()) return;
                    busy = false;
                    status.setText("");
                    finished.accept(value);
                });
            } catch (Exception failure) {
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing()) return;
                    busy = false;
                    if (authenticated && failure instanceof AccountClient.Failure rejected && rejected.status == 401) {
                        account = null;
                        showLogin();
                        status.setText("登录已失效，请重新登录。");
                    } else {
                        status.setText(failure.getMessage());
                    }
                });
            }
        });
    }

    @Override
    protected void onResume() {
        super.onResume();
        clock.post(heartbeat);
    }

    @Override
    protected void onPause() {
        clock.removeCallbacks(heartbeat);
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        worker.shutdownNow();
        super.onDestroy();
    }
}
