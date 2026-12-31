package org.remote.probe;

import android.content.SharedPreferences;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;

final class AccountClient {
    private final URI origin;
    private final SignalHttp http;
    private final String pin;
    private final SharedPreferences recent;
    private String session;
    private String remembered = "";

    AccountClient(String server, String pin) {
        this(server, pin, null);
    }

    AccountClient(String server, String pin, SharedPreferences recent) {
        origin = SignalHttp.origin(server);
        this.pin = pin.isEmpty() ? "-" : pin;
        http = new SignalHttp(this.pin);
        this.recent = recent;
    }

    boolean direct() { return recent != null; }

    String deviceAliasKey(String id) {
        return origin.toASCIIString() + "/" + id;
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
        if (direct()) {
            var rows = new JSONArray();
            for (String code : new java.util.TreeSet<>(recent.getAll().keySet())) {
                if (code.matches("[1-9][0-9]{8}"))
                    rows.put(new JSONObject().put("id", code).put("code", code).put("name", "Windows"));
            }
            return rows;
        }
        return new JSONArray(accountRequest("/v1/devices", "GET", null, 200));
    }

    String registerDevice(String name) throws Exception {
        var request = new JSONObject().put("name", name);
        return new JSONObject(accountRequest("/v1/devices", "POST", request, 201)).getString("token");
    }

    void remove(String id) throws Exception {
        if (direct()) {
            recent.edit().remove(id).apply();
            return;
        }
        if (!id.matches("[A-Za-z0-9_-]{22}")) throw new IOException("设备编号无效");
        accountRequest("/v1/devices/" + id, "DELETE", null, 204);
    }

    void signOut() throws Exception {
        accountRequest("/v1/accounts/session", "DELETE", null, 204);
        session = null;
        remembered = "";
    }

    JSONObject onlineDevice(String id) throws Exception {
        if (direct()) {
            if (!id.matches("[1-9][0-9]{8}")) throw new IOException("请输入 9 位设备 ID");
            var lookup = new JSONObject().put("code", id);
            var reply = http.send(origin.resolve("/v1/link"), "POST", null, "application/json",
                    lookup.toString().getBytes(StandardCharsets.UTF_8), 10000, 2048);
            if (reply.status == 404) throw new IOException("找不到此设备，或 Windows 当前离线。");
            if (reply.status == 409) throw new IOException("设备正在处理连接，请稍后再试。");
            var device = new JSONObject(expect(reply, 200));
            if (!id.equals(device.optString("code")) || !device.optString("id").matches("[A-Za-z0-9_-]{22}")) {
                throw new IOException("设备 ID 回执无效");
            }
            accessToken(device);
            String rememberedHost = recent.getString(id, "");
            if (!rememberedHost.isEmpty() && !rememberedHost.equals(DeviceProof.sender(device.getString("proof")))) {
                throw new IOException("设备身份已变化。请在 Windows 重新核对设备 ID 后，从本机列表移除旧记录。");
            }
            return device;
        }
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

    String connectDevice(String id, JSONObject device, SharedPreferences bindings, byte[] password, String expectedHost,
                         BooleanSupplier cancelled) throws Exception {
        if (cancelled.getAsBoolean()) throw new IOException("连接已取消");
        if (!id.equals(device.optString(direct() ? "code" : "id"))) throw new IOException("设备编号已变化，请重新选择。");
        String lease = device.optString("lease");
        String proof = device.getString("proof");
        if (!expectedHost.equals(DeviceProof.sender(proof))) throw new IOException("设备身份已变化，请重新选择。");
        try (var invite = DirectoryInvite.create(device.getString("id"), lease, proof, bindings, password, direct())) {
            String queue = direct() ? "/v1/link/connections" : "/v1/devices/" + id + "/connections";
            String operation = queue + "/" + invite.room;
            var payload = new JSONObject().put("id", invite.room).put("lease", lease).put("proof", invite.proof);
            String requestSession;
            if (direct()) {
                requestSession = accessToken(device);
                expect(http.send(origin.resolve(queue), "POST", requestSession, "application/json",
                        payload.toString().getBytes(StandardCharsets.UTF_8), 10000, 256), 201);
            } else {
                accountRequest(queue, "POST", payload, 201);
                requestSession = session;
            }
            try {
                long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(35);
                while (!cancelled.getAsBoolean() && System.nanoTime() < deadline && !Thread.currentThread().isInterrupted()) {
                    var reply = http.send(origin.resolve(operation), "GET", requestSession, null, null, 6000, 256);
                    if (cancelled.getAsBoolean()) throw new IOException("连接已取消");
                    if (reply.status == 200) {
                        if (!new JSONObject(reply.utf8()).getBoolean("ready")) {
                            if (password != null) throw new PasswordRejected();
                            throw new IOException("Windows 未接受此控制设备，请核对本机绑定");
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

    static final class PasswordRejected extends IOException {
        PasswordRejected() {
            super("Windows 拒绝了密码连接，请核对设备密码或主机授权后再试");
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
