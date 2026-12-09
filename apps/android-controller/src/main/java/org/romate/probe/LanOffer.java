package org.romate.probe;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.Proxy;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.cert.CertificateException;
import java.security.cert.X509Certificate;
import java.util.Base64;
import java.util.concurrent.Executor;
import java.util.concurrent.atomic.AtomicReference;

import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

final class LanOffer {
    private static final int MAX_BYTES = 48 * 1024;
    private final URI url;
    private final String token;
    private final byte[] fingerprint;
    private final AtomicReference<HttpsURLConnection> connection = new AtomicReference<>();
    private volatile boolean cancelled;

    LanOffer(String invitation) {
        String[] fields = invitation.trim().split("\\s+");
        if (fields.length != 4 || !fields[0].equals("romate1")
                || !fields[1].matches("[0-9]{1,3}(\\.[0-9]{1,3}){3}:[0-9]{1,5}")
                || !fields[2].matches("[A-Za-z0-9_-]{43}") || !fields[3].matches("[a-f0-9]{64}")) {
            throw new IllegalArgumentException("邀请应包含完整的 romate1、地址、令牌和指纹");
        }
        url = URI.create("https://" + fields[1] + "/v1/offer");
        if (url.getHost() == null || url.getPort() < 1 || url.getPort() > 65535
                || Base64.getUrlDecoder().decode(fields[2]).length != 32) {
            throw new IllegalArgumentException("邀请地址或令牌无效");
        }
        token = fields[2];
        fingerprint = decodeHex(fields[3]);
    }

    private static byte[] decodeHex(String hex) {
        byte[] bytes = new byte[hex.length() / 2];
        for (int index = 0; index < bytes.length; index++) {
            int offset = index * 2;
            bytes[index] = (byte) Integer.parseInt(hex.substring(offset, offset + 2), 16);
        }
        return bytes;
    }

    static String confirmation(String sdp) {
        byte[] digest = sha256(sdp.getBytes(StandardCharsets.UTF_8));
        return String.format(java.util.Locale.ROOT, "%02x%02x%02x%02x", digest[0] & 255,
                digest[1] & 255, digest[2] & 255, digest[3] & 255);
    }

    private static byte[] sha256(byte[] data) {
        try {
            return MessageDigest.getInstance("SHA-256").digest(data);
        } catch (java.security.NoSuchAlgorithmException impossible) {
            throw new AssertionError(impossible);
        }
    }

    String exchange(String sdp) throws Exception {
        byte[] offer = new JSONObject().put("version", 1).put("sdp", sdp)
                .toString().getBytes(StandardCharsets.UTF_8);
        if (offer.length > MAX_BYTES || cancelled) {
            throw new IOException("连接已取消或协商消息过长");
        }
        HttpsURLConnection https = (HttpsURLConnection) url.toURL().openConnection(Proxy.NO_PROXY);
        if (!connection.compareAndSet(null, https)) {
            throw new IOException("已有连接请求");
        }
        try {
            if (cancelled) {
                throw new IOException("连接已取消");
            }
            SSLContext tls = SSLContext.getInstance("TLSv1.3");
            tls.init(null, new TrustManager[] { new PinnedCertificate(fingerprint) }, null);
            https.setSSLSocketFactory(tls.getSocketFactory());
            https.setConnectTimeout(6000);
            https.setReadTimeout(70000);
            https.setInstanceFollowRedirects(false);
            https.setUseCaches(false);
            https.setRequestMethod("POST");
            https.setRequestProperty("Content-Type", "application/json");
            https.setRequestProperty("Authorization", "Bearer " + token);
            https.setDoOutput(true);
            https.setFixedLengthStreamingMode(offer.length);
            // 在写入令牌和请求正文前完成证书固定与主机名验证。
            https.connect();
            try (var body = https.getOutputStream()) {
                body.write(offer);
            }
            int result = https.getResponseCode();
            if (result != 200) {
                throw new IOException("主机未接受连接（HTTP " + result + "）");
            }
            try (var body = https.getInputStream()) {
                var answer = new JSONObject(readLimited(body));
                String answerSdp = answer.getString("sdp");
                if (answer.getInt("version") != 1 || answerSdp.isEmpty()) {
                    throw new IOException("主机返回无效的协商响应");
                }
                return answerSdp;
            }
        } finally {
            connection.compareAndSet(https, null);
            https.disconnect();
        }
    }

    private String readLimited(InputStream input) throws IOException {
        var output = new ByteArrayOutputStream();
        byte[] buffer = new byte[4096];
        for (int count; (count = input.read(buffer)) != -1;) {
            if (output.size() + count > MAX_BYTES) {
                throw new IOException("协商响应过长");
            }
            output.write(buffer, 0, count);
        }
        return output.toString(StandardCharsets.UTF_8.name());
    }

    void cancel(Executor cleanup) {
        cancelled = true;
        HttpsURLConnection active = connection.get();
        if (active != null) {
            cleanup.execute(active::disconnect);
        }
    }

    private static final class PinnedCertificate implements X509TrustManager {
        private final byte[] expected;

        PinnedCertificate(byte[] expected) {
            this.expected = expected;
        }

        @Override
        public void checkServerTrusted(X509Certificate[] chain, String authType)
                throws CertificateException {
            if (chain == null || chain.length != 1
                    || !MessageDigest.isEqual(expected, sha256(chain[0].getEncoded()))) {
                throw new CertificateException("Romate certificate fingerprint does not match");
            }
            chain[0].checkValidity();
        }

        @Override
        public void checkClientTrusted(X509Certificate[] chain, String authType)
                throws CertificateException {
            throw new CertificateException("No client certificate is accepted here");
        }

        @Override
        public X509Certificate[] getAcceptedIssuers() {
            return new X509Certificate[0];
        }
    }
}
