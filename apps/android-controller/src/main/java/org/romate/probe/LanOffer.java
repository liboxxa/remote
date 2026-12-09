package org.romate.probe;

import org.json.JSONObject;

import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.Executor;

final class LanOffer implements SessionOffer {
    private static final int MAX_BYTES = 48 * 1024;
    private final URI url;
    private final String token;
    private final SignalHttp http;

    LanOffer(String invitation) {
        String[] fields = invitation.trim().split("\\s+");
        if (fields.length != 4 || !fields[0].equals("romate1")
                || !fields[1].matches("[0-9]{1,3}(\\.[0-9]{1,3}){3}:[0-9]{1,5}")
                || !fields[2].matches("[A-Za-z0-9_-]{43}") || !fields[3].matches("[a-f0-9]{64}")) {
            throw new IllegalArgumentException("邀请应包含完整的 romate1、地址、令牌和指纹");
        }
        url = URI.create("https://" + fields[1] + "/v1/offer");
        if (url.getHost() == null || url.getPort() < 1 || url.getPort() > 65535) {
            throw new IllegalArgumentException("邀请地址无效");
        }
        token = fields[2];
        http = new SignalHttp(fields[3]);
    }

    @Override
    public String exchange(String sdp) throws Exception {
        byte[] offer = new JSONObject().put("version", 1).put("sdp", sdp)
                .toString().getBytes(StandardCharsets.UTF_8);
        if (offer.length > MAX_BYTES) throw new IOException("协商消息过长");
        var response = http.send(url, "POST", token, "application/json", offer, 75000, MAX_BYTES);
        if (response.status != 200) {
            throw new IOException("主机未接受连接（HTTP " + response.status + "）");
        }
        var answer = new JSONObject(response.utf8());
        String answerSdp = answer.getString("sdp");
        if (answer.getInt("version") != 1 || answerSdp.isEmpty()) {
            throw new IOException("主机返回无效的协商响应");
        }
        return answerSdp;
    }

    @Override
    public void cancel(Executor cleanup) {
        http.cancel(cleanup);
    }
}
