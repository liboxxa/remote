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

    AccountClient(String server, String pin) {
        origin = SignalHttp.origin(server);
        this.pin = pin.isEmpty() ? "-" : pin;
        http = new SignalHttp(this.pin);
    }

    void authenticate(String user, String password, String signup) throws Exception {
        var request = new JSONObject().put("user", user).put("password", password);
        String route = signup == null ? "/v1/accounts/login" : "/v1/accounts/signup";
        var response = request(route, "POST", signup, request, 200);
        session = new JSONObject(response).getString("token");
    }

    JSONArray devices() throws Exception {
        return new JSONArray(request("/v1/devices", "GET", session, null, 200));
    }

    String registerDevice(String name) throws Exception {
        var request = new JSONObject().put("name", name);
        return new JSONObject(request("/v1/devices", "POST", session, request, 201)).getString("token");
    }

    void remove(String id) throws Exception {
        if (!id.matches("[A-Za-z0-9_-]{22}")) throw new IOException("设备编号无效");
        request("/v1/devices/" + id, "DELETE", session, null, 204);
    }

    void signOut() throws Exception {
        request("/v1/accounts/session", "DELETE", session, null, 204);
        session = null;
    }

    String connectDevice(String id, String lease, String proof, SharedPreferences bindings) throws Exception {
        try (var invite = DirectoryInvite.create(id, lease, proof, bindings)) {
            String queue = "/v1/devices/" + id + "/connections";
            String operation = queue + "/" + invite.room;
            var payload = new JSONObject().put("id", invite.room).put("lease", lease).put("proof", invite.proof);
            request(queue, "POST", session, payload, 201);
            try {
                long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(35);
                while (System.nanoTime() < deadline && !Thread.currentThread().isInterrupted()) {
                    var reply = http.send(origin.resolve(operation), "GET", session, null, null, 6000, 256);
                    if (reply.status == 200) {
                        if (!new JSONObject(reply.utf8()).getBoolean("ready")) {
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
                    request(operation, "DELETE", session, null, 204);
                } catch (IOException ignored) {
                    // 请求有服务端租约，断网时由服务清理。
                }
            }
        }
    }

    private String request(String path, String method, String bearer, JSONObject body, int expected)
            throws IOException {
        byte[] encoded = body == null ? null : body.toString().getBytes(StandardCharsets.UTF_8);
        var reply = http.send(origin.resolve(path), method, bearer, "application/json", encoded, 10000, 16384);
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
