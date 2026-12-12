package org.romate.probe;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.Proxy;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.cert.CertificateException;
import java.security.cert.X509Certificate;
import java.util.concurrent.Executor;
import java.util.concurrent.atomic.AtomicReference;

import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

final class SignalHttp {
    private final AtomicReference<HttpsURLConnection> connection = new AtomicReference<>();
    private final SSLSocketFactory socketFactory;
    private volatile boolean cancelled;

    static URI origin(String value) {
        URI origin = URI.create(value);
        if (!"https".equals(origin.getScheme()) || origin.getHost() == null || origin.getUserInfo() != null
                || origin.getPort() == 0 || origin.getPort() > 65535 || origin.getRawQuery() != null
                || origin.getRawFragment() != null
                || !(origin.getRawPath().isEmpty() || "/".equals(origin.getRawPath()))) {
            throw new IllegalArgumentException("信令地址必须为 HTTPS 主机地址");
        }
        return origin;
    }

    static final class Reply {
        final int status;
        final byte[] body;

        Reply(int status, byte[] body) {
            this.status = status;
            this.body = body;
        }

        String utf8() {
            return new String(body, StandardCharsets.UTF_8);
        }
    }

    SignalHttp(String fingerprint) {
        this(fingerprint, false);
    }

    SignalHttp(String fingerprint, boolean pinPublicKey) {
        boolean systemTrust = !pinPublicKey && "-".equals(fingerprint);
        if (!systemTrust && !fingerprint.matches("[a-f0-9]{64}")) {
            throw new IllegalArgumentException("证书指纹格式无效");
        }
        try {
            SSLContext tls = SSLContext.getInstance("TLSv1.3");
            if (systemTrust) {
                tls.init(null, null, null);
            } else {
                byte[] pin = new byte[fingerprint.length() / 2];
                for (int index = 0; index < pin.length; index++) {
                    pin[index] = (byte) Integer.parseInt(fingerprint.substring(index * 2, index * 2 + 2), 16);
                }
                tls.init(null, new TrustManager[] { new PinnedCertificate(pin, pinPublicKey) }, null);
            }
            socketFactory = tls.getSocketFactory();
        } catch (GeneralSecurityException unsupported) {
            throw new IllegalStateException("此设备无法初始化 TLS 连接", unsupported);
        }
    }

    Reply send(URI url, String method, String bearer, String contentType, byte[] body,
            int timeout, int limit) throws IOException {
        return send(url, method, bearer, contentType, body, timeout, limit, null);
    }

    Reply send(URI url, String method, String bearer, String contentType, byte[] body,
            int timeout, int limit, String rememberDevice) throws IOException {
        if (cancelled) throw new IOException("连接已取消");
        HttpsURLConnection https = open(url, timeout);
        if (!connection.compareAndSet(null, https)) {
            throw new IOException("已有连接请求");
        }
        try {
            if (cancelled) throw new IOException("连接已取消");
            https.setRequestMethod(method);
            if (bearer != null && !bearer.isEmpty()) {
                https.setRequestProperty("Authorization", "Bearer " + bearer);
            }
            if (rememberDevice != null) https.setRequestProperty("X-Romate-Remember-Device", rememberDevice);
            if (body != null) {
                https.setRequestProperty("Content-Type", contentType);
                https.setDoOutput(true);
                https.setFixedLengthStreamingMode(body.length);
            }
            // HTTPS 握手使用系统主机名校验；配置了指纹时也必须匹配证书。
            https.connect();
            if (body != null) {
                try (var stream = https.getOutputStream()) {
                    stream.write(body);
                }
            }
            int status = https.getResponseCode();
            if (status < 200 || status >= 300 || status == 204) return new Reply(status, new byte[0]);
            try (var stream = https.getInputStream()) {
                var output = new ByteArrayOutputStream();
                byte[] buffer = new byte[4096];
                for (int count; (count = stream.read(buffer)) != -1;) {
                    if (output.size() + count > limit) throw new IOException("协商响应过长");
                    output.write(buffer, 0, count);
                }
                return new Reply(status, output.toByteArray());
            }
        } finally {
            connection.compareAndSet(https, null);
            https.disconnect();
        }
    }

    HttpsURLConnection open(URI url, int timeout) throws IOException {
        var https = (HttpsURLConnection) url.toURL().openConnection(Proxy.NO_PROXY);
        https.setSSLSocketFactory(socketFactory);
        https.setConnectTimeout(Math.min(6000, timeout));
        https.setReadTimeout(timeout);
        https.setInstanceFollowRedirects(false);
        https.setUseCaches(false);
        return https;
    }

    boolean cancelled() {
        return cancelled;
    }

    void cancel(Executor cleanup) {
        cancelled = true;
        HttpsURLConnection active = connection.get();
        if (active != null) cleanup.execute(active::disconnect);
    }

    private static final class PinnedCertificate implements X509TrustManager {
        private final byte[] expected;
        private final boolean pinPublicKey;

        PinnedCertificate(byte[] expected, boolean pinPublicKey) {
            this.expected = expected;
            this.pinPublicKey = pinPublicKey;
        }

        @Override
        public void checkServerTrusted(X509Certificate[] chain, String authType)
                throws CertificateException {
            if (chain == null || chain.length == 0) throw new CertificateException("Missing server certificate");
            X509Certificate leaf = chain[0];
            leaf.checkValidity();
            byte[] encoded = pinPublicKey ? leaf.getPublicKey().getEncoded() : leaf.getEncoded();
            if (encoded == null || !MessageDigest.isEqual(expected, SessionOffer.sha256(encoded))) {
                throw new CertificateException("Romate certificate fingerprint does not match");
            }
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
