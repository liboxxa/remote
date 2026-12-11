package org.romate.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.text.DateFormat;
import java.util.Date;
import java.util.Locale;

final class SessionTraffic {
    private static final String HISTORY = "history";
    private static final int HISTORY_LIMIT = 100;
    private static final long MAX_BYTES = 9_007_199_254_740_991L;
    private final long started = System.currentTimeMillis();
    private long bytes;
    private long relay;

    void update(long nextBytes, long nextRelay) {
        if (valid(nextBytes, nextRelay) && nextBytes >= bytes && nextRelay >= relay) {
            bytes = nextBytes;
            relay = nextRelay;
        }
    }

    String summary() {
        return bytes == 0 ? "本次 — · 服务器 —" : line(bytes, relay);
    }

    void finish(Context context) {
        if (bytes == 0) return;
        SharedPreferences preferences = store(context);
        JSONArray previous = records(preferences);
        JSONArray next = new JSONArray();
        try {
            next.put(new JSONObject().put("started", started).put("bytes", bytes).put("relay", relay));
        } catch (JSONException invalid) {
            return;
        }
        for (int i = 0; i < Math.min(previous.length(), HISTORY_LIMIT - 1); i++) {
            JSONObject record = previous.optJSONObject(i);
            if (record != null) next.put(record);
        }
        preferences.edit().putString(HISTORY, next.toString()).apply();
    }

    static void show(Activity activity) {
        JSONArray history = records(store(activity));
        var message = new StringBuilder();
        for (int i = 0; i < Math.min(history.length(), HISTORY_LIMIT); i++) {
            JSONObject record = history.optJSONObject(i);
            if (record == null) continue;
            long started = record.optLong("started", -1);
            long bytes = record.optLong("bytes", -1);
            long relay = record.optLong("relay", -1);
            if (started <= 0 || !valid(bytes, relay)) continue;
            if (message.length() > 0) message.append("\n\n");
            message.append(DateFormat.getDateTimeInstance().format(new Date(started))).append('\n')
                    .append(line(bytes, relay));
        }
        new AlertDialog.Builder(activity).setTitle("流量记录")
                .setMessage(message.length() == 0 ? "暂无会话流量记录。" :
                        "本次为 WebRTC 收发量。服务器流量为中继收发估算。\n\n" + message)
                .setNegativeButton("关闭", null).show();
    }

    private static boolean valid(long bytes, long relay) {
        return bytes > 0 && bytes <= MAX_BYTES && relay >= 0 && relay <= MAX_BYTES && relay <= 4 * bytes;
    }

    private static String line(long bytes, long relay) {
        return "本次 " + size(bytes) + " · 服务器≈" + size(relay);
    }

    private static String size(long bytes) {
        if (bytes < 1000) return bytes + " B";
        if (bytes < 1_000_000) return String.format(Locale.ROOT, "%.1f KB", bytes / 1_000d);
        if (bytes < 1_000_000_000) return String.format(Locale.ROOT, "%.1f MB", bytes / 1_000_000d);
        return String.format(Locale.ROOT, "%.2f GB", bytes / 1_000_000_000d);
    }

    private static SharedPreferences store(Context context) {
        return context.getSharedPreferences("session-traffic-v1", Context.MODE_PRIVATE);
    }

    private static JSONArray records(SharedPreferences preferences) {
        try {
            String json = preferences.getString(HISTORY, "[]");
            if (json != null && json.length() <= 32_768) return new JSONArray(json);
        } catch (JSONException | ClassCastException invalid) {
            // 历史记录损坏时可正常建立新会话。
        }
        return new JSONArray();
    }
}
