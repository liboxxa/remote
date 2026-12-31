package org.remote.probe;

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
    private static final String[] RATES = {"流畅", "均衡", "清晰", "超清", "高清"};

    private final Activity activity;
    private final ArrayDeque<String> events = new ArrayDeque<>();
    private final long start = SystemClock.elapsedRealtime();
    private final String date = DateFormat.getDateTimeInstance().format(new Date());
    private String latestSample = "正在等待视频统计…";
    private String codec = "";
    private int guards, minBudget;
    private String guardedQuality = "";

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
        if (data == null || data.length() > 2048) return;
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
        switch (values.optString("videoPolicy")) {
            case "h264" -> text.append("\n视频协商  H.264 兼容模式");
            case "native" -> text.append("\n视频协商  WebView 默认参数");
        }
        describeProbe(text, values.optJSONObject("probe"));
        int selected = values.optInt("rateRequest", -1), applied = values.optInt("rateApplied", -1);
        int guard = switch (values.optInt("rescue")) { case 1 -> 1; case 2 -> 2; default -> 0; };
        if (values.optBoolean("constrained")) guard |= 4;
        guards |= guard;
        if (selected >= 0 && selected < RATES.length && applied >= 0 && applied < RATES.length && selected != applied) {
            text.append("\n所选 ").append(RATES[selected]).append("，当前 ").append(RATES[applied]);
            if (guard != 0) guardedQuality = "\n保护期间曾选用" + RATES[selected] + "，实际为" + RATES[applied];
        }
        int target = values.optInt("fpsRequest"), cadence = values.optInt("fpsApplied");
        if (target > 0 && target <= 144 && cadence > 0 && cadence <= 144 && target != cadence)
            text.append("\n帧率设置 ").append(target).append("，编码档位 ").append(cadence).append(" FPS");
        if (values.optInt("rescue") == 1) text.append("\n停帧保护中，稳定后逐步恢复");
        if (values.optInt("rescue") == 2) text.append("\n解码保护中，暂降帧率");
        if (values.optBoolean("constrained")) text.append("\n弱网保护中，主机临时降档，已保留你的设置");
        int budget = values.optInt("budgetKbps");
        if (budget > 0 && budget < 80000) {
            metric(text, values, "budgetKbps", "主机网络预算", " kbps", 80000, 0);
            if (minBudget == 0 || budget < minBudget) minBudget = budget;
        }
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

    private static void describeProbe(StringBuilder text, JSONObject probe) {
        if (probe == null) return;
        String state = probe.optString("state");
        String label = switch (state) {
            case "pinned" -> "已指定中继";
            case "unavailable" -> "并行切路未就绪";
            case "deferred" -> "等待网络或操作稳定";
            case "waiting" -> "等待直连检测";
            case "checking" -> "正在检测直连";
            case "timeout" -> "直连建连超时";
            case "failed" -> "直连未建立";
            case "slower" -> "直连延迟不占优";
            case "preview" -> "画面或回声未确认";
            case "unverified" -> "未完成直连验证";
            case "declined" -> "对端未准备好";
            case "busy" -> "未在时限内完成交接";
            case "restored" -> "已从中继转为直连";
            default -> "";
        };
        if (label.isEmpty()) return;
        text.append('\n').append(label);
        if (state.equals("restored") || state.equals("pinned")) return;
        int tries = probe.optInt("tries"), mapped = probe.optInt("mapped", -1);
        if (tries > 0 && tries <= 4) text.append(" · 已试 ").append(tries).append(" 次");
        String[] mapping = {"双方均未见", "仅本端", "仅对端", "双方均有"};
        if (mapped >= 0 && mapped < mapping.length) text.append("\n初始 STUN 映射  ").append(mapping[mapped]);
        if (probe.optBoolean("succeeded")) text.append(" · 有直连候选对通过检查");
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
        ControllerActivity.writePrivateClipboard(activity, "Remote 连接诊断", report);
        Toast.makeText(activity, "已复制连接报告", Toast.LENGTH_SHORT).show();
    }

    private long elapsed() {
        return (SystemClock.elapsedRealtime() - start) / 1000;
    }

    private String report() {
        String history = guards == 0 ? "" : "\n曾触发保护" + ((guards & 1) != 0 ? " · 停帧" : "") +
                ((guards & 2) != 0 ? " · 解码" : "") + ((guards & 4) != 0 ? " · 弱网" : "") + guardedQuality;
        if (minBudget > 0) history += "\n采样最低网络预算  " + minBudget + " kbps";
        return "开始时间  " + date + "\n会话时长  " + elapsed() + " 秒\n\n" + latestSample +
                history + "\n\n连接事件\n" + String.join("\n", events);
    }

    private void refresh() {
        if (dialog != null) dialog.setMessage(report());
    }
}
