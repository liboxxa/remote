package org.romate.probe;

import android.content.SharedPreferences;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.TimeUnit;

final class AccountClient {
    private final URI origin;
    private final SignalHttp http;
    private final String pin;
    private String session;
    private String remembered = "";

    AccountClient(String server, String pin) {
        origin = SignalHttp.origin(server);
        this.pin = pin.isEmpty() ? "-" : pin;
        http = new SignalHttp(this.pin);
    }

    AccountClient(JSONObject saved) throws Exception {
        this(saved.getString("origin"), saved.getString("pin"));
        session = saved.getString("token");
        if (!session.matches("[A-Za-z0-9_-]{43}")) throw new IOException("登录凭证无效");
        remembered = saved.optString("remembered");
        if (!remembered.isEmpty()) {
            if (!remembered.matches("[A-Za-z0-9_-]{43}")) throw new IOException("保存的登录凭证无效");
            session = null;
        }
    }

    JSONObject savedSession() throws Exception {
        return new JSONObject().put("origin", origin.toString()).put("pin", pin.equals("-") ? "" : pin)
                .put("token", session).put("remembered", remembered);
    }

    void authenticate(String user, String password, String signup) throws Exception {
        var request = new JSONObject().put("user", user).put("password", password);
        String route = signup == null ? "/v1/accounts/login" : "/v1/accounts/signup";
        byte[] payload = request.toString().getBytes(StandardCharsets.UTF_8);
        try {
            var reply = http.send(origin.resolve(route), "POST", signup, "application/json", payload, 10000, 512,
                    DeviceProof.load().id);
            var tokens = new JSONObject(expect(reply, 200));
            session = accessToken(tokens);
            remembered = tokens.optString("remembered");
            if (!remembered.isEmpty() && !remembered.matches("[A-Za-z0-9_-]{43}")) {
                throw new IOException("保存的登录凭证无效");
            }
        } finally {
            java.util.Arrays.fill(payload, (byte) 0);
        }
    }

    JSONArray devices() throws Exception {
        return new JSONArray(accountRequest("/v1/devices", "GET", null, 200));
    }

    String registerDevice(String name) throws Exception {
        var request = new JSONObject().put("name", name);
        return new JSONObject(accountRequest("/v1/devices", "POST", request, 201)).getString("token");
    }

    void remove(String id) throws Exception {
        if (!id.matches("[A-Za-z0-9_-]{22}")) throw new IOException("设备编号无效");
        accountRequest("/v1/devices/" + id, "DELETE", null, 204);
    }

    void signOut() throws Exception {
        accountRequest("/v1/accounts/session", "DELETE", null, 204);
        session = null;
        remembered = "";
    }

    JSONObject onlineDevice(String id) throws Exception {
        var current = devices();
        for (int index = 0; index < current.length(); index++) {
            var row = current.getJSONObject(index);
            if (!id.equals(row.optString("id"))) continue;
            if (!row.optBoolean("online")) throw new IOException("设备离线。");
            if (row.optString("proof").isEmpty() || row.optString("lease").isEmpty()) {
                throw new IOException("设备正在处理连接，请稍后再试。");
            }
            return row;
        }
        throw new IOException("设备已从列表中移除。");
    }

    String connectDevice(String id, SharedPreferences bindings, byte[] password) throws Exception {
        var device = onlineDevice(id);
        String lease = device.optString("lease");
        try (var invite = DirectoryInvite.create(id, lease, device.optString("proof"), bindings, password)) {
            String queue = "/v1/devices/" + id + "/connections";
            String operation = queue + "/" + invite.room;
            var payload = new JSONObject().put("id", invite.room).put("lease", lease).put("proof", invite.proof);
            accountRequest(queue, "POST", payload, 201);
            String requestSession = session;
            try {
                long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(35);
                while (System.nanoTime() < deadline && !Thread.currentThread().isInterrupted()) {
                    var reply = http.send(origin.resolve(operation), "GET", requestSession, null, null, 6000, 256);
                    if (reply.status == 200) {
                        if (!new JSONObject(reply.utf8()).getBoolean("ready")) {
                            throw new IOException(password == null ? "Windows 未接受此控制设备，请核对本机绑定"
                                    : "Windows 拒绝了密码连接，请核对设备密码或主机授权后再试");
                        }
                        return invite.invitation(origin.toString(), pin);
                    }
                    if (reply.status != 204) throw new Failure(reply.status);
                    Thread.sleep(500);
                }
                throw new IOException("等待 Windows 超时，请刷新后重试");
            } finally {
                try {
                    expect(http.send(origin.resolve(operation), "DELETE", requestSession, null, null, 10000, 256), 204);
                } catch (IOException ignored) {
                    // 请求有服务端租约，断网时由服务清理。
                }
            }
        }
    }

    private String accountRequest(String path, String method, JSONObject body, int expected) throws Exception {
        byte[] encoded = body == null ? null : body.toString().getBytes(StandardCharsets.UTF_8);
        if (session == null) renew();
        var url = origin.resolve(path);
        var reply = http.send(url, method, session, "application/json", encoded, 10000, 16384);
        if (reply.status == 401 && !remembered.isEmpty()) {
            renew();
            reply = http.send(url, method, session, "application/json", encoded, 10000, 16384);
        }
        return expect(reply, expected);
    }

    private void renew() throws Exception {
        if (remembered.isEmpty()) throw new Failure(401);
        String route = "/v1/accounts/refresh";
        var challenge = http.send(origin.resolve(route + "/challenge"), "POST", remembered, null, null, 10000, 512);
        String nonce = new JSONObject(expect(challenge, 200)).getString("challenge");
        if (!nonce.matches("[A-Za-z0-9_-]{22}")) throw new IOException("保存的登录凭证无法续期");
        var device = DeviceProof.load();
        String peer = DeviceProof.digest(remembered.getBytes(StandardCharsets.US_ASCII));
        var body = new JSONObject().put("proof", device.sign("account-refresh", "remembered", nonce, peer, "login"));
        var reply = http.send(origin.resolve(route), "POST", remembered, "application/json",
                body.toString().getBytes(StandardCharsets.UTF_8), 10000, 512);
        session = accessToken(new JSONObject(expect(reply, 200)));
    }

    private static String accessToken(JSONObject response) throws Exception {
        String token = response.getString("token");
        if (!token.matches("[A-Za-z0-9_-]{43}")) throw new IOException("登录凭证无效");
        return token;
    }

    private static String expect(SignalHttp.Reply reply, int expected) throws IOException {
        if (reply.status != expected) throw new Failure(reply.status);
        return reply.utf8();
    }

    static final class Failure extends IOException {
        final int status;

        Failure(int status) {
            super("请求失败（HTTP " + status + "）");
            this.status = status;
        }
    }
}
