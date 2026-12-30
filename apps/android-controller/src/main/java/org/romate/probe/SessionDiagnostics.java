package org.romate.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;
import android.os.SystemClock;
import android.widget.Toast;

import org.json.JSONException;
import org.json.JSONObject;

import java.text.DateFormat;
import java.util.ArrayDeque;
import java.util.Date;
import java.util.Locale;

final class SessionDiagnostics {
    private static final String STORE = "session-diagnostics-v1";
    private static final String LATEST = "latest";
    private static final int EVENT_LIMIT = 12;
    private static final int REPORT_LIMIT = 4096;

    private final Activity activity;
    private final ArrayDeque<String> events = new ArrayDeque<>();
    private final long start = SystemClock.elapsedRealtime();
    private final String date = DateFormat.getDateTimeInstance().format(new Date());
    private String latestSample = "正在等待视频统计…";
    private String codec = "";

    String codec() { return codec; }
    private String lastRoute = "";
    private AlertDialog dialog;

    SessionDiagnostics(Activity activity) {
        this.activity = activity;
        event("开始连接");
    }

    void event(String label) {
        if (events.size() == EVENT_LIMIT) events.removeFirst();
        events.addLast("+" + elapsed() + " 秒  " + label);
        refresh();
    }

    void sample(int width, int height, String data) {
        if (data == null || data.length() > 1024) return;
        final JSONObject values;
        try {
            values = new JSONObject(data);
        } catch (JSONException invalid) {
            return;
        }
        String path = switch (values.optString("path")) {
            case "direct" -> "直连";
            case "relay" -> "中继";
            default -> "未知";
        };
        String protocol = switch (values.optString("protocol")) {
            case "udp" -> " UDP";
            case "tcp" -> " TCP";
            case "tls" -> " TLS";
            default -> "";
        };
        int family = values.optInt("family");
        codec = switch (values.optString("codec")) {
            case "H.264" -> "H.264";
            case "AV1" -> "AV1";
            case "H.265" -> "H.265";
            default -> "";
        };
        String route = path + protocol + (family == 4 || family == 6 ? " / IPv" + family : "");
        var text = new StringBuilder().append("连接路径  ").append(route)
                .append("\n画面  ").append(width).append('×').append(height);
        if (!codec.isEmpty()) text.append("  ").append(codec);
        metric(text, values, "decodedFps", "解码帧率", " FPS", 360, 1);
        metric(text, values, "renderedFps", "渲染帧率", " FPS", 360, 1);
        metric(text, values, "rttMs", "网络往返时间", " ms", 600_000, 0);
        metric(text, values, "firstFrameMs", "应答至首帧回调", " ms", 60_000, 0);
        int clicks = values.optInt("clickAcks");
        int median = values.optInt("clickP50", -1), high = values.optInt("clickP95", -1);
        if (clicks > 0 && clicks <= 128 && median >= 0 && high >= median && high <= 10000) {
            text.append("\n点击至光标回报（近 30 秒，").append(clicks).append(" 次）")
                    .append("\nP50 / P95  ").append(median).append(" / ").append(high).append(" ms，不含画面");
        }
        int attempts = values.optInt("pictureAttempts"), pictures = values.optInt("pictureAcks", -1);
        int p50 = values.optInt("pictureP50", -1), p95 = values.optInt("pictureP95", -1), p99 = values.optInt("pictureP99", -1);
        int exact = values.optInt("pictureExact", -1);
        if (attempts > 0 && attempts <= 128 && pictures >= 0 && pictures <= attempts && exact >= 0 && exact <= pictures) {
            text.append("\n点击发送至后续画面（近 30 秒）\n匹配帧回调  ").append(pictures).append(" / ").append(attempts);
            if (pictures > 0) text.append("，其中首帧 ").append(exact);
            if (pictures > 0 && p50 >= 0 && p95 >= p50 && p99 >= p95 && p99 <= 3000)
                text.append("\nP50 / P95 / P99  ").append(p50).append(" / ").append(p95).append(" / ").append(p99).append(" ms");
        }
        metric(text, values, "recentMinRttMs", "近 30 秒最低往返时间", " ms", 600_000, 0);
        metric(text, values, "jitterMs", "视频网络抖动", " ms", 600_000, 1);
        metric(text, values, "lossPercent", "最近采样视频丢包", "%", 100, 1);
        metric(text, values, "nacksPerSecond", "视频重传请求", " 次/秒", 100_000, 1);
        metric(text, values, "videoKbps", "视频接收码率", " kbps", 1_000_000, 0);
        metric(text, values, "audioKbps", "音频接收码率", " kbps", 1_000_000, 0);
        metric(text, values, "decodeMs", "每帧平均解码耗时", " ms", 600_000, 1);
        metric(text, values, "bufferMs", "每帧平均抖动缓冲耗时", " ms", 600_000, 1);
        metric(text, values, "framesDropped", "视频丢帧", " 帧", Integer.MAX_VALUE, 0);
        metric(text, values, "freezeCount", "视频卡顿", " 次", Integer.MAX_VALUE, 0);
        metric(text, values, "freezeSeconds", "视频累计卡顿", " 秒", Integer.MAX_VALUE, 1);
        metric(text, values, "transportBytes", "WebRTC 累计接收", " 字节", 9_007_199_254_740_991d, 0);
        latestSample = text.toString();
        if (!"未知".equals(route) && !lastRoute.equals(route)) {
            lastRoute = route;
            event("路径 · " + route);
        } else {
            refresh();
        }
    }

    void show() {
        if (dialog != null) return;
        dialog = new AlertDialog.Builder(activity).setTitle("连接诊断").setMessage(report())
                .setNegativeButton("关闭", null)
                .setPositiveButton("复制报告", (ignored, action) -> copy(activity, report())).create();
        dialog.setOnDismissListener(ignored -> dialog = null);
        dialog.show();
    }

    void finish(String label) {
        event(label);
        store(activity).edit().putString(LATEST, report()).apply();
        if (dialog != null) dialog.dismiss();
    }

    static void showLatest(Activity activity) {
        var store = store(activity);
        String report = store.getString(LATEST, "");
        var dialog = new AlertDialog.Builder(activity).setTitle("上次连接诊断").setNegativeButton("关闭", null);
        if (report.isEmpty() || report.length() > REPORT_LIMIT) {
            dialog.setMessage("暂无连接报告。");
        } else {
            dialog.setMessage(report).setPositiveButton("复制报告", (ignored, action) -> copy(activity, report))
                    .setNeutralButton("清除记录", (ignored, action) -> store.edit().remove(LATEST).apply());
        }
        dialog.show();
    }

    private static void metric(StringBuilder text, JSONObject values, String field, String label,
                               String unit, double limit, int decimals) {
        double value = values.optDouble(field);
        if (Double.isFinite(value) && value >= 0 && value <= limit) {
            text.append('\n').append(label).append("  ")
                    .append(String.format(Locale.ROOT, decimals == 0 ? "%.0f" : "%.1f", value)).append(unit);
        }
    }

    private static SharedPreferences store(Context context) {
        return context.getSharedPreferences(STORE, Context.MODE_PRIVATE);
    }

    private static void copy(Activity activity, String report) {
        ControllerActivity.writePrivateClipboard(activity, "Romate 连接诊断", report);
        Toast.makeText(activity, "已复制连接报告", Toast.LENGTH_SHORT).show();
    }

    private long elapsed() {
        return (SystemClock.elapsedRealtime() - start) / 1000;
    }

    private String report() {
        return "开始时间  " + date + "\n会话时长  " + elapsed() + " 秒\n\n" + latestSample +
                "\n\n连接事件\n" + String.join("\n", events);
    }

    private void refresh() {
        if (dialog != null) dialog.setMessage(report());
    }
}
