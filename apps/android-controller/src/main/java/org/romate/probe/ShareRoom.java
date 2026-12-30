package org.romate.probe;

import android.content.Context;
import android.os.SystemClock;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import org.json.JSONObject;

import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.security.SecureRandom;
import java.util.Arrays;
import java.util.Base64;
import java.util.Properties;
import java.util.concurrent.TimeUnit;

import javax.crypto.KeyGenerator;
import javax.crypto.Mac;
import javax.crypto.SecretKey;

// A single outbound invitation, bound to this build's pinned signaling
// origin. No device directory, saved access or password can start capture.
final class ShareRoom {
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final Base64.Encoder B64 = Base64.getUrlEncoder().withoutPadding();
    private static final String ALIAS = "romate-phone-share-v1";
    private final SignalHttp http;
    private final URI origin, path;
    private final String pin, host, room;
    private final byte[] seed = random(32);
    private final RendezvousCrypto crypto;
    private volatile String proposal;
    private volatile long expires;

    ShareRoom(Context context) throws Exception {
        Properties properties = new Properties();
        try (var file = context.getAssets().open("romate-signal.properties")) {
            properties.load(file);
        }
        origin = SignalHttp.origin(properties.getProperty("origin"));
        pin = properties.getProperty("fingerprint");
        if (!pin.matches("[a-f0-9]{64}")) throw new IOException("missing channel");
        http = new SignalHttp(pin);
        host = B64.encodeToString(random(32));
        room = B64.encodeToString(random(16));
        path = origin.resolve("/v1/rendezvous/" + room + "/");
        crypto = new RendezvousCrypto(room, seed);
    }

    private static byte[] random(int length) {
        byte[] bytes = new byte[length];
        RANDOM.nextBytes(bytes);
        return bytes;
    }

    // Derive the installation credential from a non-exportable Keystore key.
    // This prevents a new server enrollment on every invitation.
    private String installation() throws Exception {
        var store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        if (!store.containsAlias(ALIAS)) {
            var generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_HMAC_SHA256, "AndroidKeyStore");
            generator.init(new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_SIGN)
                    .setDigests(KeyProperties.DIGEST_SHA256).build());
            generator.generateKey();
        }
        var mac = Mac.getInstance("HmacSHA256");
        mac.init((SecretKey) store.getKey(ALIAS, null));
        String channel = origin + "/" + pin;
        byte[] id = mac.doFinal(("romate/share-id/" + channel).getBytes(StandardCharsets.UTF_8));
        byte[] key = mac.doFinal(("romate/share-enrollment/" + channel).getBytes(StandardCharsets.UTF_8));
        try {
            return B64.encodeToString(Arrays.copyOf(id, 16)) + "." + B64.encodeToString(key);
        } finally {
            Arrays.fill(key, (byte) 0);
        }
    }

    void register() throws Exception {
        String installation = installation();
        var enrolled = http.send(origin.resolve("/v1/host/enroll"), "PUT", installation, null, null, 9000, 64);
        if (enrolled.status != 204) throw new IOException("registration failed");
        byte[] body = new JSONObject().put("host", host).put("guest", crypto.guestToken())
                .toString().getBytes(StandardCharsets.UTF_8);
        expires = SystemClock.elapsedRealtime() + 170000;
        var registered = http.send(path.resolve("/v1/rendezvous/" + room), "PUT", installation,
                "application/json", body, 9000, 64);
        if (registered.status != 201) throw new IOException("invitation failed");
    }

    boolean current() { return !http.cancelled() && SystemClock.elapsedRealtime() < expires; }

    String invitation() {
        if (!current() || proposal != null) return null;
        return "romate-view " + origin + " " + room + " " + B64.encodeToString(seed) + " " + pin;
    }

    private SignalHttp.Reply exchange(String route, byte[] packet, int limit, int seconds) throws Exception {
        long remaining = expires - SystemClock.elapsedRealtime();
        if (remaining <= 0) throw new IOException("invitation expired");
        return http.exchange(path.resolve(route), host, packet, limit,
                Math.min(TimeUnit.SECONDS.toNanos(seconds), TimeUnit.MILLISECONDS.toNanos(remaining)));
    }

    String waitForViewer() throws Exception {
        while (current()) {
            var response = exchange("offer", null, RendezvousCrypto.MAX_BOX, 16);
            if (response.status == 204) continue;
            if (response.status != 200 || !current()) break;
            String sdp = crypto.open("offer", response.body);
            if (!sdp.startsWith("v=0") || sdp.length() > RendezvousCrypto.MAX_SDP) break;
            proposal = sdp;
            Arrays.fill(seed, (byte) 0);
            return SessionOffer.confirmation(sdp);
        }
        throw new IOException("invitation expired");
    }

    void answer(long handle) throws Exception {
        if (!current() || proposal == null) throw new IOException("no confirmed viewer");
        var ice = exchange("ice", null, 8192, 8);
        if (ice.status != 200) throw new IOException("no ICE configuration");
        byte[] servers = new JSONObject(ice.utf8()).getJSONArray("iceServers").toString().getBytes(StandardCharsets.UTF_8);
        byte[] response = ShareTransport.answer(handle, servers, proposal.getBytes(StandardCharsets.UTF_8));
        if (response == null || !current()) throw new IOException("negotiation failed");
        publish(new String(response, StandardCharsets.UTF_8));
    }

    private void publish(String answer) throws Exception {
        var result = exchange("answer", crypto.seal("answer", answer), 64, 9);
        if (result.status != 204) throw new IOException("could not deliver answer");
    }

    void decline() {
        if (proposal == null || !current()) {
            cancel();
            return;
        }
        new Thread(() -> {
            try { publish("ROMATE2:DECLINED"); }
            catch (Exception ignored) { /* Room expiry still prevents reuse. */ }
            finally { cancel(); }
        }, "share-decline").start();
    }

    void cancel() {
        http.cancel(task -> new Thread(task, "share-cancel").start());
        Arrays.fill(seed, (byte) 0);
    }
}
