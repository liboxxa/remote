package org.remote.probe;

import android.content.SharedPreferences;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.security.KeyPairGenerator;
import java.security.SecureRandom;
import java.security.spec.ECGenParameterSpec;
import java.util.Arrays;
import java.util.Base64;

import javax.crypto.Cipher;
import javax.crypto.KeyAgreement;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;

final class DirectoryInvite implements AutoCloseable {
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final Base64.Encoder ENCODE = Base64.getUrlEncoder().withoutPadding();
    private static final String MODE = "bound";
    private static final String LABEL = "romate-directory-seed/1";
    private static final String PASSWORD_MODE = "\npassword/1";
    private static final int PASSWORD_BYTES = 128;
    final String room;
    final String proof;
    private final String host;
    private final boolean pairing;
    private final byte[] seed;

    private DirectoryInvite(String room, String host, byte[] seed, String proof, boolean pairing) {
        this.room = room;
        this.host = host;
        this.seed = seed;
        this.proof = proof;
        this.pairing = pairing;
    }

    static boolean offersPassword(String registered, String lease, String proof, SharedPreferences bindings, boolean automatic)
            throws Exception {
        return publication(registered, lease, proof, bindings, DeviceProof.load(), automatic).password();
    }

    private record Publication(String host, String key, boolean password, boolean pairing) { }

    private static Publication publication(String registered, String lease, String publication,
                                           SharedPreferences bindings, DeviceProof device, boolean automatic) throws Exception {
        if (!registered.matches("[A-Za-z0-9_-]{22}") || !lease.matches("[A-Za-z0-9_-]{22}")
                || publication.length() > 768) {
            throw new IOException("在线设备信息无效，请刷新列表");
        }
        String host = DeviceProof.sender(publication);
        boolean pairing = !device.id.equals(bindings.getString(host, ""));
        String recipient = DeviceProof.verifySigned(publication, "directory-key", MODE, lease, host, registered);
        boolean password = recipient.endsWith(PASSWORD_MODE);
        String key = password ? recipient.substring(0, recipient.length() - PASSWORD_MODE.length()) : recipient;
        if (!key.matches("[A-Za-z0-9_-]{122}")) throw new IOException("Windows 临时密钥无效");
        return new Publication(host, key, password && (!pairing || automatic), pairing);
    }

    static DirectoryInvite create(String registered, String lease, String proof, SharedPreferences bindings,
                                  byte[] password, boolean automatic) throws Exception {
        var device = DeviceProof.load();
        var publication = publication(registered, lease, proof, bindings, device, automatic);
        if (password != null && !publication.password()) {
            throw new IOException("设备连接设置已变更，请重新选择设备");
        }
        if (password != null && (password.length < 12 || password.length > PASSWORD_BYTES)) {
            throw new IOException("设备密码长度无效");
        }
        String host = publication.host();
        var generator = KeyPairGenerator.getInstance("EC");
        generator.initialize(new ECGenParameterSpec("secp256r1"));
        var ephemeral = generator.generateKeyPair();
        var agreement = KeyAgreement.getInstance("ECDH");
        agreement.init(ephemeral.getPrivate());
        agreement.doPhase(DeviceProof.p256Key(Base64.getUrlDecoder().decode(publication.key())), true);
        String room = ENCODE.encodeToString(random(16));
        byte[] digest = SessionOffer.sha256(
                String.join("\n", LABEL, lease, room, host, device.id).getBytes(StandardCharsets.UTF_8));
        byte[] shared = agreement.generateSecret();
        byte[] key;
        try {
            key = RendezvousCrypto.deriveKey(shared, digest, LABEL);
        } finally {
            Arrays.fill(shared, (byte) 0);
        }
        var cipher = Cipher.getInstance("AES/GCM/NoPadding");
        byte[] nonce = random(12);
        try {
            cipher.init(Cipher.ENCRYPT_MODE, new SecretKeySpec(key, "AES"), new GCMParameterSpec(128, nonce));
        } finally {
            Arrays.fill(key, (byte) 0);
        }
        cipher.updateAAD(digest);
        byte[] seed = random(32);
        byte[] message = password == null ? seed : Arrays.copyOf(seed, seed.length + 1 + PASSWORD_BYTES);
        try {
            if (password != null) {
                message[seed.length] = (byte) password.length;
                System.arraycopy(password, 0, message, seed.length + 1, password.length);
            }
            byte[] encrypted = cipher.doFinal(message);
            byte[] box = Arrays.copyOf(nonce, nonce.length + encrypted.length);
            System.arraycopy(encrypted, 0, box, nonce.length, encrypted.length);
            String envelope = ENCODE.encodeToString(ephemeral.getPublic().getEncoded()) + "\n" + ENCODE.encodeToString(box);
            String kind = publication.pairing() ? "directory-pair" : "directory-request";
            return new DirectoryInvite(room, host, seed, device.sign(kind, MODE, room, host, envelope), publication.pairing());
        } catch (Exception failure) {
            Arrays.fill(seed, (byte) 0);
            throw failure;
        } finally {
            if (message != seed) Arrays.fill(message, (byte) 0);
        }
    }

    String invitation(String origin, String pin) {
        return String.join(" ", "remote3", origin, room, ENCODE.encodeToString(seed), pin, host, pairing ? "pair" : MODE);
    }

    private static byte[] random(int length) {
        byte[] value = new byte[length];
        RANDOM.nextBytes(value);
        return value;
    }

    @Override
    public void close() {
        Arrays.fill(seed, (byte) 0);
    }
}
