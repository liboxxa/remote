package org.remote.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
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
import android.view.inputmethod.EditorInfo;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.PopupMenu;
import android.widget.ScrollView;
import android.widget.TextView;

import org.json.JSONArray;

import java.nio.CharBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Properties;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Consumer;
import java.util.regex.Pattern;

public final class AccountActivity extends Activity {
    private static final Pattern DEVICE_LINK = Pattern.compile("\\A(?:remote|romate)://connect/([1-9][0-9]{8})\\z");
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private final Handler clock = new Handler(Looper.getMainLooper());
    private final Runnable heartbeat = new Runnable() {
        @Override
        public void run() {
            refresh();
            updates.maybeCheck();
            clock.postDelayed(this, 10000);
        }
    };
    private SessionAppearance appearance;
    private UpdatePanel updates;
    private LinearLayout card;
    private TextView status;
    private DeviceHome deviceHome;
    private boolean refreshing;
    private AccountClient account;
    private AccountVault vault;
    private SharedPreferences deviceAliases;
    private AlertDialog passwordPrompt;
    private View home;
    private ConnectionProgress progress;
    private AtomicBoolean connecting;
    private boolean busy;
    private String lastSnapshot;
    private JSONArray currentDevices = new JSONArray();
    private AccountClient automatic;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        appearance = new SessionAppearance(this);
        var root = new FrameLayout(this);
        root.addView(appearance.backdrop(), new FrameLayout.LayoutParams(-1, -1));
        var homeLayout = new LinearLayout(this);
        homeLayout.setOrientation(LinearLayout.VERTICAL);
        home = homeLayout;
        var scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        homeLayout.setOnApplyWindowInsetsListener((view, insets) -> {
            var space = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
            view.setPadding(space.left, space.top, space.right, space.bottom);
            return insets;
        });
        var page = new LinearLayout(this);
        page.setOrientation(LinearLayout.VERTICAL);
        page.setGravity(Gravity.CENTER_HORIZONTAL);
        page.setPadding(appearance.dp(16), appearance.dp(12), appearance.dp(16), appearance.dp(10));
        scroll.addView(page, new ScrollView.LayoutParams(-1, -1));
        var content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        int width = getResources().getDisplayMetrics().widthPixels >= appearance.dp(640) ? appearance.dp(580) : -1;
        page.addView(content, new LinearLayout.LayoutParams(width, -2));
        var settings = appearance.button("设置", false, false);
        updates = new UpdatePanel(this, appearance, settings);
        settings.setOnClickListener(this::openSettings);
        var nav = new LinearLayout(this);
        deviceHome = new DeviceHome(this, appearance, new DeviceHome.Actions() {
            @Override public void connect(EditText input, EditText secret, boolean approval) {
                connectByCode(input, secret, approval);
            }
            @Override public void open(DeviceHome.Device device) {
                requestConnection(account, device.id(), device.name(), null, false);
            }
            @Override public void more(View anchor, DeviceHome.Device device) {
                showDeviceActions(anchor, device);
            }
            @Override public void wake(DeviceHome.Device device) { showWakeDialog(device); }
            @Override public void secure(boolean secure) {
                if (secure) getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
                else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
            }
        }, scroll, content, nav, settings);
        deviceHome.visible(false);
        card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setBackground(appearance.glass());
        card.setPadding(appearance.dp(16), appearance.dp(12), appearance.dp(16), appearance.dp(14));
        card.setVisibility(View.GONE);
        var panel = new LinearLayout.LayoutParams(-1, -2);
        panel.topMargin = appearance.dp(16);
        content.addView(card, panel);
        status = appearance.label("", 13, SessionAppearance.MUTED, false);
        status.setVisibility(View.GONE);
        status.addTextChangedListener(new android.text.TextWatcher() {
            @Override public void beforeTextChanged(CharSequence text, int start, int count, int after) { }
            @Override public void afterTextChanged(android.text.Editable text) { }
            @Override public void onTextChanged(CharSequence text, int start, int before, int count) {
                status.setVisibility(text.length() == 0 ? View.GONE : View.VISIBLE);
            }
        });
        status.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
        status.setPadding(appearance.dp(16), 0, appearance.dp(16), 0);
        status.setGravity(Gravity.CENTER_HORIZONTAL);
        homeLayout.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        homeLayout.addView(status, new LinearLayout.LayoutParams(-1, -2));
        try {
            String version = getPackageManager().getPackageInfo(getPackageName(), 0).versionName;
            if (!TextUtils.isEmpty(version)) {
                var footer = appearance.label("v" + version, 12, SessionAppearance.MUTED, false);
                var footerLayout = new LinearLayout.LayoutParams(-2, -2);
                footerLayout.gravity = Gravity.RIGHT;
                footerLayout.setMargins(0, 0, appearance.dp(16), appearance.dp(6));
                homeLayout.addView(footer, footerLayout);
            }
        } catch (PackageManager.NameNotFoundException ignored) {
            // The footer is optional if package metadata is unavailable.
        }
        homeLayout.addView(nav, new LinearLayout.LayoutParams(-1, -2));
        root.addView(homeLayout, new FrameLayout.LayoutParams(-1, -1));
        progress = new ConnectionProgress(this, appearance, this::cancelConnection);
        root.addView(progress, new FrameLayout.LayoutParams(-1, -1));
        setContentView(root);
        appearance.lightBars(getWindow());
        vault = new AccountVault(this);
        deviceAliases = getSharedPreferences("device-aliases-v1", MODE_PRIVATE);
        var config = trialConfiguration();
        if (config != null) {
            automatic = new AccountClient(config.getProperty("origin"), config.getProperty("fingerprint"),
                    getSharedPreferences(DirectorySessionActivity.RECENT_DEVICES, MODE_PRIVATE));
            migrateDeviceAliases(config);
        }
        status.setText("正在打开设备列表…");
        work(() -> vault.load(config), restored -> {
            if (restored != null) showDevices(restored);
            else if (automatic != null) showDevices(automatic);
            else showLogin();
        }, false);
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        setIntent(intent);
        fillDeviceLink();
    }

    private void fillDeviceLink() {
        if (account == null || busy || !Intent.ACTION_VIEW.equals(getIntent().getAction())) return;
        String code = codeFromLink(getIntent().getDataString());
        if (code == null) return;
        deviceHome.invite(code);
        getIntent().setData(null);
    }

    static String codeFromLink(String value) {
        if (value == null || value.length() > 64) return null;
        var match = DEVICE_LINK.matcher(value.trim());
        return match.matches() ? match.group(1) : null;
    }

    private void showLogin() {
        deviceHome.visible(false);
        card.setVisibility(View.VISIBLE);
        card.removeAllViews();
        var server = field("信令服务器 HTTPS 地址", InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI, 320);
        var pin = field("证书指纹（可选）", InputType.TYPE_CLASS_TEXT, 64);
        if (applyTrialSignal(server, pin)) {
            server.setVisibility(View.GONE);
            pin.setVisibility(View.GONE);
        }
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
        if (automatic != null) button("返回我的设备", false, () -> showDevices(automatic));
        if (server.getVisibility() == View.GONE) button("服务器设置", false, () -> {
            server.setVisibility(View.VISIBLE);
            pin.setVisibility(View.VISIBLE);
            server.requestFocus();
        });
    }

    private boolean applyTrialSignal(EditText server, EditText pin) {
        var config = trialConfiguration();
        if (config == null) return false;
        server.setText(config.getProperty("origin"));
        pin.setText(config.getProperty("fingerprint"));
        return true;
    }

    private void migrateDeviceAliases(Properties config) {
        String previous = config.getProperty("previousOrigin");
        if (previous == null || previous.equals(config.getProperty("origin"))) return;
        String prefix = previous + "/";
        var changes = deviceAliases.edit();
        for (var entry : deviceAliases.getAll().entrySet()) {
            String key = entry.getKey();
            if (!key.startsWith(prefix) || !(entry.getValue() instanceof String name)) continue;
            String id = key.substring(prefix.length());
            if (!id.matches("[1-9][0-9]{8}|[A-Za-z0-9_-]{22}")) continue;
            String target = automatic.deviceAliasKey(id);
            if (!deviceAliases.contains(target)) changes.putString(target, name);
            changes.remove(key);
        }
        changes.apply();
    }

    private Properties trialConfiguration() {
        try (var stream = getAssets().open("remote-signal.properties")) {
            var config = new Properties();
            config.load(stream);
            SignalHttp.origin(config.getProperty("origin", ""));
            var fingerprint = config.getProperty("fingerprint", "");
            if (config.containsKey("previousOrigin")) {
                SignalHttp.origin(config.getProperty("previousOrigin"));
                if (!config.getProperty("previousFingerprint", "").matches("[a-f0-9]{64}")) return null;
            }
            return fingerprint.matches("[a-f0-9]{64}") ? config : null;
        } catch (Exception missing) {
            return null;
        }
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
            vault.clear();
            try {
                vault.save(client);
                return new LoginResult(client, true);
            } catch (Exception unavailable) {
                return new LoginResult(client, false);
            }
        }, result -> {
            showDevices(result.client());
            if (!result.remembered()) status.setText("此设备无法保存登录状态。");
        }, false);
    }

    private record LoginResult(AccountClient client, boolean remembered) { }

    private void showDevices(AccountClient client) {
        account = client;
        lastSnapshot = null;
        card.removeAllViews();
        card.setVisibility(View.GONE);
        deviceHome.visible(true);
        render(new JSONArray());
        fillDeviceLink();
        refresh();
    }

    private void refresh() {
        if (account == null || busy || refreshing || passwordPrompt != null) return;
        AccountClient current = account;
        refreshing = true;
        // Do not steal a tap by marking the UI busy for a periodic list refresh.
        worker.execute(() -> {
            try {
                var devices = current.devices();
                runOnUiThread(() -> {
                    refreshing = false;
                    if (!isDestroyed() && current == account && !busy) render(devices);
                });
            } catch (Exception failure) {
                runOnUiThread(() -> {
                    refreshing = false;
                    if (isDestroyed() || current != account || busy) return;
                    if (!current.direct() && failure instanceof AccountClient.Failure rejected && rejected.status == 401) {
                        account = null;
                        vault.clear();
                        showLogin();
                        status.setText("登录已失效，请重新登录。");
                    } else status.setText(failure.getMessage());
                });
            }
        });
    }

    private void render(JSONArray devices) {
        String snapshot = devices.toString();
        if (snapshot.equals(lastSnapshot)) return;
        lastSnapshot = snapshot;
        currentDevices = devices;
        var rows = new ArrayList<DeviceHome.Device>();
        for (int i = 0; i < devices.length(); i++) {
            var device = devices.optJSONObject(i);
            if (device == null) continue;
            String original = device.optString("name", "Windows");
            String id = device.optString("id");
            rows.add(new DeviceHome.Device(id, device.optString("code"), original, deviceName(account, id, original),
                    account.deviceAliasKey(id), device.optBoolean("online"), !account.direct()));
        }
        deviceHome.update(rows);
    }

    private String deviceName(AccountClient client, String id, String original) {
        return deviceAliases.getString(client.deviceAliasKey(id), original);
    }

    private WakeDialog wakeDialog;

    private void showWakeDialog(DeviceHome.Device device) {
        if (busy || account == null || !device.code().matches("[1-9][0-9]{8}")) return;
        if (wakeDialog != null) wakeDialog.dismiss();
        wakeDialog = new WakeDialog(this, vault, device, worker, appearance);
        wakeDialog.show();
    }

    private void showDeviceActions(View anchor, DeviceHome.Device device) {
        if (busy || account == null) return;
        AccountClient client = account;
        var menu = new PopupMenu(this, anchor);
        menu.getMenu().add("设备详情").setOnMenuItemClickListener(item -> { deviceHome.detail(device); return true; });
        if (device.code().matches("[1-9][0-9]{8}"))
            menu.getMenu().add("远程开机").setOnMenuItemClickListener(item -> { showWakeDialog(device); return true; });
        menu.getMenu().add(deviceHome.favorite(device.key()) ? "取消收藏" : "收藏设备").setOnMenuItemClickListener(item -> {
            deviceHome.toggleFavorite(device.key());
            return true;
        });
        menu.getMenu().add("重命名").setOnMenuItemClickListener(item -> {
            renameDevice(client, device.id(), device.original());
            return true;
        });
        menu.getMenu().add("移除设备").setOnMenuItemClickListener(item -> {
            confirmRemoval(device.id(), device.name());
            return true;
        });
        menu.show();
    }

    private void renameDevice(AccountClient client, String id, String original) {
        String key = client.deviceAliasKey(id);
        var field = new EditText(this);
        field.setSingleLine();
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        field.setHint("设备名称");
        field.setText(deviceAliases.getString(key, original));
        field.setSelectAllOnFocus(true);
        field.setSaveEnabled(false);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(80)});
        appearance.field(field);
        var panel = new LinearLayout(this);
        panel.setPadding(appearance.dp(20), 0, appearance.dp(20), 0);
        panel.addView(field, new LinearLayout.LayoutParams(-1, appearance.dp(48)));
        var prompt = new AlertDialog.Builder(this).setTitle("重命名设备").setView(panel)
                .setNegativeButton("取消", null).setPositiveButton("保存", null);
        if (deviceAliases.contains(key)) prompt.setNeutralButton("恢复默认", null);
        var dialog = prompt.create();
        dialog.getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_VISIBLE);
        dialog.show();
        field.requestFocus();
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            String name = field.getText().toString().trim();
            if (name.codePoints().anyMatch(Character::isISOControl)) {
                field.setError("请输入单行设备名称");
                return;
            }
            saveDeviceAlias(client, key, name.equals(original) || name.codePoints().allMatch(Character::isWhitespace)
                    ? "" : name, field, dialog);
        });
        if (deviceAliases.contains(key)) dialog.getButton(AlertDialog.BUTTON_NEUTRAL).setOnClickListener(view ->
                saveDeviceAlias(client, key, "", field, dialog));
    }

    private void saveDeviceAlias(AccountClient client, String key, String name, EditText field, AlertDialog dialog) {
        if (account != client) { dialog.dismiss(); return; }
        if (!name.isEmpty() && !deviceAliases.contains(key) && deviceAliases.getAll().size() >= 128) {
            field.setError("已保存的设备别名过多，请先恢复其他设备的默认名称");
            return;
        }
        var change = deviceAliases.edit();
        if (name.isEmpty()) change.remove(key);
        else change.putString(key, name);
        if (!change.commit()) {
            field.setError("无法保存设备名称，请重试");
            return;
        }
        dialog.dismiss();
        lastSnapshot = null;
        render(currentDevices);
    }

    private void connectByCode(EditText input, EditText secret, boolean approval) {
        if (busy || account == null) return;
        String code = input.getText().toString().trim();
        String invitedCode = codeFromLink(code);
        if (invitedCode != null) code = invitedCode;
        if (code.matches("[1-9][0-9]{2} [0-9]{3} [0-9]{3}")) code = code.replace(" ", "");
        if (!code.matches("[1-9][0-9]{8}")) {
            input.setError("请输入 9 位设备 ID 或 Remote 邀请链接");
            return;
        }
        AccountClient target = account.direct() ? account : automatic;
        String id = code;
        String name = "Windows " + code;
        if (!account.direct()) {
            for (int i = 0; i < currentDevices.length(); i++) {
                var device = currentDevices.optJSONObject(i);
                if (device == null || !code.equals(device.optString("code"))) continue;
                id = device.optString("id");
                target = account;
                name = device.optString("name", "Windows");
                break;
            }
        }
        if (target == null) {
            input.setError("当前账号没有此设备");
            return;
        }
        byte[] password = null;
        if (secret != null && secret.length() != 0) {
            password = devicePassword(secret);
            if (password == null) {
                secret.setError("请输入 12 位临时验证码或 12 至 128 字节的固定密码");
                return;
            }
            secret.getText().clear();
        }
        requestConnection(target, id, deviceName(target, id, name), password, approval);
    }

    private void openSettings(View anchor) {
        if (busy) return;
        var menu = new PopupMenu(this, anchor);
        if (account != null && account.direct()) {
            menu.getMenu().add("登录已有账号").setOnMenuItemClickListener(item -> {
                account = null;
                showLogin();
                return true;
            });
        } else if (account != null) {
            if (automatic != null) {
                menu.getMenu().add("按 ID 连接").setOnMenuItemClickListener(item -> {
                    showDevices(automatic);
                    return true;
                });
            }
            menu.getMenu().add("添加 Windows").setOnMenuItemClickListener(item -> { addDevice(); return true; });
            menu.getMenu().add("刷新设备").setOnMenuItemClickListener(item -> { refresh(); return true; });
            menu.getMenu().add("退出登录").setOnMenuItemClickListener(item -> { signOut(); return true; });
        }
        if (automatic != null && ShareTransport.available(this)) {
            menu.getMenu().add("共享本机屏幕").setOnMenuItemClickListener(item -> {
                startActivity(new Intent(this, ShareActivity.class));
                return true;
            });
        }
        menu.getMenu().add("使用邀请").setOnMenuItemClickListener(item -> {
            startActivity(new Intent(this, ControllerActivity.class));
            return true;
        });
        menu.getMenu().add("上次连接诊断").setOnMenuItemClickListener(item -> {
            SessionDiagnostics.showLatest(this);
            return true;
        });
        menu.getMenu().add("流量记录").setOnMenuItemClickListener(item -> { SessionTraffic.show(this); return true; });
        var videoPreferences = getSharedPreferences("session-view-v1", MODE_PRIVATE);
        menu.getMenu().add("远程控制时在本机播放声音")
                .setCheckable(true).setChecked(videoPreferences.getBoolean("auto-route-audio", true))
                .setOnMenuItemClickListener(item -> {
                    videoPreferences.edit().putBoolean("auto-route-audio", !item.isChecked()).apply();
                    return true;
                });
        menu.getMenu().add("连接时优先分辨率（最高 60 FPS）")
                .setCheckable(true).setChecked(videoPreferences.getBoolean("prefer-resolution", false))
                .setOnMenuItemClickListener(item -> {
                    videoPreferences.edit().putBoolean("prefer-resolution", !item.isChecked()).apply();
                    return true;
                });
        menu.getMenu().add(updates.menuTitle()).setOnMenuItemClickListener(item -> {
            updates.open();
            return true;
        });
        menu.show();
    }

    private void signOut() {
        work(() -> {
            try {
                account.signOut();
                return true;
            } catch (Exception failure) {
                return false;
            } finally {
                vault.clear();
            }
        }, revoked -> {
            account = null;
            if (automatic == null) showLogin();
            else showDevices(automatic);
            if (!revoked) status.setText("本机已退出，服务端暂未确认。");
        }, true);
    }

    private void requestConnection(AccountClient current, String id, String name, byte[] entered, boolean approval) {
        if (busy || current == null) {
            if (entered != null) Arrays.fill(entered, (byte) 0);
            return;
        }
        var preferences = getSharedPreferences("bound-windows-v1", MODE_PRIVATE);
        var cancelled = new AtomicBoolean();
        work(() -> {
            byte[] grant = entered;
            try {
                var device = current.onlineDevice(id);
                var proof = device.getString("proof");
                String host = DeviceProof.sender(proof);
                boolean password = DirectoryInvite.offersPassword(
                        device.getString("id"), device.getString("lease"), proof, preferences, current.direct());
                if (cancelled.get()) throw new java.io.IOException("连接已取消");
                if (!approval && grant == null) {
                    if (password) grant = vault.rememberedAccess(host);
                    if (grant == null) return new ConnectionChoice(password, host, null, false);
                }
                try {
                    // No user interaction since lookup. Reuse this verified publication only for this request.
                    String invitation = current.connectDevice(id, device, preferences, grant, host, cancelled::get);
                    return new ConnectionChoice(password, host, invitation, false);
                } catch (AccountClient.PasswordRejected rejected) {
                    if (entered != null || grant == null) throw rejected;
                    vault.forgetRememberedAccess(host);
                    return new ConnectionChoice(true, host, null, true);
                }
            } finally {
                if (grant != null) Arrays.fill(grant, (byte) 0);
            }
        }, choice -> {
            if (choice.invitation() != null) startSession(current, id, choice.invitation());
            else if (choice.password()) showPasswordPrompt(current, id, name, choice.host(), choice.expired());
            else showApprovalPrompt(current, id, name, choice.host());
        }, !current.direct(), approval ? "等待 Windows 确认…" : "正在连接 Windows…", cancelled);
    }

    private record ConnectionChoice(boolean password, String host, String invitation, boolean expired) { }

    private void showApprovalPrompt(AccountClient client, String id, String name, String host) {
        var prompt = new AlertDialog.Builder(this).setTitle(name)
                .setMessage("请在 Windows 上核对并允许连接。")
                .setNegativeButton("取消", null)
                .setPositiveButton("申请连接", (dialog, which) -> connectDevice(client, id, null, host)).create();
        passwordPrompt = prompt;
        prompt.setOnDismissListener(ignored -> passwordPrompt = null);
        prompt.show();
        prompt.getWindow().setBackgroundDrawable(appearance.glass());
        prompt.getButton(AlertDialog.BUTTON_POSITIVE).setTextColor(SessionAppearance.ACCENT);
    }

    private void showPasswordPrompt(AccountClient client, String id, String name, String host, boolean expired) {
        var panel = new LinearLayout(this);
        panel.setPadding(appearance.dp(20), appearance.dp(6), appearance.dp(20), 0);
        var input = new EditText(this);
        input.setSingleLine();
        input.setSaveEnabled(false);
        input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        input.setHint("设备连接密码");
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        input.setImeOptions(EditorInfo.IME_ACTION_DONE | EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(128)});
        appearance.field(input);
        panel.addView(input, new LinearLayout.LayoutParams(-1, appearance.dp(52)));
        var builder = new AlertDialog.Builder(this).setTitle(name).setView(panel)
                .setNegativeButton("取消", null).setNeutralButton("申请连接", null).setPositiveButton("连接", null);
        builder.setMessage(expired ? "已保存的授权失效，请重新输入固定密码。" : "使用固定密码连接后，下次可直接连接。");
        var prompt = builder.create();
        passwordPrompt = prompt;
        prompt.setOnDismissListener(ignored -> {
            input.getText().clear();
            passwordPrompt = null;
        });
        prompt.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        prompt.getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_VISIBLE);
        prompt.show();
        prompt.getWindow().setBackgroundDrawable(appearance.glass());
        var confirm = prompt.getButton(AlertDialog.BUTTON_POSITIVE);
        confirm.setTextColor(SessionAppearance.ACCENT);
        prompt.getButton(AlertDialog.BUTTON_NEGATIVE).setTextColor(SessionAppearance.MUTED);
        var request = prompt.getButton(AlertDialog.BUTTON_NEUTRAL);
        request.setTextColor(SessionAppearance.INK);
        request.setOnClickListener(view -> {
            if (busy || account == null) return;
            prompt.dismiss();
            connectDevice(client, id, null, host);
        });
        confirm.setOnClickListener(view -> {
            if (busy || account == null) return;
            byte[] secret = devicePassword(input);
            if (secret == null) {
                input.setError("请输入设备连接密码");
                return;
            }
            prompt.dismiss();
            connectDevice(client, id, secret, host);
        });
        input.setOnEditorActionListener((view, action, event) -> {
            if (action != EditorInfo.IME_ACTION_DONE) return false;
            confirm.performClick();
            return true;
        });
        input.requestFocus();
    }

    private static byte[] devicePassword(EditText input) {
        var text = input.getText();
        char[] characters = new char[text.length()];
        text.getChars(0, text.length(), characters, 0);
        try {
            var encoded = StandardCharsets.UTF_8.newEncoder().encode(CharBuffer.wrap(characters));
            try {
                if (encoded.remaining() < 12 || encoded.remaining() > 128) return null;
                byte[] secret = new byte[encoded.remaining()];
                encoded.get(secret);
                return secret;
            } finally {
                if (encoded.hasArray()) Arrays.fill(encoded.array(), (byte) 0);
            }
        } catch (CharacterCodingException invalid) {
            return null;
        } finally {
            Arrays.fill(characters, '\0');
        }
    }

    private void connectDevice(AccountClient current, String id, byte[] password, String expectedHost) {
        var cancelled = new AtomicBoolean();
        var preferences = getSharedPreferences("bound-windows-v1", MODE_PRIVATE);
        work(() -> {
            try {
                // A confirmation dialog can outlive a lease. Read a fresh one and pin the original sender.
                if (cancelled.get()) throw new java.io.IOException("连接已取消");
                return current.connectDevice(id, current.onlineDevice(id), preferences, password, expectedHost, cancelled::get);
            } finally {
                if (password != null) Arrays.fill(password, (byte) 0);
            }
        }, invitation -> startSession(current, id, invitation), !current.direct(),
                password == null ? "等待 Windows 确认…" : "正在请求 Windows…", cancelled);
    }

    private void startSession(AccountClient current, String id, String invitation) {
        startActivity(new Intent(this, DirectorySessionActivity.class)
                .putExtra(DirectorySessionActivity.INVITATION, invitation)
                .putExtra(DirectorySessionActivity.VISIT_KEY, current.deviceAliasKey(id))
                .putExtra(DirectorySessionActivity.DEVICE_CODE, current.direct() ? id : ""));
    }

    private void confirmRemoval(String id, String name) {
        new AlertDialog.Builder(this).setTitle(name).setMessage(account.direct()
                        ? "这台电脑将从本机的设备列表移除。"
                        : "移除后，此设备的注册凭证将失效。")
                .setNegativeButton("取消", null)
                .setPositiveButton("移除设备", (dialog, which) -> work(() -> {
                    if (account.direct()) {
                        String host = getSharedPreferences(DirectorySessionActivity.RECENT_DEVICES, MODE_PRIVATE)
                                .getString(id, "");
                        if (!host.isEmpty()) vault.forgetRememberedAccess(host);
                    }
                    account.remove(id);
                    vault.forgetWakeCard(account.deviceAliasKey(id));
                    deviceAliases.edit().remove(account.deviceAliasKey(id)).apply();
                    deviceHome.remove(account.deviceAliasKey(id));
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
                        credential.setText("将凭证粘贴到 Windows Remote 的「Windows 注册凭证」。此凭证只展示一次。\n\n" + token);
                        var prompt = new AlertDialog.Builder(this).setTitle("Windows 注册凭证").setView(credential)
                                .setNegativeButton("关闭", null)
                                .setPositiveButton("复制凭证", (closed, select) -> {
                                    var clip = ClipData.newPlainText("Remote", token);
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
        appearance.field(field);
        field.setSaveEnabled(false);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(max)});
        field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        add(field);
        return field;
    }

    private void button(String label, boolean primary, Runnable action) {
        var button = appearance.button(label, primary, false);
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
        work(request, finished, authenticated, "", null);
    }

    private <T> void work(Callable<T> request, Consumer<T> finished, boolean authenticated,
                          String waiting, AtomicBoolean cancel) {
        if (busy) return;
        busy = true;
        if (cancel != null) {
            connecting = cancel;
            home.setVisibility(View.GONE);
            progress.show(waiting);
        }
        worker.execute(() -> {
            try {
                T value = request.call();
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing() || (cancel != null && cancel.get())) return;
                    if (cancel != null) restoreHome();
                    busy = false;
                    status.setText("");
                    finished.accept(value);
                });
            } catch (Exception failure) {
                runOnUiThread(() -> {
                    if (isDestroyed() || isFinishing() || (cancel != null && cancel.get())) return;
                    if (cancel != null) restoreHome();
                    busy = false;
                    if (authenticated && failure instanceof AccountClient.Failure rejected && rejected.status == 401) {
                        account = null;
                        vault.clear();
                        showLogin();
                        status.setText("登录已失效，请重新登录。");
                    } else {
                        status.setText(failure.getMessage());
                    }
                });
            }
        });
    }

    private void restoreHome() {
        connecting = null;
        progress.setVisibility(View.GONE);
        home.setVisibility(View.VISIBLE);
    }

    private void cancelConnection() {
        if (connecting == null) return;
        connecting.set(true);
        restoreHome();
        busy = false;
        status.setText("连接已取消。");
    }

    @Override
    public void onBackPressed() {
        if (connecting != null) cancelConnection();
        else if (!deviceHome.back()) super.onBackPressed();
    }

    @Override
    protected void onResume() {
        super.onResume();
        lastSnapshot = null;
        updates.markForeground(true);
        clock.post(heartbeat);
    }

    @Override
    protected void onPause() {
        clock.removeCallbacks(heartbeat);
        if (wakeDialog != null) {
            wakeDialog.dismiss();
            wakeDialog = null;
        }
        deviceHome.clearSecret();
        updates.markForeground(false);
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        if (connecting != null) connecting.set(true);
        updates.close();
        worker.shutdownNow();
        super.onDestroy();
    }
}
