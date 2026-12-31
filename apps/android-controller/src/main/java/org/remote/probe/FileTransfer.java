package org.remote.probe;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.provider.DocumentsContract;
import android.provider.OpenableColumns;
import android.util.Base64;
import android.webkit.JavascriptInterface;
import android.webkit.WebView;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONObject;

import java.io.File;
import java.io.DataInputStream;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayDeque;
import java.util.HashMap;
import java.util.Map;
import java.util.UUID;
import java.util.concurrent.Executors;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.atomic.AtomicBoolean;

final class FileTransfer {
    private static final int OPEN = 471;
    private static final int SAVE = 472;
    private static final int COMPATIBLE_LIMIT = 128 * 1024 * 1024;
    private static final int MAX_FILES = 32;
    private static final long RESERVE = 32L * 1024 * 1024;
    private static final int BLOCK = 16000;
    private static final AtomicBoolean CLEANED = new AtomicBoolean();

    private final Activity owner;
    private final WebView receiver;
    private final SessionAppearance appearance;
    private final Runnable pickerExpired;
    private final File cache;
    private final Handler ui = new Handler(Looper.getMainLooper());
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private final Map<String, CacheFile> files = new HashMap<>();
    private final Button button;
    private volatile int session = -1;
    private String epoch = "";
    private String transferId = "";
    private String name = "";
    private String status = "";
    private String phase = "";
    private int picker;
    private int pickerSequence;
    private AtomicBoolean pending;
    private AlertDialog dialog;
    private TextView statusView;
    private Button primary;
    private Button cancel;
    private ProgressBar progress;
    private int size;
    private int offset;
    private int limit = COMPATIBLE_LIMIT;
    private ArrayDeque<Uri> batch;
    private int batchSize;

    FileTransfer(Activity owner, WebView receiver, SessionAppearance appearance, Runnable pickerExpired) {
        this.owner = owner;
        this.receiver = receiver;
        this.appearance = appearance;
        this.pickerExpired = pickerExpired;
        cache = new File(owner.getCacheDir(), "remote-files");
        if (CLEANED.compareAndSet(false, true)) {
            File[] stale = cache.listFiles((folder, file) -> file.startsWith("transfer-") && file.endsWith(".part"));
            if (stale != null) for (File file : stale) file.delete();
        }
        button = appearance.button("文件", false, false);
        button.setVisibility(android.view.View.GONE);
        button.setOnClickListener(view -> show());
    }

    Button button() { return button; }
    boolean isPicking() { return picker != 0; }
    boolean busy() { return isPicking() || pending != null || batch != null || !transferId.isEmpty(); }

    void start(int generation) {
        stop();
        session = generation;
    }

    void stop() {
        session = -1;
        clear();
    }

    void destroy() {
        stop();
        worker.shutdownNow();
    }

    private void clear() {
        epoch = "";
        batch = null;
        limit = COMPATIBLE_LIMIT;
        phase = transferId = name = status = "";
        size = offset = 0;
        synchronized (this) {
            for (CacheFile file : files.values()) file.remove();
            files.clear();
        }
        if (pending != null) pending.set(true);
        pending = null;
        int request = picker;
        picker = 0;
        if (request != 0) owner.finishActivity(request);
        if (dialog != null) dialog.dismiss();
        button.setVisibility(android.view.View.GONE);
    }

    private void show() {
        if (dialog != null || epoch.isEmpty()) return;
        var panel = new LinearLayout(owner);
        panel.setOrientation(LinearLayout.VERTICAL);
        panel.setPadding(appearance.dp(20), appearance.dp(10), appearance.dp(20), appearance.dp(8));
        statusView = appearance.label("", 14, SessionAppearance.INK, false);
        panel.addView(statusView);
        progress = new ProgressBar(owner, null, android.R.attr.progressBarStyleHorizontal);
        progress.setMax(100);
        panel.addView(progress, new LinearLayout.LayoutParams(-1, appearance.dp(22)));
        primary = appearance.button("发送文件", true, false);
        primary.setOnClickListener(view -> action());
        addButton(panel, primary);
        cancel = appearance.button("取消传输", false, true);
        cancel.setOnClickListener(view -> {
            batch = null;
            if (!transferId.isEmpty()) {
                invoke("cancel", transferId, null, null);
            } else {
                if (pending != null) pending.set(true);
                pending = null;
                status = "已取消传输。";
                render();
            }
        });
        addButton(panel, cancel);
        dialog = new AlertDialog.Builder(owner).setTitle("文件传输").setView(panel)
                .setNegativeButton("关闭", null).create();
        dialog.setOnDismissListener(ignored -> {
            dialog = null;
            statusView = null;
            primary = cancel = null;
            progress = null;
        });
        dialog.show();
        dialog.getWindow().setBackgroundDrawable(appearance.glass());
        render();
    }

    private void addButton(LinearLayout panel, Button action) {
        var params = new LinearLayout.LayoutParams(-1, appearance.dp(48));
        params.topMargin = appearance.dp(8);
        panel.addView(action, params);
    }

    private void render() {
        boolean request = phase.equals("request");
        boolean received = phase.equals("received");
        boolean active = !transferId.isEmpty() || batch != null;
        button.setText(request ? "接收文件" : received ? "保存文件" : "文件");
        if (dialog == null) return;
        String prefix = batch != null && batchSize > 1 ? (batchSize - batch.size()) + "/" + batchSize + "  " : "";
        statusView.setText(status.isEmpty() ? "最多选择 32 个文件，单个" + limitText() + "，接收方逐个确认。" : prefix + status);
        primary.setText(request ? "接收文件" : received ? "保存到本机" : "发送文件");
        primary.setVisibility(!active || request || received ? android.view.View.VISIBLE : android.view.View.GONE);
        primary.setEnabled(pending == null && !isPicking());
        cancel.setVisibility(active ? android.view.View.VISIBLE : android.view.View.GONE);
        cancel.setEnabled((pending == null || batch != null) && !isPicking());
        cancel.setText(request ? "拒绝" : received ? "丢弃" : batch != null && !batch.isEmpty() ? "取消整批" : "取消传输");
        progress.setVisibility(phase.equals("progress") ? android.view.View.VISIBLE : android.view.View.GONE);
        progress.setProgress(size == 0 ? 100 : Math.round(100f * offset / size));
    }

    private void action() {
        if (epoch.isEmpty() || pending != null || isPicking()) return;
        if (phase.equals("request")) {
            if (owner.getCacheDir().getUsableSpace() < size + RESERVE) {
                notice("手机可用空间不足，无法接收此文件。");
                return;
            }
            invoke("accept", transferId, null, null);
        } else if (phase.equals("received")) {
            choose(SAVE);
        } else if (transferId.isEmpty() && batch == null) {
            choose(OPEN);
        }
    }

    private void choose(int request) {
        var intent = new Intent(request == OPEN ? Intent.ACTION_OPEN_DOCUMENT : Intent.ACTION_CREATE_DOCUMENT)
                .addCategory(Intent.CATEGORY_OPENABLE).setType(request == OPEN ? "*/*" : "application/octet-stream");
        if (request == SAVE) intent.putExtra(Intent.EXTRA_TITLE, name);
        else intent.putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true);
        var activity = owner.getPackageManager().resolveActivity(intent,
                PackageManager.MATCH_SYSTEM_ONLY | PackageManager.MATCH_DEFAULT_ONLY);
        if (activity == null) {
            notice("系统文件选择器不可用。");
            return;
        }
        intent.setClassName(activity.activityInfo.packageName, activity.activityInfo.name);
        picker = request;
        int sequence = ++pickerSequence;
        render();
        int generation = session;
        ui.postDelayed(() -> {
            if (picker == request && pickerSequence == sequence && session == generation) pickerExpired.run();
        }, 90000);
        receiver.evaluateJavascript("window.receiverFilePicker(" + generation + ",true)", result -> {
            if (picker != request || pickerSequence != sequence || session != generation) return;
            if ("true".equals(result)) {
                try {
                    owner.startActivityForResult(intent, request);
                    return;
                } catch (RuntimeException error) {
                    exitPicker();
                }
            }
            picker = 0;
            render();
            notice("系统文件选择器暂不可用。");
        });
    }

    boolean result(int request, int result, Intent data) {
        if (request != OPEN && request != SAVE) return false;
        if (picker != request) return true;
        picker = 0;
        exitPicker();
        Uri uri = data != null ? data.getData() : null;
        if (result == Activity.RESULT_OK && data != null && !epoch.isEmpty()) {
            if (request == OPEN && transferId.isEmpty()) beginBatch(data);
            else if (request == SAVE && phase.equals("received") && uri != null && "content".equals(uri.getScheme())) save(uri);
        }
        render();
        return true;
    }

    private String limitText() { return limit == Integer.MAX_VALUE ? "小于 2 GiB" : "最多 128 MiB"; }

    private void beginBatch(Intent data) {
        var selection = data.getClipData();
        int count = selection == null ? 1 : selection.getItemCount();
        if (count < 1 || count > MAX_FILES) { notice("一次最多选择 32 个文件。"); return; }
        var selected = new ArrayDeque<Uri>();
        for (int i = 0; i < count; ++i) {
            Uri uri = selection == null ? data.getData() : selection.getItemAt(i).getUri();
            if (uri == null || !"content".equals(uri.getScheme()) || selected.contains(uri)) {
                notice("请选择有效且不重复的文件。");
                return;
            }
            selected.add(uri);
        }
        batchSize = selected.size();
        batch = selected;
        prepare(batch.removeFirst());
    }

    private void exitPicker() {
        int generation = session;
        String lease = epoch;
        receiver.evaluateJavascript("window.receiverFilePicker(" + generation + ",false)", result -> {
            if (generation == session && !lease.isEmpty() && lease.equals(epoch) && !"true".equals(result)) pickerExpired.run();
        });
    }

    private File stage() throws IOException {
        if (!cache.isDirectory() && !cache.mkdirs() && !cache.isDirectory()) throw new IOException("cache");
        return File.createTempFile("transfer-", ".part", cache);
    }

    private void prepare(Uri uri) {
        var job = new AtomicBoolean();
        pending = job;
        status = "正在读取所选文件…";
        phase = "";
        int maximum = limit;
        String description = limitText();
        int generation = session;
        worker.execute(() -> {
            File file = null;
            try {
                String title = documentName(uri);
                file = stage();
                long capacity = Math.min(maximum, file.getUsableSpace() - RESERVE);
                var digest = sha256();
                int count = 0;
                try (var input = owner.getContentResolver().openInputStream(uri);
                     var output = new FileOutputStream(file)) {
                    if (input == null) throw new IOException("input");
                    byte[] block = new byte[32768];
                    for (int length; (length = input.read(block)) != -1; ) {
                        if (job.get() || length > capacity - count) throw new IOException("size");
                        count += length;
                        output.write(block, 0, length);
                        digest.update(block, 0, length);
                    }
                }
                var source = new CacheFile(file);
                int length = count;
                String sha = hex(digest.digest());
                ui.post(() -> prepared(job, generation, source, title, length, sha));
            } catch (IOException | RuntimeException error) {
                if (file != null) file.delete();
                ui.post(() -> jobFailed(job, "请检查文件和手机可用空间，单个文件" + description + "。"));
            }
        });
    }

    private String documentName(Uri uri) throws IOException {
        try (var cursor = owner.getContentResolver().query(uri, new String[]{OpenableColumns.DISPLAY_NAME},
                null, null, null)) {
            if (cursor != null && cursor.moveToFirst() && !cursor.isNull(0)) return cursor.getString(0);
        }
        throw new IOException("name");
    }

    private void prepared(AtomicBoolean job, int generation, CacheFile source, String title, int length, String digest) {
        if (pending != job || session != generation || epoch.isEmpty() || !transferId.isEmpty()) {
            source.remove();
            jobFailed(job, "文件传输状态已经变更。");
            return;
        }
        pending = null;
        String id = UUID.randomUUID().toString().replace("-", "").substring(0, 16);
        synchronized (this) { files.put(id, source); }
        transferId = id;
        var details = new JSONObject(Map.of("name", title, "size", length, "digest", digest));
        invoke("send", id, details, () -> {
            remove(generation, id);
            if (!transferId.equals(id)) return;
            transferId = "";
            batch = null;
            status = "无法发送所选文件，请检查文件名。";
            render();
        });
    }

    private void save(Uri uri) {
        String id = transferId;
        CacheFile ready;
        synchronized (this) { ready = files.get(id); }
        if (ready == null || !ready.verified) return;
        var job = new AtomicBoolean();
        pending = job;
        status = "正在保存…";
        int generation = session;
        worker.execute(() -> {
            try (var input = new FileInputStream(ready.path);
                 var output = owner.getContentResolver().openOutputStream(uri, "w")) {
                if (output == null) throw new IOException("output");
                byte[] block = new byte[32768];
                for (int length; (length = input.read(block)) != -1; ) {
                    if (job.get()) throw new IOException("canceled");
                    output.write(block, 0, length);
                }
            } catch (IOException | RuntimeException error) {
                try { DocumentsContract.deleteDocument(owner.getContentResolver(), uri); }
                catch (IOException | RuntimeException ignored) { }
                ui.post(() -> jobFailed(job, "无法保存文件，可重新选择位置。"));
                return;
            }
            ui.post(() -> {
                if (pending != job || session != generation) return;
                pending = null;
                invoke("saved", id, null, null);
            });
        });
    }

    private void jobFailed(AtomicBoolean job, String message) {
        if (pending != job) return;
        pending = null;
        batch = null;
        status = message;
        render();
        notice(message);
    }

    private void invoke(String action, String id, JSONObject details, Runnable failed) {
        int generation = session;
        String activeEpoch = epoch;
        var request = details == null ? new JSONObject() : details;
        try {
            request.put("op", action).put("id", id).put("epoch", activeEpoch);
        } catch (org.json.JSONException impossible) {
            throw new IllegalStateException(impossible);
        }
        receiver.evaluateJavascript("window.receiverFileCommand(" + generation + "," + request + ")", value -> {
            if (!"true".equals(value) && generation == session && activeEpoch.equals(epoch) && failed != null) failed.run();
            render();
        });
    }

    private void notice(String message) {
        Toast.makeText(owner, message, Toast.LENGTH_SHORT).show();
    }

    @JavascriptInterface
    public void state(int id, String value, int maximum) {
        if (value == null || !(value.isEmpty() || validID(value))) return;
        ui.post(() -> {
            if (id != session || value.equals(epoch)) return;
            clear();
            epoch = value;
            if (maximum == Integer.MAX_VALUE) limit = maximum;
            if (!epoch.isEmpty()) button.setVisibility(android.view.View.VISIBLE);
        });
    }

    @JavascriptInterface
    public void event(int id, String lease, String type, String key, String title, int total, int sent) {
        if (!validID(key) || title == null || title.length() > 128 || total < 0 || sent < 0 || sent > total) return;
        ui.post(() -> {
            if (id != session || epoch.isEmpty() || !epoch.equals(lease) || total > limit) return;
            if (type.equals("request") && batch != null) {
                invoke("cancel", key, null, null);
                return;
            }
            if (!type.equals("request") && !transferId.equals(key)) return;
            switch (type) {
                case "request" -> status = title + " · " + fileSize(total);
                case "offered" -> status = "等待 Windows 接收 · " + title;
                case "progress" -> status = title + " · " + fileSize(sent) + " / " + fileSize(total);
                case "received" -> status = "已校验 · " + title;
                case "sent" -> status = "Windows 已接收 · " + title;
                case "saved" -> status = "已保存 · " + title;
                case "canceled" -> status = "文件传输已取消。";
                case "timeout" -> status = "文件传输超时，可重新发送。";
                case "error" -> status = "文件传输失败，请重试。";
                default -> { return; }
            }
            phase = type;
            if (type.equals("request") || type.equals("offered") || type.equals("progress") || type.equals("received")) {
                transferId = key;
                name = title;
                size = total;
                offset = sent;
            } else {
                transferId = name = "";
                if (type.equals("sent") && batch != null && !batch.isEmpty()) {
                    var queued = batch;
                    ui.postDelayed(() -> {
                        if (batch == queued && id == session && epoch.equals(lease) && transferId.isEmpty()) {
                            prepare(batch.removeFirst());
                            render();
                        }
                    }, 1250);
                } else batch = null;
            }
            render();
            if (type.equals("request") && dialog == null) notice("收到文件传输请求。");
            if (type.equals("saved")) notice("文件已保存。");
        });
    }

    @JavascriptInterface
    public synchronized boolean begin(int id, String key, int expected) {
        if (id != session || !validID(key) || files.containsKey(key) || expected < 0) return false;
        File path = null;
        try {
            path = stage();
            var file = new CacheFile(path);
            file.expected = expected;
            file.output = new FileOutputStream(path);
            file.digest = sha256();
            files.put(key, file);
            return true;
        } catch (IOException error) {
            if (path != null) path.delete();
            return false;
        }
    }

    @JavascriptInterface
    public synchronized String read(int id, String key, int count) {
        var file = id == session ? files.get(key) : null;
        if (file == null || file.digest != null || count <= 0 || count > BLOCK) return "";
        try {
            if (file.input == null) file.input = new DataInputStream(new FileInputStream(file.path));
            var bytes = new byte[count];
            file.input.readFully(bytes);
            return Base64.encodeToString(bytes, Base64.NO_WRAP);
        } catch (IOException error) {
            return "";
        }
    }

    @JavascriptInterface
    public synchronized boolean write(int id, String key, String data) {
        var file = id == session ? files.get(key) : null;
        if (file == null || file.output == null || data == null || data.length() > 21336) return false;
        try {
            byte[] bytes = Base64.decode(data, Base64.NO_WRAP);
            if (bytes.length == 0 || bytes.length > BLOCK || bytes.length > file.expected - file.length) return false;
            file.output.write(bytes);
            file.digest.update(bytes);
            file.length += bytes.length;
            return true;
        } catch (IOException | IllegalArgumentException error) {
            return false;
        }
    }

    @JavascriptInterface
    public synchronized boolean verify(int id, String key, String digest) {
        var file = id == session ? files.get(key) : null;
        if (file == null || file.output == null || file.length != file.expected || !hex(file.digest.digest()).equals(digest)) return false;
        try {
            file.output.getFD().sync();
            file.output.close();
            file.output = null;
            file.verified = true;
            return true;
        } catch (IOException error) {
            return false;
        }
    }

    @JavascriptInterface
    public synchronized void remove(int id, String key) {
        if (id != session) return;
        var file = files.remove(key);
        if (file != null) file.remove();
    }

    private static boolean validID(String value) { return value != null && value.matches("[a-f0-9]{16}"); }

    private static String fileSize(int length) {
        if (length < 1024) return length + " B";
        if (length < 1024 * 1024) return String.format(java.util.Locale.ROOT, "%.1f KiB", length / 1024f);
        return String.format(java.util.Locale.ROOT, "%.1f MiB", length / (1024f * 1024f));
    }

    private static MessageDigest sha256() {
        try { return MessageDigest.getInstance("SHA-256"); }
        catch (NoSuchAlgorithmException error) { throw new IllegalStateException(error); }
    }

    private static String hex(byte[] bytes) {
        char[] digits = "0123456789abcdef".toCharArray();
        var result = new StringBuilder(bytes.length * 2);
        for (byte value : bytes) result.append(digits[(value & 255) >> 4]).append(digits[value & 15]);
        return result.toString();
    }

    private static final class CacheFile {
        final File path;
        DataInputStream input;
        FileOutputStream output;
        MessageDigest digest;
        int length;
        int expected;
        volatile boolean verified;

        CacheFile(File path) { this.path = path; }

        void remove() {
            if (input != null) try { input.close(); } catch (IOException ignored) { }
            if (output != null) try { output.close(); } catch (IOException ignored) { }
            path.delete();
        }
    }
}
