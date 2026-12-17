package org.romate.probe;

import android.content.SharedPreferences;
import org.json.JSONArray;
import org.json.JSONObject;

import java.io.EOFException;
import java.io.IOException;
import java.net.SocketException;
import java.net.SocketTimeoutException;
import java.net.URI;
import java.net.UnknownHostException;
import java.util.Arrays;
import java.util.Base64;
import java.util.concurrent.Executor;
import java.util.concurrent.TimeUnit;
import java.util.regex.Pattern;

final class WanOffer implements SessionOffer {
    private static final long REQUEST_TIMEOUT = TimeUnit.SECONDS.toNanos(16);
    private static final Pattern SAVED_ACCESS = Pattern.compile("(?m)^a=x-romate-saved-access:(rg1-[A-Za-z0-9_-]{43})\\r?\\n");
    private final URI path;
    private final RendezvousCrypto crypto;
    private final SignalHttp http;
    private final SharedPreferences bindings;
    private final String room;
    private final String host;
    private final String mode;
    private DeviceProof device;
    private volatile RendezvousCrypto restart;
    private String savedAccess;

    WanOffer(String invitation, SharedPreferences bindings) {
        String[] fields = invitation.trim().split("\\s+");
        boolean trusted = fields[0].equals("romate3");
        if (!(trusted ? fields.length == 7 : fields.length == 5 && fields[0].equals("romate2"))
                || !fields[2].matches("[A-Za-z0-9_-]{22}") || !fields[3].matches("[A-Za-z0-9_-]{43}")) {
            throw new IllegalArgumentException("跨网邀请格式无效，请复制完整的邀请");
        }
        if (trusted && (!fields[5].matches("[0-9a-f]{64}") || !fields[6].matches("pair|bound"))) {
            throw new IllegalArgumentException("跨网邀请中的设备身份无效");
        }
        this.bindings = bindings;
        room = fields[2];
        host = trusted ? fields[5] : "";
        mode = trusted ? fields[6] : "";
        if ("bound".equals(mode) && !bindings.contains(host)) {
            throw new IllegalArgumentException("此 Windows 设备尚未绑定");
        }
        URI origin = SignalHttp.origin(fields[1]);
        path = origin.resolve("/v1/rendezvous/" + fields[2] + "/");
        crypto = new RendezvousCrypto(fields[2], Base64.getUrlDecoder().decode(fields[3]));
        http = new SignalHttp(fields[4]);
    }

    @Override
    public JSONArray iceServers() throws Exception {
        if (!host.isEmpty()) {
            device = DeviceProof.load();
            if ("bound".equals(mode) && !device.id.equals(bindings.getString(host, ""))) {
                throw new IOException("本机设备身份已变更，请重新绑定 Windows");
            }
        }
        return readCandidates(initialRequest("ice", crypto.guestToken(), null, 8192, REQUEST_TIMEOUT));
    }

    private JSONArray readCandidates(SignalHttp.Reply response) throws Exception {
        if (response.status != 200) throw new IOException("获取 ICE 配置失败（HTTP " + response.status + "）");
        return new JSONObject(response.utf8()).getJSONArray("iceServers");
    }

    private static boolean temporaryStatus(int status) {
        return switch (status) {
            case 408, 500, 502, 503, 504 -> true;
            default -> false;
        };
    }

    // 初次协商按同一份密文重发。重新签名或加密会被会合服务视为覆盖已有消息。
    private SignalHttp.Reply initialRequest(String route, String token, byte[] box, int limit, long budgetNanos)
            throws IOException, InterruptedException {
        long deadline = System.nanoTime() + Math.min(REQUEST_TIMEOUT, budgetNanos);
        URI url = path.resolve(route);
        for (int attempt = 1; !http.cancelled(); attempt++) {
            int remaining = (int) TimeUnit.NANOSECONDS.toMillis(deadline - System.nanoTime());
            if (remaining <= 0) break;
            try {
                var reply = http.send(url, box == null ? "GET" : "PUT", token,
                        box == null ? null : "application/octet-stream", box, remaining, limit);
                if (http.cancelled() || System.nanoTime() >= deadline) break;
                if (!temporaryStatus(reply.status) || attempt == 3) return reply;
            } catch (EOFException | SocketException | SocketTimeoutException | UnknownHostException transientFailure) {
                if (attempt == 3 || http.cancelled()) throw transientFailure;
            }
            long pause = 250L * attempt;
            if (deadline - System.nanoTime() <= TimeUnit.MILLISECONDS.toNanos(pause)) break;
            Thread.sleep(pause);
        }
        if (http.cancelled()) throw new IOException("连接已取消");
        throw new SocketTimeoutException("跨网协商请求超时");
    }

    boolean enableRestart(String secret) {
        if (restart != null || secret == null || !secret.matches("[A-Za-z0-9_-]{43}")) return false;
        byte[] key = Base64.getUrlDecoder().decode(secret);
        try {
            restart = new RendezvousCrypto(room, key);
            return true;
        } finally {
            Arrays.fill(key, (byte) 0);
        }
    }

    boolean supportsRestart() {
        return restart != null;
    }

    JSONArray restartCandidates() throws Exception {
        // A temporary outage can be retried before creating the offer. A
        // rejected, malformed or untrusted response disables further attempts.
        try {
            var response = initialRequest("ice", crypto.guestToken(), null, 8192, TimeUnit.SECONDS.toNanos(4));
            return temporaryStatus(response.status) ? null : readCandidates(response);
        } catch (EOFException | SocketException | SocketTimeoutException | UnknownHostException unavailable) {
            return null;
        }
    }

    String restart(int round, String sdp) throws Exception {
        RendezvousCrypto key = restart;
        if (key == null || round <= 0) throw new IOException("会话未启用重新协商");
        String token = crypto.guestToken();
        String pathPrefix = "restart/" + round + "/";
        String direction = pathPrefix + "offer";
        byte[] box = key.seal(direction, sdp);
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(12);
        boolean published = false;
        while (!http.cancelled() && System.nanoTime() < deadline) {
            SignalHttp.Reply reply;
            int remaining = (int) TimeUnit.NANOSECONDS.toMillis(deadline - System.nanoTime());
            if (remaining <= 0) break;
            try {
                reply = http.send(path.resolve(published ? pathPrefix + "answer" : direction),
                        published ? "GET" : "PUT", token, "application/octet-stream",
                        published ? null : box, Math.min(remaining, 11000), RendezvousCrypto.MAX_BOX);
            } catch (EOFException | SocketException | SocketTimeoutException | UnknownHostException unavailable) {
                Thread.sleep(250);
                continue;
            }
            if (http.cancelled() || System.nanoTime() >= deadline) break;
            if (published && reply.status == 200) {
                return key.open(pathPrefix + "answer", reply.body);
            }
            if (reply.status == 204) {
                if (published) Thread.sleep(150);
                published = true;
            } else if (temporaryStatus(reply.status)) {
                Thread.sleep(250);
            } else {
                throw new IOException("重新协商请求已失效（HTTP " + reply.status + "）");
            }
        }
        throw new IOException("重新协商超时");
    }

    @Override
    public boolean pairing() {
        return "pair".equals(mode);
    }

    String hostIdentity() { return host; }

    String takeSavedAccess() {
        var grant = savedAccess;
        savedAccess = null;
        return grant;
    }

    @Override
    public String comparisonCode(String sdp) {
        if (device == null) return SessionOffer.confirmation(sdp);
        return DeviceProof.digest(DeviceProof.transcript("offer", mode, room, device.id, host, sdp)).substring(0, 8);
    }

    @Override
    public String exchange(String sdp) throws Exception {
        String token = crypto.guestToken();
        String message = device == null ? sdp : device.sign(mode, room, host, sdp);
        var offer = initialRequest("offer", token, crypto.seal("offer", message), RendezvousCrypto.MAX_BOX, REQUEST_TIMEOUT);
        if (offer.status != 204) throw new IOException("提交跨网邀请失败（HTTP " + offer.status + "）");
        long end = System.nanoTime() + TimeUnit.MINUTES.toNanos(3);
        while (!http.cancelled() && System.nanoTime() < end) {
            var answer = initialRequest("answer", token, null, RendezvousCrypto.MAX_BOX, end - System.nanoTime());
            if (answer.status == 200) {
                String description = crypto.open("answer", answer.body);
                if ("ROMATE2:DECLINED".equals(description)) {
                    throw new IOException("Windows 主机拒绝了连接或已解除设备绑定");
                }
                if (device != null) {
                    description = device.verify(description, mode, room, host, sdp);
                    if (pairing() && !http.cancelled() && !bindings.edit().putString(host, device.id).commit()) {
                        throw new IOException("无法保存 Windows 设备绑定");
                    }
                    var grant = SAVED_ACCESS.matcher(description);
                    if (grant.find()) {
                        savedAccess = grant.group(1);
                        description = description.substring(0, grant.start()) + description.substring(grant.end());
                    }
                }
                return description;
            }
            if (answer.status != 204) throw new IOException("跨网邀请已失效（HTTP " + answer.status + "）");
            Thread.sleep(250);
        }
        throw new IOException(http.cancelled() ? "连接已取消" : "等待主机确认超时");
    }

    @Override
    public void cancel(Executor cleanup) {
        http.cancel(cleanup);
    }
}
