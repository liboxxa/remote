package org.romate.probe;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;

final class AccountClient {
    private final URI origin;
    private final SignalHttp http;
    private String session;

    AccountClient(String server, String pin) {
        origin = SignalHttp.origin(server);
        http = new SignalHttp(pin.isEmpty() ? "-" : pin);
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
