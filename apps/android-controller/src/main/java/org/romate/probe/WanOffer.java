package org.romate.probe;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.IOException;
import java.net.URI;
import java.util.Base64;
import java.util.concurrent.Executor;
import java.util.concurrent.TimeUnit;

final class WanOffer implements SessionOffer {
    private final URI path;
    private final RendezvousCrypto crypto;
    private final SignalHttp http;

    WanOffer(String invitation) {
        String[] fields = invitation.trim().split("\\s+");
        if (fields.length != 5 || !fields[0].equals("romate2")
                || !fields[2].matches("[A-Za-z0-9_-]{22}") || !fields[3].matches("[A-Za-z0-9_-]{43}")) {
            throw new IllegalArgumentException("跨网邀请格式无效，请复制完整的 romate2 邀请");
        }
        URI origin = URI.create(fields[1]);
        if (!"https".equals(origin.getScheme()) || origin.getHost() == null || origin.getUserInfo() != null
                || origin.getPort() == 0 || origin.getPort() > 65535 || origin.getQuery() != null
                || origin.getFragment() != null
                || !(origin.getRawPath().isEmpty() || "/".equals(origin.getRawPath()))) {
            throw new IllegalArgumentException("信令地址必须为 HTTPS 主机地址");
        }
        path = origin.resolve("/v1/rendezvous/" + fields[2] + "/");
        crypto = new RendezvousCrypto(fields[2], Base64.getUrlDecoder().decode(fields[3]));
        http = new SignalHttp(fields[4]);
    }

    @Override
    public JSONArray iceServers() throws Exception {
        var response = http.send(path.resolve("ice"), "GET", crypto.guestToken(), null, null, 16000, 8192);
        if (response.status != 200) throw new IOException("获取 ICE 配置失败（HTTP " + response.status + "）");
        return new JSONObject(response.utf8()).getJSONArray("iceServers");
    }

    @Override
    public String exchange(String sdp) throws Exception {
        String token = crypto.guestToken();
        var offer = http.send(path.resolve("offer"), "PUT", token, "application/octet-stream",
                crypto.seal("offer", sdp), 16000, RendezvousCrypto.MAX_BOX);
        if (offer.status != 204) throw new IOException("提交跨网邀请失败（HTTP " + offer.status + "）");
        long end = System.nanoTime() + TimeUnit.MINUTES.toNanos(3);
        while (!http.cancelled() && System.nanoTime() < end) {
            var answer = http.send(path.resolve("answer"), "GET", token, null, null,
                    16000, RendezvousCrypto.MAX_BOX);
            if (answer.status == 200) {
                String description = crypto.open("answer", answer.body);
                if ("ROMATE2:DECLINED".equals(description)) throw new IOException("Windows 主机拒绝了连接");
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
