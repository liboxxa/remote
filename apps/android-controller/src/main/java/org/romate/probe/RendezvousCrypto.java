package org.romate.probe;

import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.util.Arrays;
import java.util.Base64;

import javax.crypto.Cipher;
import javax.crypto.Mac;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

final class RendezvousCrypto {
    static final int MAX_SDP = 48 * 1024;
    static final int MAX_BOX = MAX_SDP + 28;
    private static final int NONCE_BYTES = 12;
    private static final SecureRandom RANDOM = new SecureRandom();
    private final String id;
    private final byte[] seed;

    RendezvousCrypto(String id, byte[] seed) {
        this.id = id;
        this.seed = seed.clone();
    }

    private byte[] key(String label) throws GeneralSecurityException {
        return deriveKey(seed, id.getBytes(StandardCharsets.UTF_8), "romate2/" + label);
    }

    static byte[] deriveKey(byte[] input, byte[] salt, String info) throws GeneralSecurityException {
        var mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(salt, "HmacSHA256"));
        byte[] prk = mac.doFinal(input);
        mac.init(new SecretKeySpec(prk, "HmacSHA256"));
        Arrays.fill(prk, (byte) 0);
        mac.update(info.getBytes(StandardCharsets.UTF_8));
        mac.update((byte) 1);
        return mac.doFinal();
    }

    String guestToken() throws GeneralSecurityException {
        return Base64.getUrlEncoder().withoutPadding().encodeToString(key("guest"));
    }

    byte[] seal(String type, String sdp) throws GeneralSecurityException {
        byte[] plain = sdp.getBytes(StandardCharsets.UTF_8);
        if (plain.length == 0 || plain.length > MAX_SDP) {
            throw new GeneralSecurityException("SDP 长度无效");
        }
        byte[] nonce = new byte[NONCE_BYTES];
        RANDOM.nextBytes(nonce);
        byte[] body = cipher(Cipher.ENCRYPT_MODE, type, nonce).doFinal(plain);
        byte[] box = Arrays.copyOf(nonce, nonce.length + body.length);
        System.arraycopy(body, 0, box, nonce.length, body.length);
        return box;
    }

    String open(String type, byte[] box) throws GeneralSecurityException {
        if (box.length <= 28 || box.length > MAX_BOX) {
            throw new GeneralSecurityException("加密 SDP 长度无效");
        }
        byte[] nonce = Arrays.copyOf(box, NONCE_BYTES);
        byte[] plain = cipher(Cipher.DECRYPT_MODE, type, nonce)
                .doFinal(box, NONCE_BYTES, box.length - NONCE_BYTES);
        return new String(plain, StandardCharsets.UTF_8);
    }

    private Cipher cipher(int mode, String type, byte[] nonce) throws GeneralSecurityException {
        var cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(mode, new SecretKeySpec(key(type), "AES"), new GCMParameterSpec(128, nonce));
        cipher.updateAAD(("romate2/" + id + "/" + type).getBytes(StandardCharsets.UTF_8));
        return cipher;
    }
}
