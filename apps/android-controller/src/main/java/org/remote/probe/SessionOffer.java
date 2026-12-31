package org.remote.probe;

import android.content.SharedPreferences;
import org.json.JSONArray;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.concurrent.Executor;

interface SessionOffer {
    static SessionOffer from(String invitation, SharedPreferences bindings) {
        // Normalize only the leading type of an older invitation. Its payload stays byte-for-byte intact.
        String value = invitation.trim().replaceFirst("^romate(?=(?:[123]|-view)\\s)", "remote");
        return value.matches("(?s)^remote(?:[23]|-view)\\s.*") ? new WanOffer(value, bindings) : new LanOffer(value);
    }

    static String confirmation(String sdp) {
        byte[] digest = sha256(sdp.getBytes(StandardCharsets.UTF_8));
        return String.format(Locale.ROOT, "%02x%02x%02x%02x", digest[0] & 255,
                digest[1] & 255, digest[2] & 255, digest[3] & 255);
    }

    static byte[] sha256(byte[] data) {
        try {
            return MessageDigest.getInstance("SHA-256").digest(data);
        } catch (java.security.NoSuchAlgorithmException impossible) {
            throw new AssertionError(impossible);
        }
    }

    default JSONArray iceServers() throws Exception {
        return new JSONArray();
    }

    default String comparisonCode(String sdp) {
        return confirmation(sdp);
    }

    default boolean pairing() {
        return false;
    }

    default boolean phoneView() {
        return false;
    }

    String exchange(String sdp) throws Exception;

    void cancel(Executor cleanup);
}
