package org.romate.probe;

import android.app.Activity;
import android.content.Intent;
import android.os.Bundle;
import android.text.InputFilter;
import android.text.InputType;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.webkit.JavascriptInterface;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.TextView;

import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;

public final class ControllerActivity extends Activity {
    private static final String ORIGIN = "https://romate.invalid";
    private static final String PAGE = ORIGIN + "/receiver.html";
    private static final Map<String, String> ASSETS = Map.of(
            "/receiver.html", "text/html",
            "/receiver.js", "text/javascript",
            "/receiver.css", "text/css");
    private static final Map<String, String> SECURITY_HEADERS = Map.of(
            "Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "
                    + "frame-ancestors 'none'; base-uri 'none'; form-action 'none'",
            "X-Content-Type-Options", "nosniff");
    private final ExecutorService offerWorker = Executors.newSingleThreadExecutor();
    private final ExecutorService cancellations = Executors.newSingleThreadExecutor();
    private EditText invitation;
    private TextView status;
    private Button connect;
    private Button disconnect;
    private WebView receiver;
    private LanOffer current;
    private int generation;
    private boolean submitted;
    private boolean ready;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        var layout = new LinearLayout(this);
        layout.setOrientation(LinearLayout.VERTICAL);
        layout.setOnApplyWindowInsetsListener((view, insets) -> {
            var bars = insets.getInsets(WindowInsets.Type.systemBars());
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            return insets;
        });
        invitation = new EditText(this);
        invitation.setHint("粘贴 Windows 主机的完整邀请");
        invitation.setSingleLine();
        invitation.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
        invitation.setFilters(new InputFilter[] { new InputFilter.LengthFilter(220) });
        invitation.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        invitation.setSaveEnabled(false);
        status = new TextView(this);
        status.setText("先在 Windows 启动 Romate 局域网主机。");
        connect = new Button(this);
        connect.setText("连接");
        connect.setEnabled(false);
        connect.setOnClickListener(view -> connect());
        disconnect = new Button(this);
        disconnect.setText("断开");
        disconnect.setEnabled(false);
        disconnect.setOnClickListener(view -> stop("已断开。"));
        var probe = new Button(this);
        probe.setText("本地解码测试");
        probe.setOnClickListener(view -> startActivity(new Intent(this, ProbeActivity.class)));
        var buttons = new LinearLayout(this);
        buttons.addView(connect);
        buttons.addView(disconnect);
        buttons.addView(probe);

        receiver = new WebView(this);
        receiver.getSettings().setJavaScriptEnabled(true);
        receiver.getSettings().setAllowFileAccess(false);
        receiver.getSettings().setAllowContentAccess(false);
        receiver.getSettings().setMediaPlaybackRequiresUserGesture(false);
        receiver.setWebViewClient(new LocalReceiver());
        receiver.addJavascriptInterface(new ReceiverBridge(), "RomateLink");

        layout.addView(invitation);
        layout.addView(buttons);
        layout.addView(status);
        layout.addView(receiver, new LinearLayout.LayoutParams(-1, 0, 1));
        setContentView(layout);
        receiver.loadUrl(PAGE);
    }

    private void connect() {
        try {
            current = new LanOffer(invitation.getText().toString());
        } catch (IllegalArgumentException invalid) {
            status.setText(invalid.getMessage());
            return;
        }
        invitation.setText("");
        submitted = false;
        connect.setEnabled(false);
        disconnect.setEnabled(true);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        status.setText("正在准备局域网连接…");
        int id = ++generation;
        receiver.evaluateJavascript("window.connectReceiver(" + id + ")", null);
    }

    private void stop(String reason) {
        ++generation;
        if (current != null) {
            LanOffer stopped = current;
            stopped.cancel(cancellations);
            current = null;
        }
        receiver.evaluateJavascript("window.stopReceiver()", null);
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
        connect.setEnabled(ready);
        disconnect.setEnabled(false);
        status.setText(reason);
    }

    @Override
    protected void onPause() {
        if (current != null) {
            stop("已断开。");
        }
        super.onPause();
    }

    @Override
    protected void onDestroy() {
        if (current != null) {
            stop("已断开。");
        }
        offerWorker.shutdownNow();
        cancellations.shutdown();
        receiver.removeJavascriptInterface("RomateLink");
        receiver.destroy();
        super.onDestroy();
    }

    private final class LocalReceiver extends WebViewClient {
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
            connect.setEnabled(ready && current == null);
        }
    }

    private final class ReceiverBridge {
        @JavascriptInterface
        public void sendOffer(int id, String sdp) {
            if (sdp == null || sdp.length() > 48 * 1024) {
                report(id, "协商消息超过限制");
                return;
            }
            runOnUiThread(() -> {
                if (id != generation || current == null || submitted) {
                    return;
                }
                submitted = true;
                LanOffer offered = current;
                offerWorker.execute(() -> {
                    try {
                        String confirmation = LanOffer.confirmation(sdp);
                        update(id, "等待主机确认 · 核对码 " + confirmation);
                        String answer = offered.exchange(sdp);
                        runOnUiThread(() -> {
                            if (id == generation && current != null) {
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
        public void updateVideo(int id, int frames, int width, int height) {
            if (frames > 0 && width > 0 && width <= 1280 && height > 0 && height <= 720) {
                update(id, "已连接 · H.264 " + width + "×" + height + " · 已解码 " + frames + " 帧");
            }
        }

        @JavascriptInterface
        public void report(int id, String message) {
            runOnUiThread(() -> {
                if (id != generation || current == null) {
                    return;
                }
                if ("connected".equals(message)) {
                    status.setText("已连接 · 观看 Windows 桌面");
                } else {
                    stop("ended".equals(message) ? "主机会话已结束。"
                            : "连接失败 · " + (message == null ? "协商错误" : message));
                }
            });
        }
    }

    private void update(int id, String message) {
        runOnUiThread(() -> {
            if (id == generation && current != null) {
                status.setText(message);
            }
        });
    }
}
