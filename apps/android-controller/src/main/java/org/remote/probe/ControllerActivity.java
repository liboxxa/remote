package org.remote.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ClipDescription;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.graphics.Bitmap;
import android.media.MediaCodecInfo;
import android.media.MediaCodecList;
import android.media.MediaFormat;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.NetworkRequest;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.os.PersistableBundle;
import android.os.SystemClock;
import android.text.InputFilter;
import android.text.InputType;
import android.util.Log;
import android.view.Display;
import android.view.Gravity;
import android.view.InputDevice;
import android.view.MotionEvent;
import android.view.PointerIcon;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.view.WindowManager;
import android.view.inputmethod.InputMethodManager;
import android.webkit.JavascriptInterface;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.net.Inet4Address;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashSet;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;

public class ControllerActivity extends Activity {
    private static final String ORIGIN = "https://remote.invalid";
    private static final String PAGE = ORIGIN + "/receiver.html";
    private static final int CLIPBOARD_LIMIT = 1000;
    private static final Map<String, String> ASSETS = Map.of(
            "/receiver.html", "text/html",
            "/receiver.js", "text/javascript",
            "/file-transfer.js", "text/javascript",
            "/handoff.js", "text/javascript",
            "/desktop-input.js", "text/javascript",
            "/receiver-stats.js", "text/javascript",
            "/receiver.css", "text/css");
    private static final Map<String, String> SECURITY_HEADERS = Map.of(
            "Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "
                    + "frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
            "X-Content-Type-Options", "nosniff");
    private final ExecutorService offerWorker = Executors.newSingleThreadExecutor();
    private final ExecutorService cancellations = Executors.newSingleThreadExecutor();
    private EditText invitation;
    private TextView status;
    private TextView metrics;
    private SessionDiagnostics diagnostics;
    private SessionTraffic traffic;
    private Button metricsToggle;
    private Button sessionSettings;
    private SessionPanel settingsDrawer;
    private Button showDesktopButton, taskViewButton;
    private boolean shortcutsSupported;
    private boolean rotatedByUser;
    private Button inputKeyboard;
    private Button inputRightClick;
    private Button virtualMouseButton;
    private Button mouseMappingButton;
    private ConnectionProgress progress;
    private boolean desktopShown;
    private boolean sessionResumed;
    private ControlPad controlPad;
    private Button mappingButton;
    private MiniSession mini;
    private boolean miniVisible, previousFullscreen;
    private int videoWidth, videoHeight;
    private boolean showMetrics;
    private boolean imeVisible;
    private TextView mode;
    private TextView inputSection;
    private View header;
    private View sessionLayout;
    private LinearLayout.LayoutParams stageLayout;
    private View landing;
    private View footer;
    private Button connect;
    private Button disconnect;
    private Button audioButton;
    private Button qualityButton;
    private Button fpsButton;
    private Button limitButton;
    private Button av1Button;
    private String av1State = "off";
    private Button hevcButton;
    private String hevcState = "off";
    private int limitKbps, maximumKbps;
    private AlertDialog limitDialog;
    private Button resolutionButton;
    private Button displayButton;
    private Button routeButton;
    private String routes = "";
    private AlertDialog routeDialog;
    private Button controlModeButton;
    private Button privacyButton;
    private String privacyState = "";
    private Button exitFullscreen;
    private int stageMargin;
    private boolean fullscreen;
    // Relative mouse is the default for each new PC session. An in-session
    // route change must keep the current gesture mode and view-only choice.
    private boolean mouseMode = true;
    private boolean physicalMouseActive;
    private boolean localViewOnly;
    private boolean swapMouseButtons;
    private String[] displayNames = {};
    private String[] displayLabels = {};
    private int activeDisplay;
    private boolean displayWaiting;
    private static final String QUALITY_MODES = "a01234";
    private static final String[] QUALITY_LABELS = {"自动", "流畅", "均衡", "清晰", "高帧率（120 FPS）", "60 FPS"};
    private static final String[] RATE_LABELS = {"自动", "流畅", "均衡", "清晰", "超清", "高清"};
    private static final String[] FPS_LABELS = {"自动", "15 FPS", "24 FPS", "30 FPS", "120 FPS", "60 FPS", "144 FPS"};
    private static final String RESOLUTION_MODES = "a012";
    private static final String[] RESOLUTION_LABELS = {"自动", "50%（省流）", "67%（均衡）", "最高"};
    private char qualityMode = 'a';
    private char fpsMode = 'a';
    private boolean independentSettings;
    private String qualityOptions = "a012";
    private int appliedQuality = -1;
    private int appliedFps = -1;
    private AlertDialog videoSettingDialog;
    private boolean showingFps;
    private String resolutionMode = "";
    private String resolutionSize = "";
    private float highRefreshRate;
    private float refresh144;
    private boolean fps144Available;
    private Button clipboardButton;
    private FileTransfer files;
    private String clipboardEpoch = "";
    private String receivedClipboard;
    private AlertDialog clipboardDialog;
    private TextView clipboardPreview;
    private Button copyRemoteText;
    private final Handler clipboardHandler = new Handler(Looper.getMainLooper());
    private final Runnable pendingClipboard = this::sendClipboardChange;
    private final ClipboardManager.OnPrimaryClipChangedListener clipboardListener = this::queueClipboardChange;
    private boolean clipboardSync;
    private String pendingRemoteClipboard;
    private boolean clipboardPreferred = true;
    private boolean peerClipboardSync;
    private long clipboardTimestamp;
    private int clipboardAttempts;
    private boolean playAudio;
    private WebView receiver;
    private SessionOffer current;
    private SharedPreferences bindings;
    private Button devices;
    private int generation;
    private boolean submitted;
    private boolean ready;
    private boolean offlinePage;
    private ReceiverStartup startup;
    private LanNetworks lanNetworks;
    private final Runnable checkStartup = () -> advanceStartup(false);
    private final Runnable offerTimeout = () -> {
        if (current != null && !submitted) stop("连接失败 · 网络恢复超时", "连接失败");
    };
    private boolean controlGranted;
    private boolean recovering;
    private boolean changingRoute;
    private ConnectivityManager.NetworkCallback networkMonitor;
    private String networkPath;
    private Network wifiNetwork;
    private WifiManager.WifiLock interactiveWifi;
    private String startupInvitation;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        startupInvitation = takeStartupInvitation();
        if (getActionBar() != null) {
            getActionBar().hide();
        }
        var appearance = new SessionAppearance(this);
        var root = new FrameLayout(this) {
            @Override
            public PointerIcon onResolvePointerIcon(MotionEvent event, int pointerIndex) {
                return desktopShown ? PointerIcon.getSystemIcon(getContext(), PointerIcon.TYPE_NULL)
                        : super.onResolvePointerIcon(event, pointerIndex);
            }
        };
        root.addView(appearance.backdrop(), new FrameLayout.LayoutParams(-1, -1));
        var layout = new LinearLayout(this);
        sessionLayout = layout;
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setOnApplyWindowInsetsListener((view, insets) -> {
            boolean keyboard = insets.isVisible(WindowInsets.Type.ime());
            if (imeVisible && !keyboard && desktopShown && current != null) {
                receiver.evaluateJavascript("window.receiverInputTool(" + generation + ",'keyboard-close')", null);
            }
            imeVisible = keyboard;
            var bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
            if (fullscreen) {
                var safe = insets.getInsets(WindowInsets.Type.ime() | WindowInsets.Type.displayCutout());
                view.setPadding(safe.left, safe.top, safe.right, safe.bottom);
            } else {
                view.setPadding(bars.left + appearance.dp(18), bars.top + appearance.dp(10),
                        bars.right + appearance.dp(18), bars.bottom + appearance.dp(10));
            }
            return insets;
        });
        root.addView(layout, new FrameLayout.LayoutParams(-1, -1));

        var header = new LinearLayout(this);
        this.header = header;
        header.setGravity(Gravity.CENTER_VERTICAL);
        var name = appearance.label("Remote", 25, SessionAppearance.INK, true);
        name.setAccessibilityHeading(true);
        header.addView(name, new LinearLayout.LayoutParams(0, appearance.dp(44), 1));
        mode = appearance.label("远程桌面", 12, SessionAppearance.ACCENT, true);
        mode.setGravity(Gravity.CENTER);
        mode.setPadding(appearance.dp(12), appearance.dp(5), appearance.dp(12), appearance.dp(5));
        mode.setBackground(appearance.shape(SessionAppearance.ACCENT_SURFACE, 0, 8));
        header.addView(mode);
        layout.addView(header, new LinearLayout.LayoutParams(-1, -2));
        settingsDrawer = new SessionPanel(this, appearance, () -> openSessionSettings(false));
        audioButton = appearance.button("声音未开", false, false);
        audioButton.setEnabled(false);
        audioButton.setOnClickListener(view -> {
            playAudio = !playAudio;
            audioButton.setText(playAudio ? "关闭声音" : "开启声音");
            receiver.evaluateJavascript("window.setReceiverAudio(" + generation + "," + playAudio + ")", null);
            refreshMiniActions();
        });
        exitFullscreen = appearance.button("退出全屏", false, false);
        exitFullscreen.setOnClickListener(view -> setFullscreen(!fullscreen));
        qualityButton = appearance.button("画质", false, false);
        qualityButton.setOnClickListener(view -> showQuality());
        qualityButton.setVisibility(View.GONE);
        fpsButton = appearance.button("帧率", false, false);
        fpsButton.setOnClickListener(view -> showFps());
        fpsButton.setVisibility(View.GONE);
        limitButton = appearance.button("码率上限", false, false);
        limitButton.setVisibility(View.GONE);
        limitButton.setOnClickListener(view -> showVideoLimit());
        av1Button = appearance.button("AV1 编码", false, false);
        av1Button.setVisibility(View.GONE);
        av1Button.setOnClickListener(view -> switchCodec(false));
        hevcButton = appearance.button("H.265 编码", false, false);
        hevcButton.setVisibility(View.GONE);
        hevcButton.setOnClickListener(view -> switchCodec(true));
        resolutionButton = appearance.button("分辨率", false, false);
        resolutionButton.setOnClickListener(view -> showResolution());
        resolutionButton.setVisibility(View.GONE);
        controlModeButton = appearance.button("控制模式", false, false);
        controlModeButton.setOnClickListener(view -> showControlMode());
        controlModeButton.setVisibility(View.GONE);
        privacyButton = appearance.button("开启隐私屏", false, false);
        privacyButton.setVisibility(View.GONE);
        privacyButton.setOnClickListener(view -> {
            if (!controlAvailable() || !privacyButton.isEnabled()) return;
            int id = generation;
            privacyButton.setEnabled(false);
            receiver.evaluateJavascript("window.setReceiverPrivacy(" + id + "," + "off".equals(privacyState) + ")", sent -> {
                if (id == generation && !"true".equals(sent)) updatePrivacyButton();
            });
        });
        displayButton = appearance.button("显示器", false, false);
        displayButton.setVisibility(View.GONE);
        displayButton.setOnClickListener(view -> showDisplays());
        var sessionPreferences = getSharedPreferences("session-view-v1", MODE_PRIVATE);
        clipboardPreferred = sessionPreferences.getBoolean("clipboard-sync", true);
        localViewOnly = sessionPreferences.getBoolean("local-view-only", false);
        swapMouseButtons = sessionPreferences.getBoolean("swap-mouse-buttons", false);
        showMetrics = sessionPreferences.getBoolean("show-session-metrics", true);
        metricsToggle = appearance.button(showMetrics ? "隐藏状态信息" : "显示状态信息", false, false);
        metricsToggle.setOnClickListener(view -> {
            showMetrics = !showMetrics;
            sessionPreferences.edit().putBoolean("show-session-metrics", showMetrics).apply();
            metricsToggle.setText(showMetrics ? "隐藏状态信息" : "显示状态信息");
            metrics.setVisibility(showMetrics || recovering || displayWaiting ? View.VISIBLE : View.GONE);
        });
        var diagnosticButton = appearance.button("连接诊断", false, false);
        routeButton = appearance.button("切换线路", false, false);
        routeButton.setVisibility(View.GONE);
        routeButton.setOnClickListener(view -> showRoutes());
        diagnosticButton.setOnClickListener(view -> {
            if (diagnostics != null) diagnostics.show();
        });
        var trafficButton = appearance.button("流量记录", false, false);
        trafficButton.setOnClickListener(view -> SessionTraffic.show(this));
        inputKeyboard = appearance.button("键盘", false, false);
        inputKeyboard.setContentDescription("会话设置 · 键盘");
        inputKeyboard.setVisibility(View.GONE);
        inputKeyboard.setOnClickListener(view -> inputTool("keyboard"));
        inputRightClick = appearance.button("下次点击用右键", false, false);
        inputRightClick.setVisibility(View.GONE);
        inputRightClick.setOnClickListener(view -> inputTool("right"));
        virtualMouseButton = appearance.button("虚拟键鼠", false, false);
        virtualMouseButton.setVisibility(View.GONE);
        virtualMouseButton.setOnClickListener(view -> inputTool("virtual-mouse"));
        mouseMappingButton = appearance.button("鼠标映射", false, false);
        mouseMappingButton.setVisibility(View.GONE);
        mouseMappingButton.setOnClickListener(view -> showMouseMapping());

        var stage = new FrameLayout(this);
        stageLayout = new LinearLayout.LayoutParams(-1, 0, 1);
        stageMargin = appearance.dp(12);
        stageLayout.topMargin = stageMargin;
        layout.addView(stage, stageLayout);

        var card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(appearance.dp(20), appearance.dp(19), appearance.dp(20), appearance.dp(12));
        card.setBackground(appearance.glass());
        var heading = appearance.label("通过邀请连接", 22, SessionAppearance.INK, true);
        heading.setAccessibilityHeading(true);
        card.addView(heading);
        var account = appearance.button("已保存设备", true, false);
        account.setOnClickListener(view -> startActivity(new Intent(this, AccountActivity.class)));
        addSpaced(card, account, appearance.dp(12), appearance.dp(48));
        var invitationLabel = appearance.label("Windows 或手机共享的一次性邀请", 12, SessionAppearance.INK, true);
        invitation = new EditText(this);
        invitation.setId(View.generateViewId());
        invitationLabel.setLabelFor(invitation.getId());
        addSpaced(card, invitationLabel, appearance.dp(20), -2);
        invitation.setHint("粘贴邀请");
        invitation.setSingleLine();
        invitation.setTextSize(15);
        appearance.field(invitation);
        invitation.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        invitation.setFilters(new InputFilter[] { new InputFilter.LengthFilter(512) });
        invitation.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        invitation.setSaveEnabled(false);
        addSpaced(card, invitation, appearance.dp(6), appearance.dp(48));

        connect = appearance.button("连接", false, false);
        connect.setEnabled(false);
        connect.setOnClickListener(view -> connect());
        addSpaced(card, connect, appearance.dp(10), appearance.dp(48));
        bindings = getSharedPreferences("bound-windows-v1", MODE_PRIVATE);
        devices = appearance.button("设备绑定管理", false, false);
        devices.setOnClickListener(view -> showDevices());
        addSpaced(card, devices, appearance.dp(8), appearance.dp(48));
        var lastDiagnostic = appearance.button("上次连接诊断", false, false);
        lastDiagnostic.setOnClickListener(view -> SessionDiagnostics.showLatest(this));
        addSpaced(card, lastDiagnostic, appearance.dp(8), appearance.dp(48));
        var probe = appearance.button("本地解码测试", false, false);
        probe.setOnClickListener(view -> startActivity(new Intent(this, ProbeActivity.class)));
        addSpaced(card, probe, appearance.dp(8), appearance.dp(48));

        var center = new LinearLayout(this);
        center.setOrientation(LinearLayout.VERTICAL);
        center.setGravity(Gravity.CENTER);
        int cardWidth = Math.min(appearance.dp(440),
                getResources().getDisplayMetrics().widthPixels - appearance.dp(48));
        center.addView(card, new LinearLayout.LayoutParams(cardWidth, -2));
        var scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setVerticalScrollBarEnabled(false);
        scroll.addView(center, new ScrollView.LayoutParams(-1, -1));
        landing = scroll;
        stage.addView(landing, new FrameLayout.LayoutParams(-1, -1));

        receiver = new WebView(this) {
            private float hoverX, hoverY;
            private int hoverGeneration;
            private boolean hoverPending, hoverInFlight;

            private void sendLatestHover() {
                if (!hoverPending || hoverInFlight) return;
                hoverPending = false;
                if (generation != hoverGeneration || !controlAvailable() || !desktopShown) return;
                hoverInFlight = true;
                evaluateJavascript("window.receiverMouseHover(" + generation + "," + hoverX + "," + hoverY + ")", result -> {
                    hoverInFlight = false;
                    sendLatestHover();
                });
            }

            @Override
            public boolean onHoverEvent(MotionEvent event) {
                if (event.getActionMasked() == MotionEvent.ACTION_HOVER_MOVE &&
                        event.isFromSource(InputDevice.SOURCE_MOUSE) && desktopShown && controlAvailable() &&
                        getWidth() > 0 && getHeight() > 0) {
                    detectPhysicalMouse(event);
                    hoverX = event.getX() / getWidth();
                    hoverY = event.getY() / getHeight();
                    hoverGeneration = generation;
                    hoverPending = true;
                    sendLatestHover();
                    return true;
                }
                hoverPending = false;
                return super.onHoverEvent(event);
            }

            @Override
            public boolean onTouchEvent(MotionEvent event) {
                hoverPending = false;
                return super.onTouchEvent(event);
            }

        };
        receiver.setHapticFeedbackEnabled(false);
        receiver.setBackgroundColor(0xff171a20);
        receiver.setVisibility(View.INVISIBLE);
        receiver.setClipToOutline(true);
        receiver.setBackground(appearance.shape(0xff171a20, SessionAppearance.BORDER, 10));
        receiver.getSettings().setJavaScriptEnabled(true);
        receiver.getSettings().setAllowFileAccess(false);
        receiver.getSettings().setAllowContentAccess(false);
        receiver.getSettings().setMediaPlaybackRequiresUserGesture(false);
        receiver.setWebViewClient(new LocalReceiver());
        receiver.setOnGenericMotionListener((view, event) -> detectPhysicalMouse(event));
        receiver.setOnTouchListener((view, event) -> detectPhysicalMouse(event));
        receiver.addJavascriptInterface(new ReceiverBridge(), "RemoteLink");
        files = new FileTransfer(this, receiver, appearance, () -> stop("选择文件超时，会话已结束。", "文件选择超时"));
        receiver.addJavascriptInterface(files, "RemoteFiles");
        stage.addView(receiver, new FrameLayout.LayoutParams(-1, -1));
        controlPad = new ControlPad(this, appearance, keys -> {
            if (current == null || keys.length > 0 && !controlAvailable()) return;
            receiver.evaluateJavascript("window.setReceiverMappedKeys(" + generation + "," +
                    java.util.Arrays.toString(keys) + ")", null);
        });
        stage.addView(controlPad, new FrameLayout.LayoutParams(-1, -1));
        progress = new ConnectionProgress(this, appearance, this::disconnectByUser);
        progress.setBackgroundColor(0xfff2f5f8);
        progress.setClickable(true);
        stage.addView(progress, new FrameLayout.LayoutParams(-1, -1));
        metrics = appearance.label("", 11, 0xffffffff, false);
        metrics.setShadowLayer(appearance.dp(2), 0, appearance.dp(1), 0xff12151b);
        metrics.setVisibility(View.GONE);
        var metricsLayout = new FrameLayout.LayoutParams(-2, -2, Gravity.TOP | Gravity.START);
        metricsLayout.setMargins(appearance.dp(9), appearance.dp(8), appearance.dp(62), 0);
        stage.addView(metrics, metricsLayout);
        sessionSettings = settingsDrawer.handle();
        sessionSettings.setVisibility(View.GONE);
        sessionSettings.setOnClickListener(view -> openSessionSettings(true));
        var settingsLayout = new FrameLayout.LayoutParams(appearance.dp(50), appearance.dp(58), Gravity.TOP | Gravity.END);
        settingsLayout.setMargins(0, appearance.dp(7), appearance.dp(7), 0);
        stage.addView(sessionSettings, settingsLayout);
        stage.addView(settingsDrawer, new FrameLayout.LayoutParams(-1, -1));

        var statusBar = new LinearLayout(this);
        footer = statusBar;
        statusBar.setVisibility(View.GONE);
        statusBar.setOrientation(LinearLayout.VERTICAL);
        statusBar.setPadding(appearance.dp(12), appearance.dp(4), appearance.dp(6), appearance.dp(4));
        statusBar.setBackground(appearance.glass());
        status = appearance.label("先在 Windows 启动 Remote 主机。", 13, SessionAppearance.MUTED, false);
        statusBar.addView(status, new LinearLayout.LayoutParams(-1, -2));
        clipboardButton = appearance.button("剪贴板", false, false);
        clipboardButton.setVisibility(View.GONE);
        clipboardButton.setOnClickListener(view -> showClipboard());
        disconnect = appearance.button("断开", false, true);
        disconnect.setVisibility(View.GONE);
        disconnect.setOnClickListener(view -> disconnectByUser());
        var rotate = appearance.button("旋转屏幕", false, false);
        rotate.setOnClickListener(view -> {
            if (!desktopShown) return;
            boolean landscape = getResources().getConfiguration().orientation == android.content.res.Configuration.ORIENTATION_LANDSCAPE;
            rotatedByUser = true;
            setRequestedOrientation(landscape ? android.content.pm.ActivityInfo.SCREEN_ORIENTATION_SENSOR_PORTRAIT
                    : android.content.pm.ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE);
            openSessionSettings(false);
        });
        showDesktopButton = appearance.button("显示桌面", false, false);
        showDesktopButton.setOnClickListener(view -> inputTool("desktop"));
        showDesktopButton.setVisibility(View.GONE);
        taskViewButton = appearance.button("展开所有窗口", false, false);
        taskViewButton.setOnClickListener(view -> inputTool("windows"));
        taskViewButton.setVisibility(View.GONE);
        settingsDrawer.rail(inputKeyboard, RemoteArt.Icon.KEYBOARD);
        settingsDrawer.rail(showDesktopButton, RemoteArt.Icon.DESKTOP);
        settingsDrawer.rail(taskViewButton, RemoteArt.Icon.WINDOWS);
        settingsDrawer.quick(disconnect, rotate, exitFullscreen, audioButton);
        inputSection = settingsDrawer.section("操作模式");
        settingsDrawer.buttons(controlModeButton, virtualMouseButton, mouseMappingButton);
        mappingButton = appearance.button("按键映射", false, false);
        mappingButton.setVisibility(View.GONE);
        mappingButton.setOnClickListener(view -> {
            if (!controlAvailable()) return;
            openSessionSettings(false);
            inputTool("keyboard-close");
            controlPad.open();
        });
        settingsDrawer.buttons(inputRightClick, mappingButton, privacyButton);
        settingsDrawer.section("画面与显示");
        settingsDrawer.buttons(qualityButton, fpsButton, resolutionButton);
        settingsDrawer.buttons(displayButton, metricsToggle, av1Button);
        if (MiniSession.supported(this)) {
            var miniature = appearance.button("小窗模式", false, false);
            miniature.setOnClickListener(view -> enterMini());
            settingsDrawer.buttons(limitButton, miniature, hevcButton);
        } else settingsDrawer.buttons(limitButton, hevcButton);
        settingsDrawer.section("会话工具");
        settingsDrawer.buttons(clipboardButton, files.button());
        settingsDrawer.buttons(diagnosticButton, trafficButton);
        settingsDrawer.buttons(routeButton);
        addSpaced(layout, footer, appearance.dp(12), -2);

        layout.setFocusableInTouchMode(true);
        setContentView(root);
        appearance.lightBars(getWindow());
        layout.requestFocus();
        offlinePage = defaultNetwork() == 0;
        receiver.loadUrl(PAGE);
    }

    private static void addSpaced(LinearLayout parent, View child, int top, int height) {
        var params = new LinearLayout.LayoutParams(-1, height);
        params.topMargin = top;
        parent.addView(child, params);
    }

    private void showDesktop() {
        if (desktopShown) return;
        if (diagnostics != null) diagnostics.event("收到首帧");
        desktopShown = true;
        updateInteractiveWifi();
        progress.setVisibility(View.GONE);
        landing.setVisibility(View.GONE);
        receiver.setVisibility(View.VISIBLE);
        receiver.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
        sessionSettings.setVisibility(View.VISIBLE);
        updateInputTools();
        mode.setText(watchingPhone() ? "手机共享 · 仅观看" : controlAvailable() ? "键鼠控制" : "仅观看");
        setFullscreen(true);
    }

    private void openSessionSettings(boolean open) {
        settingsDrawer.open(open);
        controlPad.available(!open && controlAvailable() && desktopShown);
        if (open && desktopShown) {
            receiver.evaluateJavascript("window.releaseReceiverInput(" + generation + ")", null);
            getSystemService(InputMethodManager.class).hideSoftInputFromWindow(receiver.getWindowToken(), 0);
        }
        receiver.setImportantForAccessibility(open ? View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS
                : View.IMPORTANT_FOR_ACCESSIBILITY_AUTO);
        if (desktopShown) sessionSettings.setVisibility(open || miniVisible ? View.GONE : View.VISIBLE);
    }

    private void updateInputTools() {
        controlPad.available(desktopShown && controlAvailable() && settingsDrawer.getVisibility() != View.VISIBLE);
        mappingButton.setVisibility(controlAvailable() ? View.VISIBLE : View.GONE);
        receiver.requestUnbufferedDispatch(desktopShown && controlAvailable()
                ? InputDevice.SOURCE_CLASS_POINTER : InputDevice.SOURCE_CLASS_NONE);
        String label = controlGranted ? (localViewOnly ? "仅观看" : mouseMode ? "键鼠" : "触屏") : "控制模式";
        controlModeButton.setText(label);
        controlModeButton.setContentDescription(controlGranted ? "控制模式 · " + label : "控制模式");
        controlModeButton.setVisibility(watchingPhone() ? View.GONE : View.VISIBLE);
        controlModeButton.setEnabled(!recovering && !displayWaiting);
        updatePrivacyButton();
        inputKeyboard.setVisibility(controlAvailable() ? View.VISIBLE : View.GONE);
        int shortcutVisibility = controlAvailable() && shortcutsSupported ? View.VISIBLE : View.GONE;
        showDesktopButton.setVisibility(shortcutVisibility);
        taskViewButton.setVisibility(shortcutVisibility);
        inputRightClick.setVisibility(controlAvailable() ? View.VISIBLE : View.GONE);
        virtualMouseButton.setVisibility(controlAvailable() ? View.VISIBLE : View.GONE);
        mouseMappingButton.setVisibility(controlAvailable() ? View.VISIBLE : View.GONE);
    }

    private void updatePrivacyButton() {
        privacyButton.setVisibility(controlAvailable() && !privacyState.isEmpty() ? View.VISIBLE : View.GONE);
        privacyButton.setEnabled(controlAvailable() && ("off".equals(privacyState) || "on".equals(privacyState)
                || "unknown".equals(privacyState)));
        privacyButton.setText(switch (privacyState) {
            case "on" -> "关闭隐私屏";
            case "pending" -> "等待隐私屏确认…";
            case "local" -> "本机已退出隐私屏";
            case "unavailable" -> "隐私屏不可用";
            case "unknown" -> "状态未知 · 关闭隐私屏";
            default -> "开启隐私屏";
        });
    }

    private boolean watchingPhone() {
        return current != null && current.phoneView();
    }

    private boolean controlAvailable() {
        return !watchingPhone() && sessionResumed && !miniVisible && controlGranted && !localViewOnly && !recovering && !displayWaiting;
    }

    private void syncLocalControl() {
        receiver.evaluateJavascript("window.setReceiverLocalControl(" + generation + ","
                + (!watchingPhone() && sessionResumed && !miniVisible && !localViewOnly) + "," + !mouseMode + ")", null);
    }

    private void inputTool(String tool) {
        if (!controlAvailable()) return;
        openSessionSettings(false);
        receiver.requestFocus();
        int id = generation;
        receiver.evaluateJavascript("window.receiverInputTool(" + id + ",'" + tool + "')", active -> {
            if (generation != id || !tool.startsWith("keyboard") || !controlAvailable()) return;
            var im = getSystemService(InputMethodManager.class);
            if ("true".equals(active)) im.showSoftInput(receiver, InputMethodManager.SHOW_IMPLICIT);
            else im.hideSoftInputFromWindow(receiver.getWindowToken(), 0);
        });
    }

    private void showMouseMapping() {
        if (!controlAvailable()) return;
        new AlertDialog.Builder(this).setTitle("鼠标映射")
                .setSingleChoiceItems(new String[]{"标准左右键", "交换左右键"}, swapMouseButtons ? 1 : 0, (dialog, choice) -> {
                    dialog.dismiss();
                    swapMouseButtons = choice == 1;
                    getSharedPreferences("session-view-v1", MODE_PRIVATE).edit()
                            .putBoolean("swap-mouse-buttons", swapMouseButtons).apply();
                    applyMouseMapping();
                }).setNegativeButton("关闭", null).show();
    }

    private void applyMouseMapping() {
        receiver.evaluateJavascript("window.setReceiverMouseMapping(" + generation + "," + swapMouseButtons + ")", null);
    }

    private void enterMini() {
        if (miniVisible || current == null || !desktopShown || !sessionResumed || recovering || displayWaiting) return;
        if (files.busy()) {
            Toast.makeText(this, "请先完成或取消文件传输。", Toast.LENGTH_SHORT).show();
            return;
        }
        int id = generation;
        miniVisible = true;
        previousFullscreen = fullscreen;
        if (clipboardDialog != null) clipboardDialog.dismiss();
        openSessionSettings(false);
        metrics.setVisibility(View.GONE);
        setFullscreen(true);
        getSystemService(InputMethodManager.class).hideSoftInputFromWindow(receiver.getWindowToken(), 0);
        syncClipboardPreference();
        updateInputTools();
        // Wait for the WebView to release input even when PiP is entered
        // before the platform delivers onPause.
        receiver.evaluateJavascript("window.setReceiverLocalControl(" + id + ", false, " + !mouseMode + ")", ignored -> {
            if (!miniVisible || generation != id || current == null) return;
            if (sessionResumed && !files.busy()) {
                try {
                    mini = new MiniSession(this, () -> {
                        if (audioButton.isEnabled()) audioButton.performClick();
                    }, this::disconnectByUser);
                    if (enterPictureInPictureMode(mini.params(videoWidth, videoHeight, audioButton.isEnabled(), playAudio))) return;
                } catch (IllegalStateException | IllegalArgumentException | SecurityException ignoredError) {
                    // The system can disable PiP for an app or a display.
                }
            }
            leaveMini(true);
            Toast.makeText(this, "无法开启小窗，请检查系统画中画权限。", Toast.LENGTH_SHORT).show();
        });
    }

    private void refreshMiniActions() {
        if (mini == null || !isInPictureInPictureMode()) return;
        try {
            setPictureInPictureParams(mini.params(videoWidth, videoHeight, audioButton.isEnabled(), playAudio));
        } catch (IllegalStateException | IllegalArgumentException | SecurityException closed) {
            // A system transition can remove the window before this callback.
        }
    }

    private void leaveMini(boolean restore) {
        if (!miniVisible) return;
        miniVisible = false;
        if (mini != null) { mini.close(); mini = null; }
        if (!restore || current == null || !desktopShown) return;
        setFullscreen(previousFullscreen);
        sessionSettings.setVisibility(View.VISIBLE);
        metrics.setVisibility(showMetrics || displayWaiting || recovering ? View.VISIBLE : View.GONE);
        syncLocalControl();
        syncClipboardPreference();
        updateInputTools();
    }

    @Override public void onPictureInPictureModeChanged(boolean enabled, android.content.res.Configuration configuration) {
        super.onPictureInPictureModeChanged(enabled, configuration);
        if (enabled) refreshMiniActions();
        else if (sessionResumed) leaveMini(true);
    }

    private void setFullscreen(boolean enabled) {
        if (fullscreen == enabled || (enabled && receiver.getVisibility() != View.VISIBLE)) return;
        fullscreen = enabled;
        header.setVisibility(enabled ? View.GONE : View.VISIBLE);
        footer.setVisibility(View.GONE);
        exitFullscreen.setText(enabled ? "退出全屏" : "全屏");
        receiver.setClipToOutline(!enabled);
        stageLayout.topMargin = enabled ? 0 : stageMargin;
        sessionLayout.requestLayout();
        var insets = getWindow().getInsetsController();
        if (insets != null) {
            if (enabled) {
                insets.setSystemBarsBehavior(WindowInsetsController.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE);
                insets.hide(WindowInsets.Type.systemBars());
            } else {
                insets.show(WindowInsets.Type.systemBars());
            }
        }
        sessionLayout.requestApplyInsets();
    }

    @Override
    public void onBackPressed() {
        if (settingsDrawer.getVisibility() == View.VISIBLE) openSessionSettings(false);
        else if (controlPad.finishEdit()) return;
        else if (fullscreen) setFullscreen(false);
        else if (current != null) disconnectByUser();
        else super.onBackPressed();
    }

    private void showControlMode() {
        if (recovering || displayWaiting) return;
        if (!controlGranted) {
            new AlertDialog.Builder(this).setTitle("本次连接仅观看")
                    .setMessage("要操作键鼠，请在 Windows Remote 首页启用「键鼠控制」后重连。申请连接时，请主机勾选允许键鼠控制。")
                    .setPositiveButton("关闭", null).show();
            return;
        }
        new AlertDialog.Builder(this).setTitle("控制模式")
                .setSingleChoiceItems(new String[]{"触屏", "键鼠", "仅观看"}, localViewOnly ? 2 : mouseMode ? 1 : 0, (dialog, option) -> {
                    dialog.dismiss();
                    if (!controlGranted || recovering || displayWaiting) return;
                    localViewOnly = option == 2;
                    if (!localViewOnly) mouseMode = option == 1;
                    getSharedPreferences("session-view-v1", MODE_PRIVATE).edit()
                            .putBoolean("local-view-only", localViewOnly).apply();
                    mode.setText(localViewOnly ? "仅观看" : "键鼠控制");
                    updateInputTools();
                    syncLocalControl();
                    if (localViewOnly) getSystemService(InputMethodManager.class).hideSoftInputFromWindow(receiver.getWindowToken(), 0);
                }).setNegativeButton("关闭", null).show();
    }

    protected String takeStartupInvitation() {
        return null;
    }

    @Override public boolean dispatchKeyEvent(android.view.KeyEvent event) {
        if (controlPad != null && controlAvailable()) {
            if (controlPad.editing() && event.getKeyCode() != android.view.KeyEvent.KEYCODE_BACK &&
                    !event.isSystem()) return true;
            if (controlPad.button(event)) return true;
        }
        return super.dispatchKeyEvent(event);
    }

    @Override public boolean dispatchGenericMotionEvent(MotionEvent event) {
        if (controlPad != null && controlAvailable() && controlPad.joystick(event)) return true;
        return super.dispatchGenericMotionEvent(event);
    }

    private boolean detectPhysicalMouse(MotionEvent event) {
        if (!desktopShown) return false;
        if (event.isFromSource(InputDevice.SOURCE_MOUSE) || event.isFromSource(InputDevice.SOURCE_MOUSE_RELATIVE)) {
            if (!physicalMouseActive) {
                physicalMouseActive = true;
                receiver.evaluateJavascript("window.receiverPhysicalMouse(" + generation + ")", null);
            }
            if (!mouseMode && controlAvailable()) {
                mouseMode = true;
                updateInputTools();
                syncLocalControl();
            }
        } else if (event.getActionMasked() == MotionEvent.ACTION_DOWN &&
                event.isFromSource(InputDevice.SOURCE_TOUCHSCREEN)) {
            physicalMouseActive = false;
        }
        return false;
    }

    protected void verifiedWindows(String identity) { }

    private void saveWindowsAccess(String host, String grant) {
        if (grant == null || host == null || !host.matches("[0-9a-f]{64}")) return;
        try {
            new AccountVault(this).saveRememberedAccess(host, grant);
        } catch (Exception unavailable) {
            Log.w("Remote", "Could not retain Windows access in Android Keystore");
        }
    }

    protected void disconnectByUser() {
        stop("已断开。", "本端主动结束");
    }

    private void connect() {
        String value = invitation.getText().toString();
        if (AccountActivity.codeFromLink(value) != null) {
            var device = new Intent(Intent.ACTION_VIEW, Uri.parse(value.trim()), this, AccountActivity.class);
            device.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            startActivity(device);
            return;
        }
        connect(value);
    }

    private void connect(String value) {
        try {
            current = SessionOffer.from(value, bindings);
        } catch (IllegalArgumentException invalid) {
            footer.setVisibility(View.VISIBLE);
            status.setText(invalid.getMessage());
            return;
        }
        diagnostics = new SessionDiagnostics(this);
        traffic = new SessionTraffic();
        invitation.setText("");
        header.setVisibility(View.GONE);
        landing.setVisibility(View.GONE);
        footer.setVisibility(View.GONE);
        progress.show("正在准备连接…");
        receiver.setImportantForAccessibility(View.IMPORTANT_FOR_ACCESSIBILITY_NO_HIDE_DESCENDANTS);
        receiver.setVisibility(View.VISIBLE);
        submitted = false;
        connect.setEnabled(false);
        devices.setEnabled(false);
        disconnect.setVisibility(View.VISIBLE);
        mode.setText("连接中");
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        status.setText("正在准备连接…");
        int id = ++generation;
        boolean phone = current.phoneView();
        audioButton.setVisibility(phone ? View.GONE : View.VISIBLE);
        inputSection.setVisibility(phone ? View.GONE : View.VISIBLE);
        if (!phone) files.start(id);
        startup = new ReceiverStartup(id, SystemClock.elapsedRealtime(), offlinePage);
        advanceStartup(false);
        if (startup != null) {
            connectionStatus("等待网络恢复…");
            // Include the wait in the existing gathering budget. WAN also
            // has up to 16 seconds to fetch its ICE configuration.
            receiver.postDelayed(offerTimeout, current instanceof WanOffer ? 31000 : 8000);
        }
    }

    private long defaultNetwork() {
        // No Internet validation requirement. A local-only Wi-Fi network
        // may be enough to reach the host.
        try {
            var connectivity = getSystemService(ConnectivityManager.class);
            if (connectivity == null) return -1;
            Network network = connectivity.getActiveNetwork();
            return network == null ? 0 : network.getNetworkHandle();
        } catch (SecurityException unavailable) {
            return -1; // Unknown. Let WebRTC attempt its usual discovery.
        }
    }

    // A LAN invitation can still work on local-only Wi-Fi or Ethernet
    // with no system default. Observe available links during the wait.
    // Neither request a connection nor change the app's network binding.
    private final class LanNetworks extends ConnectivityManager.NetworkCallback {
        private final LinkedHashSet<Long> available = new LinkedHashSet<>();

        @Override
        public void onLinkPropertiesChanged(Network network, LinkProperties links) {
            if (lanNetworks != this) return;
            // LAN invitations specify IPv4 addresses.
            if (links.getLinkAddresses().stream()
                    .noneMatch(a -> a.getAddress() instanceof Inet4Address)) {
                onLost(network);
            } else if (available.add(network.getNetworkHandle())) {
                receiver.post(checkStartup);
            }
        }

        @Override
        public void onLost(Network network) {
            if (lanNetworks != this || !available.remove(network.getNetworkHandle())) return;
            startup.lost(network.getNetworkHandle());
            receiver.post(checkStartup);
        }
    }

    private long startupNetwork() {
        long network = defaultNetwork();
        if (network != 0 || !(current instanceof LanOffer)) return network;
        if (lanNetworks == null) {
            var request = new NetworkRequest.Builder()
                    .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                    .addTransportType(NetworkCapabilities.TRANSPORT_ETHERNET).build();
            var monitor = new LanNetworks();
            try {
                getSystemService(ConnectivityManager.class).registerNetworkCallback(
                        request, monitor, new Handler(Looper.getMainLooper()));
                lanNetworks = monitor;
            } catch (RuntimeException unavailable) {
                // The system can also cap the number of network callbacks.
                return -1;
            }
        }
        return lanNetworks.available.isEmpty() ? 0 : lanNetworks.available.iterator().next();
    }

    private void clearStartup() {
        receiver.removeCallbacks(checkStartup);
        if (lanNetworks != null) {
            getSystemService(ConnectivityManager.class).unregisterNetworkCallback(lanNetworks);
            lanNetworks = null;
        }
        startup = null;
    }

    private void advanceStartup(boolean pageFinished) {
        if (startup == null || current == null || submitted) return;
        receiver.removeCallbacks(checkStartup);
        long now = SystemClock.elapsedRealtime();
        switch (startup.advance(generation, now, startupNetwork(), pageFinished)) {
            case WAIT -> receiver.postDelayed(checkStartup, startup.nextCheck(now));
            case RELOAD -> {
                ready = false;
                offlinePage = true;
                receiver.postDelayed(checkStartup, startup.nextCheck(now));
                receiver.reload();
            }
            case START -> {
                clearStartup();
                offlinePage = false;
                connectionStatus("正在准备连接…");
                prepareOffer(generation);
            }
            case EXPIRED -> stop("连接失败 · 网络恢复超时", "连接失败");
            case IGNORE -> clearStartup();
        }
    }

    private void prepareOffer(int id) {
        boolean phone = current.phoneView();
        highRefreshRate = findHighRefreshRate(119);
        refresh144 = findHighRefreshRate(143);
        boolean offer120 = highRefreshRate > 0 &&
                !getSharedPreferences("session-view-v1", MODE_PRIVATE).getBoolean("prefer-resolution", false);
        boolean offer144 = offer120 && refresh144 > 0;
        SessionOffer offered = current;
        offerWorker.execute(() -> {
            try {
                String ice = offered.iceServers().toString();
                if (phone) {
                    runOnUiThread(() -> {
                        if (id == generation && current == offered) {
                            receiver.evaluateJavascript("window.watchPhone(" + id + "," + ice + ")", null);
                        }
                    });
                    return;
                }
                // Cover the highest bitrate the host may send at each advertised size and cadence.
                boolean canReceiveHighRefresh = offer120 && supportsAvcDecoder(
                        1920, 1080, 120, 26_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel51, true);
                boolean canReceiveFullHD = supportsAvcDecoder(
                        1920, 1080, 60, 16_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel42, false);
                boolean canReceiveUltraHD = supportsAvcDecoder(
                        3840, 2160, 30, 36_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel51, false);
                boolean canReceiveQuadHD = supportsAvcDecoder(
                        2560, 1440, 60, 32_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel51, false);
                boolean canReceiveQHD1600 = canReceiveQuadHD && supportsAvcDecoder(
                        2560, 1600, 60, 32_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel51, false);
                boolean canReceiveQuadHD120 = canReceiveHighRefresh && canReceiveQuadHD && supportsAvcDecoder(
                        2560, 1440, 120, 48_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel52, true);
                boolean canReceiveQHD1600At120 = canReceiveQuadHD120 && canReceiveQHD1600 && supportsAvcDecoder(
                        2560, 1600, 120, 48_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel52, true);
                int quadHD120Height = canReceiveQHD1600At120 ? 1600 : canReceiveQuadHD120 ? 1440 : 0;
                boolean canReceiveUltraHD60 = canReceiveUltraHD && supportsAvcDecoder(
                        3840, 2160, 60, 50_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel52, true);
                boolean canReceiveUltraHD120 = canReceiveHighRefresh && canReceiveUltraHD60 && supportsAvcDecoder(
                        3840, 2160, 120, 80_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel6, true);
                boolean full144 = offer144 && canReceiveHighRefresh && canReceiveFullHD && supportsAvcDecoder(
                        1920, 1080, 144, 26_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel52, true);
                boolean quad144 = full144 && canReceiveQuadHD120 && supportsAvcDecoder(
                        2560, 1440, 144, 48_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel52, true);
                boolean tall144 = quad144 && canReceiveQHD1600At120 && supportsAvcDecoder(
                        2560, 1600, 144, 48_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel6, true);
                boolean ultra144 = full144 && canReceiveUltraHD120 && supportsAvcDecoder(
                        3840, 2160, 144, 80_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel61, true);
                boolean wideRate = canReceiveUltraHD && supportsAvcDecoder(
                        3840, 2160, 30, 240_000_000, MediaCodecInfo.CodecProfileLevel.AVCLevel51, true);
                int av1Level = canReceiveFullHD ? av1DecoderLevel() : 0;
                int hevcLevel = canReceiveFullHD ? hevcDecoderLevel() : 0;
                runOnUiThread(() -> {
                    if (id == generation && current == offered) {
                        receiver.evaluateJavascript("window.connectReceiver(" + id + "," + ice + ","
                                + (offered instanceof WanOffer) + "," + canReceiveHighRefresh
                                + "," + canReceiveFullHD + "," + canReceiveUltraHD + "," + canReceiveQuadHD
                                + "," + canReceiveUltraHD60 + "," + (sessionResumed && !localViewOnly)
                                + "," + canReceiveQHD1600 + "," + (!localViewOnly &&
                                    getSharedPreferences("session-view-v1", MODE_PRIVATE).getBoolean("auto-route-audio", true))
                                + "," + canReceiveUltraHD120 + "," + !mouseMode + "," + quadHD120Height
                                + ",{full:" + full144 + ",quad:" + (tall144 ? 1600 : quad144 ? 1440 : 0)
                                + ",ultra:" + ultra144 + ",wide:" + wideRate + ",av1:" + av1Level
                                + ",hevc:" + hevcLevel + "})", null);
                    }
                });
            } catch (Exception failure) {
                runOnUiThread(() -> {
                    if (id == generation && current == offered) {
                        stop("连接失败 · " + failure.getMessage(), "连接失败");
                    }
                });
            }
        });
    }

    private void showDevices() {
        String[] ids = bindings.getAll().keySet().stream().sorted().toArray(String[]::new);
        var dialog = new AlertDialog.Builder(this).setTitle("已绑定设备").setNegativeButton("关闭", null);
        if (ids.length == 0) {
            dialog.setMessage("还没有绑定 Windows 设备。").show();
            return;
        }
        String[] names = java.util.Arrays.stream(ids).map(id -> "Windows · " + id.substring(0, 16))
                .toArray(String[]::new);
        dialog.setItems(names, (list, index) -> new AlertDialog.Builder(this)
                .setTitle("解除设备绑定")
                .setMessage(ids[index])
                .setNegativeButton("取消", null)
                .setPositiveButton("解除绑定", (confirmation, action) -> {
                    bindings.edit().remove(ids[index]).apply();
                    new AccountVault(this).forgetRememberedAccess(ids[index]);
                })
                .show()).show();
    }

    private void stop(String reason, String diagnosticEvent) {
        clearStartup();
        receiver.removeCallbacks(offerTimeout);
        controlPad.reset();
        boolean wasMini = miniVisible || isInPictureInPictureMode();
        leaveMini(false);
        if (traffic != null) {
            traffic.finish(this);
            traffic = null;
        }
        if (diagnostics != null) {
            diagnostics.finish(diagnosticEvent);
            diagnostics = null;
        }
        setFullscreen(false);
        if (rotatedByUser) {
            rotatedByUser = false;
            setRequestedOrientation(android.content.pm.ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED);
        }
        shortcutsSupported = false;
        showDesktopButton.setVisibility(View.GONE);
        taskViewButton.setVisibility(View.GONE);
        settingsDrawer.status("正在接收画面");
        desktopShown = false;
        updateInteractiveWifi();
        receiver.requestUnbufferedDispatch(InputDevice.SOURCE_CLASS_NONE);
        openSessionSettings(false);
        sessionSettings.setVisibility(View.GONE);
        metrics.setVisibility(View.GONE);
        progress.setVisibility(View.GONE);
        header.setVisibility(View.VISIBLE);
        controlModeButton.setVisibility(View.GONE);
        privacyState = "";
        privacyButton.setVisibility(View.GONE);
        inputKeyboard.setVisibility(View.GONE);
        inputRightClick.setVisibility(View.GONE);
        virtualMouseButton.setVisibility(View.GONE);
        mouseMappingButton.setVisibility(View.GONE);
        mappingButton.setVisibility(View.GONE);
        mouseMode = true;
        physicalMouseActive = false;
        controlModeButton.setText("控制模式");
        controlModeButton.setContentDescription("控制模式");
        ++generation;
        files.stop();
        setClipboardEpoch("");
        controlGranted = false;
        recovering = false;
        changingRoute = false;
        playAudio = false;
        qualityMode = 'a';
        fpsMode = 'a';
        independentSettings = false;
        qualityOptions = "a012";
        fps144Available = false;
        appliedQuality = -1;
        appliedFps = -1;
        if (videoSettingDialog != null) videoSettingDialog.dismiss();
        if (limitDialog != null) limitDialog.dismiss();
        maximumKbps = limitKbps = 0;
        av1State = "off";
        av1Button.setVisibility(View.GONE);
        hevcState = "off";
        hevcButton.setVisibility(View.GONE);
        limitButton.setVisibility(View.GONE);
        setPreferredRefreshRate(0);
        qualityButton.setVisibility(View.GONE);
        fpsButton.setVisibility(View.GONE);
        resolutionButton.setVisibility(View.GONE);
        resolutionMode = resolutionSize = "";
        displayButton.setVisibility(View.GONE);
        displayNames = new String[0];
        setRoutes("");
        displayLabels = new String[0];
        displayWaiting = false;
        audioButton.setText("声音未开");
        audioButton.setEnabled(false);
        if (current != null) {
            SessionOffer stopped = current;
            stopped.cancel(cancellations);
            current = null;
        }
        receiver.evaluateJavascript("window.stopReceiver()", null);
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        connect.setEnabled(ready);
        devices.setEnabled(true);
        disconnect.setVisibility(View.GONE);
        mode.setText("远程桌面");
        receiver.setVisibility(View.INVISIBLE);
        landing.setVisibility(View.VISIBLE);
        footer.setVisibility(View.VISIBLE);
        status.setText(reason);
        if (wasMini && !isFinishing() && !isDestroyed()) finish();
    }

    private void showQuality() {
        if (appliedQuality < 0 || recovering) return;
        if (independentSettings) {
            showVideoSetting("画质", "rate", RATE_LABELS, qualityMode, appliedQuality);
            return;
        }
        String options = qualityOptions;
        String[] labels = options.chars().mapToObj(mode -> QUALITY_LABELS[QUALITY_MODES.indexOf(mode)])
                .toArray(String[]::new);
        new AlertDialog.Builder(this).setTitle("当前画质 · " + QUALITY_LABELS[appliedQuality + 1])
                .setSingleChoiceItems(labels, options.indexOf(qualityMode), (dialog, option) -> {
                    dialog.dismiss();
                    receiver.evaluateJavascript("window.setReceiverQuality(" + generation + ",'"
                            + options.charAt(option) + "')", null);
                })
                .setNegativeButton("关闭", null).show();
    }

    private void showFps() {
        if (!independentSettings || appliedFps < 0 || recovering) return;
        showVideoSetting("帧率", "fps", FPS_LABELS, fpsMode, appliedFps);
    }

    private void switchCodec(boolean hevc) {
        String state = hevc ? hevcState : av1State;
        if (recovering || current == null || !(state.equals("active") || state.equals("ready"))) return;
        int id = generation;
        boolean enable = state.equals("ready");
        String name = hevc ? "H.265" : "AV1";
        String method = hevc ? "window.setReceiverHEVC(" : "window.setReceiverAV1(";
        receiver.evaluateJavascript(method + id + "," + enable + ")", sent -> {
            if (id != generation || current == null) return;
            Toast.makeText(this, !"true".equals(sent) ? "画面切换中，请稍后重试" :
                    enable ? "正在切换到 " + name + "，最高 60 帧" : "正在恢复 H.264", Toast.LENGTH_SHORT).show();
        });
    }

    private void showVideoLimit() {
        if (maximumKbps <= 0 || recovering || displayWaiting || limitDialog != null) return;
        int id = generation;
        var field = new EditText(this);
        field.setHint("不限");
        field.setInputType(InputType.TYPE_CLASS_NUMBER);
        field.setFilters(new InputFilter[]{new InputFilter.LengthFilter(6)});
        field.setContentDescription("码率上限（kbps）");
        var holder = new FrameLayout(this);
        int padding = Math.round(22 * getResources().getDisplayMetrics().density);
        holder.setPadding(padding, 0, padding, 0);
        holder.addView(field);
        if (limitKbps > 0) field.setText(Integer.toString(limitKbps));
        field.selectAll();
        limitDialog = new AlertDialog.Builder(this).setTitle("视频码率上限")
                .setMessage("本次连接最高 " + maximumKbps + " kbps。输入 250 的倍数，超过 16000 时输入 1000 的倍数。"
                        + (maximumKbps > 80000 ? "高码率需原始分辨率、最高画质和稳定的高速网络。" :
                        "上限只限制视频，实际码率由画质、画面变化和网络共同决定。"))
                .setView(holder)
                .setPositiveButton("应用", null)
                .setNeutralButton("不限", (dialog, which) -> applyVideoLimit(id, 0))
                .setNegativeButton("取消", null)
                .setOnDismissListener(dialog -> { if (dialog == limitDialog) limitDialog = null; }).show();
        limitDialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            String raw = field.getText().toString();
            int value;
            try { value = raw.isEmpty() ? 0 : Integer.parseInt(raw); }
            catch (NumberFormatException ignored) { value = -1; }
            if (value < 0 || value > maximumKbps || value % (value > 16000 ? 1000 : 250) != 0) {
                field.setError("请输入范围内的有效码率");
                return;
            }
            if (limitDialog != null) limitDialog.dismiss();
            applyVideoLimit(id, value);
        });
    }

    private void applyVideoLimit(int id, int value) {
        if (id != generation || recovering || current == null || maximumKbps == 0) return;
        receiver.evaluateJavascript("window.setReceiverLimit(" + id + "," + value + ")", sent -> {
            if (id == generation && !"true".equals(sent)) Toast.makeText(this, "画面切换中，请稍后重试", Toast.LENGTH_SHORT).show();
        });
    }

    private void showResolution() {
        if (resolutionMode.isEmpty() || recovering) return;
        int id = generation;
        new AlertDialog.Builder(this).setTitle("当前分辨率 · " + resolutionSize)
                .setSingleChoiceItems(RESOLUTION_LABELS, RESOLUTION_MODES.indexOf(resolutionMode), (dialog, option) -> {
                    dialog.dismiss();
                    if (id == generation && current != null) {
                        receiver.evaluateJavascript("window.setReceiverResolution(" + id + ",'"
                                + RESOLUTION_MODES.charAt(option) + "')", null);
                    }
                }).setNegativeButton("关闭", null).show();
    }

    private void showVideoSetting(String title, String setting, String[] names, char selected, int applied) {
        showingFps = setting.equals("fps");
        String options = qualityOptions + (showingFps && fps144Available ? "5" : "");
        int id = generation;
        String[] labels = options.chars().mapToObj(value -> names[(QUALITY_MODES + "5").indexOf(value)]).toArray(String[]::new);
        var builder = new AlertDialog.Builder(this).setTitle("当前" + title + " · " + names[applied + 1])
                .setSingleChoiceItems(labels, options.indexOf(selected), (dialog, option) -> {
                    dialog.dismiss();
                    if (id == generation && current != null) {
                        receiver.evaluateJavascript("window.setReceiverVideoSetting(" + id + ",'" + setting + "','"
                                + options.charAt(option) + "')", null);
                    }
                }).setNegativeButton("关闭", null);
        if (!showingFps) {
            builder.setPositiveButton("全部最高", (dialog, which) -> setVideoPreset(id, true))
                    .setNeutralButton("全部自动", (dialog, which) -> setVideoPreset(id, false));
        }
        videoSettingDialog = builder.setOnDismissListener(dialog -> {
                    if (dialog == videoSettingDialog) videoSettingDialog = null;
                }).show();
    }

    private void setVideoPreset(int id, boolean maximum) {
        if (id != generation || current == null || recovering || displayWaiting) return;
        receiver.evaluateJavascript("window.setReceiverVideoPreset(" + id + "," + maximum + ")", null);
    }

    private void setRoutes(String options) {
        routes = "u".equals(options) || "t".equals(options) || "ut".equals(options) ? options : "";
        if (routeDialog != null) routeDialog.dismiss();
        routeButton.setVisibility(routes.isEmpty() ? View.GONE : View.VISIBLE);
    }

    private void showRoutes() {
        if (recovering || displayWaiting || routes.isEmpty() || routeDialog != null) return;
        int id = generation;
        String options = "a" + routes;
        String[] labels = new String[options.length()];
        for (int i = 0; i < labels.length; i++) {
            labels[i] = switch (options.charAt(i)) {
                case 'u' -> "中继 UDP";
                case 't' -> "中继 TCP";
                default -> "自动（直连优先）";
            };
        }
        routeDialog = new AlertDialog.Builder(this).setTitle("切换线路时会短暂暂停控制")
                .setItems(labels, (dialog, selection) -> {
                    if (generation != id || recovering || !options.equals("a" + routes)) return;
                    String route = switch (options.charAt(selection)) {
                        case 'u' -> "udp";
                        case 't' -> "tcp";
                        default -> "auto";
                    };
                    receiver.evaluateJavascript("window.requestReceiverRoute(" + id + "," + JSONObject.quote(route) + ")", sent -> {
                        if (generation != id) return;
                        if ("true".equals(sent)) {
                            openSessionSettings(false);
                            if (diagnostics != null) diagnostics.event("手动切换线路 · " + labels[selection]);
                        } else Toast.makeText(this, "暂时无法切换线路", Toast.LENGTH_SHORT).show();
                    });
                }).setNegativeButton("取消", null)
                .setOnDismissListener(dialog -> { if (dialog == routeDialog) routeDialog = null; }).show();
    }

    private void showDisplays() {
        if (displayNames.length < 2 || displayWaiting || recovering) return;
        var names = displayNames;
        int id = generation;
        new AlertDialog.Builder(this).setTitle("选择显示器")
                .setSingleChoiceItems(displayLabels, activeDisplay, (dialog, selected) -> {
                    dialog.dismiss();
                    if (id == generation && current != null && !displayWaiting) {
                        receiver.evaluateJavascript("window.selectReceiverDisplay(" + id + ",'"
                                + names[selected] + "')", null);
                    }
                }).setNegativeButton("关闭", null).show();
    }

    private float findHighRefreshRate(int minimum) {
        Display display = getDisplay();
        if (display == null) return 0;
        Display.Mode active = display.getMode();
        float preferred = 0;
        for (Display.Mode candidate : display.getSupportedModes()) {
            float refresh = candidate.getRefreshRate();
            if (candidate.getPhysicalWidth() == active.getPhysicalWidth()
                    && candidate.getPhysicalHeight() == active.getPhysicalHeight()
                    && refresh >= minimum && (preferred == 0 || refresh < preferred)) {
                preferred = refresh;
            }
        }
        if (android.os.Build.VERSION.SDK_INT >= 31) {
            for (float refresh : active.getAlternativeRefreshRates()) {
                if (refresh >= minimum && (preferred == 0 || refresh < preferred)) preferred = refresh;
            }
        }
        return preferred;
    }

    private static int av1DecoderLevel() {
        try {
            if (!supportsDecoder(1920, 1080, 60, 16_000_000, MediaCodecInfo.CodecProfileLevel.AV1Level41, true, MediaFormat.MIMETYPE_VIDEO_AV1)) return 0;
            return supportsDecoder(3840, 2160, 60, 50_000_000, MediaCodecInfo.CodecProfileLevel.AV1Level52, true, MediaFormat.MIMETYPE_VIDEO_AV1) ? 14 : 9;
        } catch (RuntimeException unavailable) {
            return 0;
        }
    }

    private static int hevcDecoderLevel() {
        try {
            String mime = MediaFormat.MIMETYPE_VIDEO_HEVC;
            if (!supportsDecoder(1920, 1080, 60, 16_000_000, MediaCodecInfo.CodecProfileLevel.HEVCMainTierLevel41, true, mime)) return 0;
            return supportsDecoder(3840, 2160, 60, 40_000_000, MediaCodecInfo.CodecProfileLevel.HEVCMainTierLevel51, true, mime) ? 153 : 123;
        } catch (RuntimeException unavailable) {
            return 0;
        }
    }

    private static boolean supportsAvcDecoder(int width, int height, int frameRate, int bitRate, int level, boolean hardwareOnly) {
        return supportsDecoder(width, height, frameRate, bitRate, level, hardwareOnly, MediaFormat.MIMETYPE_VIDEO_AVC);
    }

    private static boolean supportsDecoder(int width, int height, int frameRate, int bitRate, int level, boolean hardwareOnly, String mime) {
        for (MediaCodecInfo codec : new MediaCodecList(MediaCodecList.REGULAR_CODECS).getCodecInfos()) {
            if (codec.isEncoder() || codec.isAlias() || (hardwareOnly && !codec.isHardwareAccelerated())) continue;
            for (String type : codec.getSupportedTypes()) {
                if (!mime.equalsIgnoreCase(type)) continue;
                MediaCodecInfo.CodecCapabilities capabilities;
                try {
                    capabilities = codec.getCapabilitiesForType(type);
                } catch (IllegalArgumentException unavailable) {
                    continue;
                }
                var video = capabilities.getVideoCapabilities();
                if (video == null || !video.areSizeAndRateSupported(width, height, frameRate)
                        || !video.getBitrateRange().contains(bitRate)) continue;
                if ((width == 3840 && frameRate >= 60 || width == 2560 && frameRate >= 120 || frameRate >= 144)
                        && !sustainsHighRate(video, width, height, frameRate)) continue;
                for (var profile : capabilities.profileLevels) {
                    boolean compatible = mime.equals(MediaFormat.MIMETYPE_VIDEO_HEVC) ? profile.profile == MediaCodecInfo.CodecProfileLevel.HEVCProfileMain :
                            mime.equals(MediaFormat.MIMETYPE_VIDEO_AV1) ? profile.profile == MediaCodecInfo.CodecProfileLevel.AV1ProfileMain8 :
                            profile.profile == MediaCodecInfo.CodecProfileLevel.AVCProfileBaseline
                            || profile.profile == MediaCodecInfo.CodecProfileLevel.AVCProfileConstrainedBaseline;
                    if (compatible && profile.level >= level) {
                        return true;
                    }
                }
            }
        }
        return false;
    }

    private static boolean sustainsHighRate(MediaCodecInfo.VideoCapabilities video, int width, int height, int fps) {
        var points = video.getSupportedPerformancePoints();
        if (points != null && !points.isEmpty()) {
            var required = new MediaCodecInfo.VideoCapabilities.PerformancePoint(width, height, fps);
            return points.stream().anyMatch(point -> point.covers(required));
        }
        // Older vendor codecs may publish measured throughput without a
        // performance-point table. Require the lower estimate at this size.
        try {
            var measured = video.getAchievableFrameRatesFor(width, height);
            return measured != null && measured.getLower() >= fps - 1;
        } catch (IllegalArgumentException | UnsupportedOperationException unavailable) {
            return false;
        }
    }

    private void setPreferredRefreshRate(float refreshRate) {
        var params = getWindow().getAttributes();
        if (params.preferredRefreshRate == refreshRate) return;
        params.preferredRefreshRate = refreshRate;
        getWindow().setAttributes(params);
    }

    private void showClipboard() {
        if (clipboardEpoch.isEmpty() || recovering || clipboardDialog != null) return;
        var appearance = new SessionAppearance(this);
        var panel = new LinearLayout(this);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setPadding(appearance.dp(20), appearance.dp(10), appearance.dp(20), 0);
        var sync = new CheckBox(this);
        sync.setText("同步本次会话中新复制的文本");
        sync.setChecked(clipboardPreferred);
        sync.setOnCheckedChangeListener((view, enabled) -> {
            clipboardPreferred = enabled;
            getSharedPreferences("session-view-v1", MODE_PRIVATE).edit().putBoolean("clipboard-sync", enabled).apply();
            syncClipboardPreference();
        });
        panel.addView(sync);
        clipboardPreview = appearance.label("", 14, SessionAppearance.INK, false);
        clipboardPreview.setMaxLines(3);
        clipboardPreview.setEllipsize(android.text.TextUtils.TruncateAt.END);
        panel.addView(clipboardPreview);
        copyRemoteText = appearance.button("复制收到的文字", false, false);
        copyRemoteText.setOnClickListener(view -> copyReceivedClipboard());
        addSpaced(panel, copyRemoteText, appearance.dp(8), appearance.dp(48));
        updateClipboardPreview();
        var outgoing = new EditText(this);
        outgoing.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE
                | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        outgoing.setImeOptions(android.view.inputmethod.EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        outgoing.setFilters(new InputFilter[]{new InputFilter.LengthFilter(CLIPBOARD_LIMIT)});
        outgoing.setMaxLines(4);
        outgoing.setHint("发给 Windows 的文字");
        outgoing.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        outgoing.setSaveEnabled(false);
        appearance.field(outgoing);
        addSpaced(panel, outgoing, appearance.dp(12), -2);
        var read = appearance.button("读取本机剪贴板", false, false);
        read.setOnClickListener(view -> {
            if (clipboardEpoch.isEmpty() || recovering) return;
            String text = plainClipboard(getSystemService(ClipboardManager.class).getPrimaryClip());
            if (text == null) {
                clipboardNotice("请使用 1–1000 UTF-8 字节的纯文本。");
            } else {
                outgoing.setText(text);
                outgoing.setSelection(outgoing.length());
            }
        });
        addSpaced(panel, read, appearance.dp(8), appearance.dp(48));
        var scroll = new ScrollView(this);
        scroll.addView(panel);
        var dialog = new AlertDialog.Builder(this).setTitle("文本剪贴板").setView(scroll)
                .setNegativeButton("关闭", null).setPositiveButton("发送文字", null).create();
        clipboardDialog = dialog;
        dialog.setOnDismissListener(ignored -> {
            clipboardDialog = null;
            clipboardPreview = null;
            copyRemoteText = null;
        });
        dialog.show();
        dialog.getWindow().setBackgroundDrawable(appearance.glass());
        dialog.getWindow().setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_STATE_ALWAYS_HIDDEN
                | WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(view -> {
            String text = outgoing.getText().toString();
            if (!validClipboard(text)) {
                outgoing.setError("请输入 1–1000 UTF-8 字节的纯文本。");
                return;
            }
            String epoch = clipboardEpoch;
            int id = generation;
            if (epoch.isEmpty() || recovering) return;
            receiver.evaluateJavascript("window.sendReceiverClipboard(" + id + "," + JSONObject.quote(epoch)
                    + "," + JSONObject.quote(text) + ")", result -> {
                if (id != generation || !epoch.equals(clipboardEpoch) || clipboardDialog != dialog) return;
                if ("true".equals(result)) {
                    outgoing.setText("");
                    clipboardNotice("文字已交给传输通道。");
                } else {
                    clipboardNotice("剪贴板通道繁忙，请稍后再试。");
                }
            });
        });
    }

    private static boolean validClipboard(String text) {
        return !text.isEmpty() && text.length() <= CLIPBOARD_LIMIT && text.indexOf(0) < 0
                && StandardCharsets.UTF_8.newEncoder().canEncode(text)
                && text.getBytes(StandardCharsets.UTF_8).length <= CLIPBOARD_LIMIT;
    }

    private void copyReceivedClipboard() {
        if (clipboardEpoch.isEmpty() || recovering || receivedClipboard == null) return;
        writePrivateClipboard(receivedClipboard);
        clipboardNotice("已复制收到的文字。");
    }

    private void writePrivateClipboard(String text) {
        writePrivateClipboard(this, "Remote", text);
    }

    static void writePrivateClipboard(Context context, String label, String text) {
        var clip = ClipData.newPlainText(label, text);
        var extras = new PersistableBundle();
        extras.putBoolean("android.content.extra.IS_SENSITIVE", true);
        clip.getDescription().setExtras(extras);
        context.getSystemService(ClipboardManager.class).setPrimaryClip(clip);
    }

    private static String plainClipboard(ClipData clip) {
        if (clip == null || clip.getItemCount() != 1 ||
                !clip.getDescription().hasMimeType(ClipDescription.MIMETYPE_TEXT_PLAIN)) return null;
        var item = clip.getItemAt(0);
        if (item.getHtmlText() != null || item.getUri() != null || item.getIntent() != null || item.getText() == null) return null;
        String text = item.getText().toString();
        return validClipboard(text) ? text : null;
    }

    private void setClipboardSync(boolean enabled) {
        enabled = enabled && sessionResumed && !miniVisible && clipboardPreferred && peerClipboardSync &&
                !clipboardEpoch.isEmpty() && !recovering;
        if (!enabled) pendingRemoteClipboard = null;
        if (clipboardSync == enabled) return;
        clipboardSync = enabled;
        clipboardHandler.removeCallbacks(pendingClipboard);
        var manager = getSystemService(ClipboardManager.class);
        if (enabled) {
            var description = manager.getPrimaryClipDescription();
            clipboardTimestamp = description == null ? System.currentTimeMillis() : description.getTimestamp();
            manager.addPrimaryClipChangedListener(clipboardListener);
        } else manager.removePrimaryClipChangedListener(clipboardListener);
    }

    private void syncClipboardPreference() {
        if (!clipboardEpoch.isEmpty()) {
            receiver.evaluateJavascript("window.setReceiverClipboardPreference(" + generation + "," +
                    (sessionResumed && !miniVisible && clipboardPreferred) + ")", null);
        }
        setClipboardSync(true);
    }

    private boolean clipboardWindowFocused() {
        return hasWindowFocus() || (clipboardDialog != null && clipboardDialog.getWindow() != null &&
                clipboardDialog.getWindow().getDecorView().hasWindowFocus());
    }

    private void applyPendingClipboard() {
        if (!clipboardSync || pendingRemoteClipboard == null || !clipboardWindowFocused()) return;
        writePrivateClipboard(pendingRemoteClipboard);
        pendingRemoteClipboard = null;
    }

    @Override
    public void onWindowFocusChanged(boolean focused) {
        super.onWindowFocusChanged(focused);
        if (!focused && controlPad != null) controlPad.release();
        if (focused && clipboardSync) {
            applyPendingClipboard();
            queueClipboardChange();
        }
    }

    private void queueClipboardChange() {
        clipboardAttempts = 0;
        clipboardHandler.removeCallbacks(pendingClipboard);
        clipboardHandler.postDelayed(pendingClipboard, 320);
    }

    private void sendClipboardChange() {
        if (!clipboardSync || recovering || !clipboardWindowFocused()) return;
        var manager = getSystemService(ClipboardManager.class);
        var description = manager.getPrimaryClipDescription();
        if (description == null || description.getTimestamp() <= clipboardTimestamp) return;
        long stamp = description.getTimestamp();
        var extras = description.getExtras();
        if (extras != null && extras.getBoolean("android.content.extra.IS_SENSITIVE")) {
            clipboardTimestamp = stamp;
            return;
        }
        var clip = manager.getPrimaryClip();
        if (clip == null || clip.getDescription().getTimestamp() != stamp) return;
        String text = plainClipboard(clip);
        if (text == null) return;
        String epoch = clipboardEpoch;
        int id = generation;
        receiver.evaluateJavascript("window.sendReceiverClipboard(" + id + "," + JSONObject.quote(epoch)
                + "," + JSONObject.quote(text) + ")", result -> {
            if (!clipboardSync || id != generation || !epoch.equals(clipboardEpoch)) return;
            if ("true".equals(result)) clipboardTimestamp = Math.max(clipboardTimestamp, stamp);
            else if (++clipboardAttempts <= 3) {
                clipboardHandler.removeCallbacks(pendingClipboard);
                clipboardHandler.postDelayed(pendingClipboard, 400);
            }
        });
    }

    private void clipboardNotice(String message) {
        Toast.makeText(this, message, Toast.LENGTH_SHORT).show();
    }

    private void setClipboardEpoch(String epoch) {
        if (clipboardEpoch.equals(epoch)) return;
        setClipboardSync(false);
        peerClipboardSync = false;
        clipboardEpoch = epoch;
        receivedClipboard = null;
        if (clipboardDialog != null) clipboardDialog.dismiss();
        clipboardButton.setVisibility(epoch.isEmpty() ? View.GONE : View.VISIBLE);
        syncClipboardPreference();
    }

    private void updateClipboardPreview() {
        if (clipboardPreview == null) return;
        clipboardPreview.setText(receivedClipboard == null ? "等待 Windows 发送文字。" : receivedClipboard);
        copyRemoteText.setEnabled(receivedClipboard != null);
    }

    // A sparse desktop can leave the radio asleep between input events.
    // This is a foreground Wi-Fi hint, never a background CPU wake lock.
    private void updateInteractiveWifi() {
        boolean active = sessionResumed && desktopShown && wifiNetwork != null;
        if (active == (interactiveWifi != null)) return;
        try {
            if (active) {
                var manager = getApplicationContext().getSystemService(WifiManager.class);
                if (manager == null) return;
                var lock = manager.createWifiLock(WifiManager.WIFI_MODE_FULL_LOW_LATENCY, "Remote:desktop");
                lock.setReferenceCounted(false);
                lock.acquire();
                interactiveWifi = lock;
            } else {
                interactiveWifi.release();
                interactiveWifi = null;
            }
        } catch (RuntimeException unavailable) {
            // Unsupported vendor implementations must not interrupt sharing or input release.
            Log.w("RemoteNetwork", "Wi-Fi latency hint unavailable");
        }
    }

    @Override
    protected void onStart() {
        super.onStart();
        var connectivity = getSystemService(ConnectivityManager.class);
        if (connectivity == null) return;
        networkMonitor = new ConnectivityManager.NetworkCallback() {
            @Override
            public void onCapabilitiesChanged(Network network, NetworkCapabilities capabilities) {
                boolean wifi = capabilities.hasTransport(NetworkCapabilities.TRANSPORT_WIFI);
                runOnUiThread(() -> {
                    if (networkMonitor != this) return;
                    wifiNetwork = wifi ? network : null;
                    updateInteractiveWifi();
                });
            }

            @Override
            public void onLost(Network network) {
                runOnUiThread(() -> {
                    if (networkMonitor != this) return;
                    if (!ready) offlinePage = true;
                    if (startup != null) startup.lost(network.getNetworkHandle());
                    if (network.equals(wifiNetwork)) {
                        wifiNetwork = null;
                        updateInteractiveWifi();
                    }
                });
            }

            @Override
            public void onLinkPropertiesChanged(Network network, LinkProperties properties) {
                String path = network.getNetworkHandle() + "/" + properties.getLinkAddresses().stream()
                        .map(address -> address.getAddress().getHostAddress()).sorted()
                        .collect(java.util.stream.Collectors.joining(","));
                runOnUiThread(() -> {
                    if (networkMonitor != this) return;
                    String previous = networkPath;
                    networkPath = path;
                    if (startup != null) receiver.post(checkStartup);
                    if (startup == null && previous != null && !previous.equals(path) && current instanceof WanOffer wan
                            && wan.supportsRestart()) {
                        receiver.evaluateJavascript("window.receiverPathChanged(" + generation + ")", null);
                    }
                });
            }
        };
        try {
            connectivity.registerDefaultNetworkCallback(networkMonitor);
        } catch (RuntimeException unavailable) {
            // If Android denies the callback, startup still polls the route.
            networkMonitor = null;
        }
    }

    @Override
    protected void onResume() {
        super.onResume();
        sessionResumed = true;
        if (miniVisible && !isInPictureInPictureMode()) leaveMini(true);
        updateInteractiveWifi();
        if (current != null) {
            syncLocalControl();
            syncClipboardPreference();
            updateInputTools();
        }
    }

    @Override
    protected void onPause() {
        sessionResumed = false;
        updateInteractiveWifi();
        setClipboardSync(false);
        if (current != null) {
            syncLocalControl();
            syncClipboardPreference();
            updateInputTools();
        }
        super.onPause();
    }

    @Override
    protected void onStop() {
        // Ignore a first page completion arriving after the user left.
        startupInvitation = null;
        var monitor = networkMonitor;
        networkMonitor = null;
        networkPath = null;
        wifiNetwork = null;
        updateInteractiveWifi();
        if (monitor != null) getSystemService(ConnectivityManager.class).unregisterNetworkCallback(monitor);
        if (current != null && !files.isPicking()) {
            stop("已断开。", "离开会话页面");
        }
        super.onStop();
    }

    @Override
    protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        files.result(request, result, data);
    }

    @Override
    protected void onDestroy() {
        if (current != null) {
            stop("已断开。", "会话页面关闭");
        }
        offerWorker.shutdownNow();
        cancellations.shutdown();
        files.destroy();
        receiver.removeJavascriptInterface("RemoteFiles");
        receiver.removeJavascriptInterface("RemoteLink");
        receiver.destroy();
        super.onDestroy();
    }

    private final class LocalReceiver extends WebViewClient {
        @Override
        public void onPageStarted(WebView view, String url, Bitmap icon) {
            if (startup != null && PAGE.equals(url)) startup.pageStarted();
        }

        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            return true;
        }

        @Override
        public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
            String path = request.getUrl().getEncodedPath();
            String mimeType = path == null ? null : ASSETS.get(path);
            if (mimeType != null && (ORIGIN + path).equals(request.getUrl().toString())
                    && "GET".equals(request.getMethod())) {
                try {
                    return new WebResourceResponse(mimeType, "UTF-8", 200, "OK", SECURITY_HEADERS,
                            getAssets().open(path.substring(1)));
                } catch (IOException missingAsset) {
                    // 没有可替换的网络页面，统一返回 404。
                }
            }
            return new WebResourceResponse("text/plain", "UTF-8", 404, "Not Found", Map.of(),
                    new ByteArrayInputStream(new byte[0]));
        }

        @Override
        public void onPageFinished(WebView view, String url) {
            ready = PAGE.equals(url);
            if (ready && current == null && defaultNetwork() == 0) offlinePage = true;
            if (ready) advanceStartup(true);
            connect.setEnabled(ready && current == null);
            if (ready && current == null && startupInvitation != null) {
                String value = startupInvitation;
                startupInvitation = null;
                connect(value);
            }
        }
    }

    private final class ReceiverBridge {
        @JavascriptInterface
        public void rememberWindows(int id, String grant) {
            if (grant == null || !grant.matches("rg1-[A-Za-z0-9_-]{43}")) return;
            runOnUiThread(() -> {
                if (id != generation || !(ControllerActivity.this instanceof DirectorySessionActivity)
                        || !(current instanceof WanOffer wan) || wan.hostIdentity() == null) return;
                String host = wan.hostIdentity();
                offerWorker.execute(() -> saveWindowsAccess(host, grant));
            });
        }
        @JavascriptInterface
        public void clipboardState(int id, String epoch) {
            if (epoch == null || !(epoch.isEmpty() || epoch.matches("[a-f0-9]{16}"))) return;
            runOnUiThread(() -> {
                if (id == generation && current != null && (!recovering || epoch.isEmpty())) {
                    setClipboardEpoch(epoch);
                }
            });
        }

        @JavascriptInterface
        public void clipboardSyncFromPeer(int id, String epoch, boolean enabled) {
            runOnUiThread(() -> {
                if (id == generation && current != null && !clipboardEpoch.isEmpty() && clipboardEpoch.equals(epoch)) {
                    peerClipboardSync = enabled;
                    setClipboardSync(true);
                }
            });
        }

        @JavascriptInterface
        public void clipboardText(int id, String epoch, String text) {
            if (text == null || !validClipboard(text)) return;
            runOnUiThread(() -> {
                if (id == generation && current != null && !recovering
                        && !clipboardEpoch.isEmpty() && clipboardEpoch.equals(epoch)) {
                    receivedClipboard = text;
                    updateClipboardPreview();
                    if (clipboardSync) {
                        pendingRemoteClipboard = text;
                        applyPendingClipboard();
                    }
                }
            });
        }
        @JavascriptInterface
        public void routeOptions(int id, String options) {
            runOnUiThread(() -> {
                if (id == generation && current instanceof WanOffer) setRoutes(options);
            });
        }

        @JavascriptInterface
        public void enableRestart(int id, String secret) {
            runOnUiThread(() -> {
                if (id == generation && current instanceof WanOffer wan && wan.enableRestart(secret)) {
                    receiver.evaluateJavascript("window.armReceiverRestart(" + id + ")", null);
                }
            });
        }

        @JavascriptInterface
        public void restartCandidates(int id, int round) {
            runOnUiThread(() -> {
                if (id != generation || round <= 0 || !(current instanceof WanOffer wan) ||
                        !wan.supportsRestart()) return;
                offerWorker.execute(() -> {
                    try {
                        var ice = wan.restartCandidates();
                        restartScript(id, wan, ice == null
                                ? "window.deferReceiverRestart(" + id + "," + round + ")"
                                : "window.createReceiverRestart(" + id + "," + round + "," + ice + ")");
                    } catch (Exception failure) {
                        restartScript(id, wan, "window.deferReceiverRestart(" + id + "," + round + ",true)");
                    }
                });
            });
        }

        @JavascriptInterface
        public void sendRestart(int id, int round, String sdp) {
            if (sdp == null || sdp.length() > 48 * 1024 || round <= 0) return;
            runOnUiThread(() -> {
                if (id != generation || !(current instanceof WanOffer wan) || !wan.supportsRestart()) return;
                offerWorker.execute(() -> {
                    try {
                        String answer = wan.restart(round, sdp);
                        restartScript(id, wan, "window.acceptReceiverRestart(" + id + "," + round + ","
                                + JSONObject.quote(answer) + ")");
                    } catch (Exception failure) {
                        if (sdp.contains("\na=x-romate-standby:" + round + "\r\n")) {
                            restartScript(id, wan, "window.deferReceiverRestart(" + id + "," + round + ",true)");
                        } else {
                            report(id, "网络重新协商失败 · " + failure.getMessage());
                        }
                    }
                });
            });
        }

        private void restartScript(int id, WanOffer wan, String script) {
            runOnUiThread(() -> {
                if (id == generation && current == wan) receiver.evaluateJavascript(script, null);
            });
        }

        @JavascriptInterface
        public void sendOffer(int id, String sdp) {
            if (sdp == null || sdp.length() > 48 * 1024) {
                report(id, "协商消息超过限制");
                return;
            }
            runOnUiThread(() -> {
                if (id != generation || current == null || startup != null || submitted) {
                    return;
                }
                submitted = true;
                receiver.removeCallbacks(offerTimeout);
                SessionOffer offered = current;
                offerWorker.execute(() -> {
                    try {
                        String confirmation = offered.comparisonCode(sdp);
                        String purpose = offered.pairing() ? " · 绑定设备" : "";
                        update(id, (offered.phoneView() ? "等待手机确认 · 仅观看" : "等待主机确认" + purpose)
                                + " · 核对码 " + confirmation);
                        String answer = offered.exchange(sdp);
                        if (ControllerActivity.this instanceof DirectorySessionActivity && offered instanceof WanOffer wan) {
                            saveWindowsAccess(wan.hostIdentity(), wan.takeSavedAccess());
                        }
                        runOnUiThread(() -> {
                            if (id == generation && current != null) {
                                if (offered instanceof WanOffer wan) verifiedWindows(wan.hostIdentity());
                                receiver.evaluateJavascript("window.acceptReceiverAnswer(" + id + ","
                                        + JSONObject.quote(answer) + ")", null);
                            }
                        });
                    } catch (Exception failure) {
                        report(id, failure.getMessage());
                    }
                });
            });
        }

        @JavascriptInterface
        public void updateTraffic(int id, long bytes, long relayBytes) {
            runOnUiThread(() -> {
                if (id == generation && traffic != null) traffic.update(bytes, relayBytes);
            });
        }

        @JavascriptInterface
        public void updateVideo(int id, int frames, int width, int height, String path, String protocol,
                                int rttMillis, int decodedFps, String sample) {
            if (frames > 0 && width > 0 && width <= 3840 && height > 0 && height <= 2160) {
                String route = "relay".equals(path) ? "中继" : "direct".equals(path) ? "直连" : "";
                String transport = switch (protocol == null ? "" : protocol) {
                    case "udp" -> " UDP";
                    case "tcp" -> " TCP";
                    case "tls" -> " TLS";
                    default -> "";
                };
                String network = route.isEmpty() ? "" : " · " + route + transport
                        + (rttMillis >= 0 ? " " + rttMillis + " ms" : "");
                String pacing = decodedFps >= 0 && decodedFps <= 360 ? " · " + decodedFps + " FPS" : "";
                runOnUiThread(() -> {
                    if (id == generation && current != null && !displayWaiting) {
                        videoWidth = width;
                        videoHeight = height;
                        showDesktop();
                        if (diagnostics != null) diagnostics.sample(width, height, sample);
                        String codec = diagnostics == null ? "" : diagnostics.codec();
                        if (codec.isEmpty()) codec = "active".equals(av1State) ? "AV1" : "active".equals(hevcState) ? "H.265" : "H.264";
                        String state = watchingPhone() ? "手机共享 · 仅观看" : controlAvailable() ? "键鼠已授权" : "已连接";
                        String description = state + " · " + codec + " "
                                + width + "×" + height + " · 已解码 " + frames + " 帧" + pacing + network;
                        String quality = appliedQuality < 0 ? "" : " · " +
                                (independentSettings ? RATE_LABELS[appliedQuality + 1] : QUALITY_LABELS[appliedQuality + 1]);
                        String connection = route.isEmpty() ? "连接方式检测中" : route + transport;
                        String latency = rttMillis >= 0 ? " · " + rttMillis + " ms" : "";
                        String usage = traffic.summary();
                        String privacy = controlAvailable() && "on".equals(privacyState) ? " · 隐私屏" : "";
                        metrics.setText((watchingPhone() ? "手机共享 · 仅观看\n" : "") + codec + " " + width + "×" + height
                                + quality + pacing + "\n" + connection + latency + privacy + "\n" + usage);
                        settingsDrawer.status((watchingPhone() ? "手机共享 · 仅观看\n" : "") + connection + latency
                                + "   " + codec + " " + width + "×" + height + pacing);
                        metrics.setContentDescription(description + privacy + " · " + usage);
                        metrics.setVisibility(showMetrics && !miniVisible ? View.VISIBLE : View.GONE);
                    }
                });
            }
        }

        @JavascriptInterface
        public void updateQuality(int id, String mode, int applied, String tiers) {
            if (mode == null || mode.length() != 1 || tiers == null || !tiers.matches("3?4?")
                    || applied < 0 || applied >= QUALITY_LABELS.length - 1) return;
            String options = "a012" + (tiers.contains("4") ? "4" : "") + (tiers.contains("3") ? "3" : "");
            if (!options.contains(mode) || options.indexOf('0' + applied) < 0) return;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                qualityMode = mode.charAt(0);
                qualityOptions = options;
                appliedQuality = applied;
                setPreferredRefreshRate(applied == 3 && !recovering ? highRefreshRate : 0);
                qualityButton.setEnabled(!recovering);
                qualityButton.setVisibility(View.VISIBLE);
            });
        }

        @JavascriptInterface
        public void updateVideoSettings(int id, String rate, String fps, int appliedRate, int appliedFps, String tiers) {
            if (rate == null || fps == null || rate.length() != 1 || fps.length() != 1 || tiers == null
                    || !tiers.matches("3?4?|345") || appliedRate < 0 || appliedRate > 4 || appliedFps < 0 || appliedFps > 5) return;
            String options = "a012" + (tiers.contains("4") ? "4" : "") + (tiers.contains("3") ? "3" : "");
            String cadences = options + (tiers.contains("5") ? "5" : "");
            if (!options.contains(rate) || !cadences.contains(fps) || options.indexOf('0' + appliedRate) < 0
                    || cadences.indexOf('0' + appliedFps) < 0) return;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                independentSettings = true;
                qualityMode = rate.charAt(0);
                fpsMode = fps.charAt(0);
                fps144Available = tiers.contains("5");
                qualityOptions = options;
                appliedQuality = appliedRate;
                ControllerActivity.this.appliedFps = appliedFps;
                if (videoSettingDialog != null) {
                    videoSettingDialog.setTitle(showingFps ? "当前帧率 · " + FPS_LABELS[appliedFps + 1]
                            : "当前画质 · " + RATE_LABELS[appliedRate + 1]);
                }
                setPreferredRefreshRate(recovering ? 0 : appliedFps == 5 ? refresh144 : appliedFps == 3 ? highRefreshRate : 0);
                qualityButton.setEnabled(!recovering);
                fpsButton.setEnabled(!recovering);
                qualityButton.setVisibility(View.VISIBLE);
                fpsButton.setVisibility(View.VISIBLE);
            });
        }

        @JavascriptInterface
        public void updateAV1(int id, String state) {
            updateCodec(id, state, false);
        }

        @JavascriptInterface
        public void updateHEVC(int id, String state) {
            updateCodec(id, state, true);
        }

        private void updateCodec(int id, String state, boolean hevc) {
            if (!"ready".equals(state) && !"active".equals(state) && !"fallback".equals(state) && !"off".equals(state)) return;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                String name = hevc ? "H.265" : "AV1";
                Button option = hevc ? hevcButton : av1Button;
                if (state.equals("fallback") && !(hevc ? hevcState : av1State).equals(state)) {
                    Toast.makeText(ControllerActivity.this, name + " 不可用，已恢复 H.264", Toast.LENGTH_SHORT).show();
                }
                if (hevc) hevcState = state;
                else av1State = state;
                option.setText(name + (state.equals("fallback") ? " 不可用" : state.equals("active") ? " 已开启" : " 编码"));
                option.setEnabled(!recovering && !state.equals("fallback"));
                option.setVisibility(state.equals("off") ? View.GONE : View.VISIBLE);
            });
        }

        @JavascriptInterface
        public void updateLimit(int id, int kbps, int maximum) {
            if (maximum < 0 || maximum > 240_000 || maximum % 1000 != 0 || kbps < 0 || kbps > maximum ||
                    kbps % (kbps > 16_000 ? 1000 : 250) != 0) return;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                if (maximumKbps != maximum && limitDialog != null) limitDialog.dismiss();
                maximumKbps = maximum;
                limitKbps = kbps;
                limitButton.setText(kbps == 0 ? "码率上限" : "码率上限  " + kbps + " kbps");
                limitButton.setVisibility(maximum > 0 ? View.VISIBLE : View.GONE);
            });
        }

        @JavascriptInterface
        public void updateResolution(int id, String choice, int width, int height) {
            if (choice == null || (!choice.isEmpty() &&
                    (choice.length() != 1 || !RESOLUTION_MODES.contains(choice) ||
                    width < 2 || width > 3840 || height < 2 || height > 2160))) return;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                resolutionMode = choice;
                resolutionSize = choice.isEmpty() ? "" : width + " × " + height;
                resolutionButton.setContentDescription(choice.isEmpty() ? "分辨率" : "分辨率 · " + resolutionSize);
                resolutionButton.setEnabled(!recovering);
                resolutionButton.setVisibility(choice.isEmpty() ? View.GONE : View.VISIBLE);
            });
        }

        @JavascriptInterface
        public void updateDisplays(int id, String active, String catalog) {
            if (active == null || catalog == null || catalog.length() > 600) return;
            String[] rows = catalog.split("/");
            if (rows.length == 0 || rows.length > 16) return;
            String[] names = new String[rows.length];
            String[] labels = new String[rows.length];
            int selected = -1;
            for (int i = 0; i < rows.length; i++) {
                if (!rows[i].matches("DISPLAY[0-9]{1,4},[0-9]{1,5},[0-9]{1,5},(?:true|false)")) return;
                String[] fields = rows[i].split(",");
                names[i] = fields[0];
                labels[i] = "显示器 " + fields[0].substring("DISPLAY".length()) + " · "
                        + fields[1] + " × " + fields[2] + ("true".equals(fields[3]) ? "（主屏）" : "");
                if (active.equals(names[i])) selected = i;
            }
            if (selected < 0) return;
            int index = selected;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                displayNames = names;
                displayLabels = labels;
                activeDisplay = index;
                displayWaiting = false;
                if (desktopShown) updateInputTools();
                displayButton.setContentDescription("显示器，当前" + labels[index]);
                displayButton.setVisibility(names.length > 1 ? View.VISIBLE : View.GONE);
                displayButton.setEnabled(!recovering);
            });
        }

        @JavascriptInterface
        public void switchingDisplay(int id, String reason) {
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                displayWaiting = true;
                displayButton.setEnabled(false);
                if (desktopShown) updateInputTools();
                connectionStatus(switch (reason) {
                    case "recover" -> "正在恢复画面…";
                    case "resize" -> "正在调整分辨率…";
                    default -> "正在切换显示器…";
                });
            });
        }

        @JavascriptInterface
        public void privacyState(int id, String value) {
            if (value == null || !value.matches("off|on|pending|local|unavailable|unknown")) return;
            runOnUiThread(() -> {
                if (id != generation || current == null) return;
                String previous = privacyState;
                privacyState = value;
                updatePrivacyButton();
                if (previous.equals(value)) return;
                String notice = switch (value) {
                    case "on" -> "隐私屏已开启，电脑上保留退出和断开入口";
                    case "local" -> "电脑已退出隐私屏，本次连接不能再次开启";
                    case "unavailable" -> previous.isEmpty() ? "" : "隐私屏不可用，电脑屏幕未遮挡";
                    case "unknown" -> "未确认隐私屏状态，请勿显示敏感内容";
                    case "off" -> previous.isEmpty() ? "" : "隐私屏已关闭";
                    default -> "";
                };
                if (!notice.isEmpty()) Toast.makeText(ControllerActivity.this, notice, Toast.LENGTH_SHORT).show();
            });
        }

        @JavascriptInterface
        public void keyboardRequested(int id) {
            runOnUiThread(() -> {
                if (id == generation && current != null && controlGranted && !displayWaiting) inputTool("keyboard-open");
            });
        }

        @JavascriptInterface
        public void report(int id, String message) {
            runOnUiThread(() -> {
                if (id != generation || current == null) {
                    return;
                }
                if (watchingPhone() && message != null && ("audio-enabled".equals(message) ||
                        message.startsWith("control") || "shortcuts".equals(message))) return;
                if ("audio-ready".equals(message)) {
                    audioButton.setVisibility(View.VISIBLE);
                    audioButton.setEnabled(true);
                    audioButton.setText(playAudio ? "关闭声音" : "开启声音");
                    refreshMiniActions();
                } else if ("audio-revoked".equals(message) && watchingPhone()) {
                    playAudio = false;
                    audioButton.setEnabled(false);
                    audioButton.setVisibility(View.GONE);
                    refreshMiniActions();
                    Toast.makeText(ControllerActivity.this, "对方已停止共享应用声音", Toast.LENGTH_SHORT).show();
                } else if ("audio-enabled".equals(message)) {
                    playAudio = true;
                    audioButton.setText("关闭声音");
                    refreshMiniActions();
                } else if ("audio-playback".equals(message)) {
                    if (playAudio) Log.i("RemoteAudio", "Decoded system audio playing");
                } else if ("audio-stopped".equals(message)) {
                    if (!playAudio) Log.i("RemoteAudio", watchingPhone() ? "Phone playback stopped" : "Windows system audio stopped");
                } else if ("audio-failed".equals(message)) {
                    playAudio = false;
                    audioButton.setText("重试声音");
                    refreshMiniActions();
                } else if ("shortcuts".equals(message)) {
                    shortcutsSupported = true;
                    if (desktopShown) updateInputTools();
                } else if ("control".equals(message)) {
                    controlGranted = true;
                    applyMouseMapping();
                    if (desktopShown) updateInputTools();
                } else if ("connected".equals(message)) {
                    if (recovering) {
                        recovering = false;
                        if (diagnostics != null) diagnostics.event(changingRoute ? "新线路画面就绪" : "视频恢复");
                        changingRoute = false;
                        Log.i("RemoteRecovery", "Video resumed");
                    }
                    qualityButton.setEnabled(true);
                    fpsButton.setEnabled(true);
                    resolutionButton.setEnabled(true);
                    av1Button.setEnabled(!av1State.equals("fallback"));
                    hevcButton.setEnabled(!hevcState.equals("fallback"));
                    displayButton.setEnabled(!displayWaiting);
                    if (independentSettings && appliedFps == 5) setPreferredRefreshRate(refresh144);
                    else if ((independentSettings ? appliedFps : appliedQuality) == 3) setPreferredRefreshRate(highRefreshRate);
                    if (desktopShown) updateInputTools();
                    else progress.update(watchingPhone() ? "正在接收手机画面…" : "正在接收桌面画面…");
                } else if ("recovering".equals(message) || "route-changing".equals(message)) {
                    recovering = true;
                    changingRoute = "route-changing".equals(message);
                    settingsDrawer.status(changingRoute ? "正在切换线路…" : "网络暂时中断，正在恢复…");
                    privacyState = "";
                    if (diagnostics != null) diagnostics.event(changingRoute ? "正在切换线路，暂停输入" : "网络中断，开始恢复");
                    qualityButton.setEnabled(false);
                    fpsButton.setEnabled(false);
                    resolutionButton.setEnabled(false);
                    av1Button.setEnabled(false);
                    hevcButton.setEnabled(false);
                    displayButton.setEnabled(false);
                    if (!changingRoute) setPreferredRefreshRate(0);
                    setClipboardEpoch("");
                    controlGranted = false;
                    if (desktopShown) updateInputTools();
                    mode.setText(changingRoute ? "切换线路" : "正在恢复");
                    connectionStatus(changingRoute ? "正在切换线路，键鼠暂时停用…" : "网络暂时中断，正在等待恢复…");
                } else if ("control-paused".equals(message)) {
                    controlGranted = false;
                    privacyState = "";
                    if (desktopShown) updateInputTools();
                    if (!recovering) mode.setText("仅观看");
                } else if ("route-unavailable".equals(message)) {
                    if (diagnostics != null) diagnostics.event("该线路暂不可用");
                    Toast.makeText(ControllerActivity.this, "该线路暂不可用，请稍后重试。", Toast.LENGTH_SHORT).show();
                } else if ("restart-pending".equals(message)) {
                    if (diagnostics != null) diagnostics.event("开始 ICE 重新协商");
                    Log.i("RemoteRecovery", "ICE restart started");
                    connectionStatus("正在重新协商网络路径…");
                } else if ("restart-relay".equals(message)) {
                    if (diagnostics != null) diagnostics.event("尝试通过中继恢复");
                    connectionStatus("正在尝试通过中继恢复…");
                } else if ("restart-accepted".equals(message)) {
                    Log.i("RemoteRecovery", "ICE restart answer applied");
                } else if ("recovery-expired".equals(message)) {
                    stop("网络恢复超时，会话已结束。", "网络恢复超时");
                } else if ("video-incompatible".equals(message)) {
                    stop("此设备的 WebView 无法设置视频接收参数。请更新 Android 系统 WebView 或 Chrome 后重试。",
                            "本地视频接收参数不兼容，H.264 和系统默认配置均未通过");
                } else if ("ended".equals(message)) {
                    stop("主机会话已结束。", "主机结束会话");
                } else {
                    stop("连接失败 · " + (message == null ? "协商错误" : message), "连接失败");
                }
            });
        }
    }

    private void update(int id, String message) {
        runOnUiThread(() -> {
            if (id == generation && current != null) {
                connectionStatus(message);
            }
        });
    }

    private void connectionStatus(String message) {
        if (desktopShown) {
            metrics.setContentDescription(message);
            metrics.setText(message);
            metrics.setVisibility(View.VISIBLE);
        } else {
            progress.update(message);
        }
    }
}
