package org.romate.probe;

import org.json.JSONArray;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.concurrent.Executor;

interface SessionOffer {
    static SessionOffer from(String invitation) {
        String value = invitation.trim();
        return value.matches("(?s)^romate2\\s.*") ? new WanOffer(value) : new LanOffer(value);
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

    String exchange(String sdp) throws Exception;

    void cancel(Executor cleanup);
}
