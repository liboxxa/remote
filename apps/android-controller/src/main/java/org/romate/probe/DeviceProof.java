package org.romate.probe;

import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;

import java.nio.charset.StandardCharsets;
import java.security.AlgorithmParameters;
import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.KeyPairGenerator;
import java.security.KeyStore;
import java.security.Signature;
import java.security.interfaces.ECPublicKey;
import java.security.spec.ECGenParameterSpec;
import java.security.spec.ECParameterSpec;
import java.security.spec.X509EncodedKeySpec;
import java.util.Base64;

final class DeviceProof {
    private static final String ALIAS = "romate-device-v1";
    private static final Base64.Encoder ENCODER = Base64.getUrlEncoder().withoutPadding();
    private final KeyStore.PrivateKeyEntry entry;
    final String id;

    private DeviceProof(KeyStore.PrivateKeyEntry entry) {
        this.entry = entry;
        id = digest(entry.getCertificate().getPublicKey().getEncoded());
    }

    static synchronized DeviceProof load() throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        if (!store.containsAlias(ALIAS)) {
            var generator = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore");
            generator.initialize(new KeyGenParameterSpec.Builder(ALIAS, KeyProperties.PURPOSE_SIGN)
                    .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1"))
                    .setDigests(KeyProperties.DIGEST_SHA256)
                    .build());
            generator.generateKeyPair();
        }
        return new DeviceProof((KeyStore.PrivateKeyEntry) store.getEntry(ALIAS, null));
    }

    static String digest(byte[] data) {
        return hex(SessionOffer.sha256(data));
    }

    static byte[] transcript(String kind, String mode, String room, String sender, String recipient, String sdp) {
        return String.join("\n", "romate-device/1", kind, mode, room, sender, recipient,
                digest(sdp.getBytes(StandardCharsets.UTF_8))).getBytes(StandardCharsets.UTF_8);
    }

    static String hex(byte[] data) {
        final String alphabet = "0123456789abcdef";
        var result = new StringBuilder(data.length * 2);
        for (byte value : data) {
            result.append(alphabet.charAt((value & 255) >>> 4)).append(alphabet.charAt(value & 15));
        }
        return result.toString();
    }

    String sign(String mode, String room, String host, String sdp) throws GeneralSecurityException {
        return sign("offer", mode, room, host, sdp);
    }

    String sign(String kind, String mode, String room, String peer, String body) throws GeneralSecurityException {
        var signature = Signature.getInstance("SHA256withECDSA");
        signature.initSign(entry.getPrivateKey());
        signature.update(transcript(kind, mode, room, id, peer, body));
        return ENCODER.encodeToString(entry.getCertificate().getPublicKey().getEncoded())
                + "\n" + ENCODER.encodeToString(signature.sign()) + "\n" + body;
    }

    String verify(String packet, String mode, String room, String host, String offer) throws Exception {
        return verifySigned(packet, "answer/" + digest(offer.getBytes(StandardCharsets.UTF_8)), mode, room, host, id);
    }

    static String sender(String packet) throws GeneralSecurityException {
        int delimiter = packet.indexOf('\n');
        if (delimiter != 122 || !packet.substring(0, delimiter).matches("[A-Za-z0-9_-]{122}")) {
            throw new GeneralSecurityException("Windows 设备证明格式无效");
        }
        return digest(Base64.getUrlDecoder().decode(packet.substring(0, delimiter)));
    }

    static String verifySigned(String packet, String kind, String mode, String room, String host, String peer)
            throws Exception {
        String[] fields = packet.split("\n", 3);
        if (fields.length != 3 || !fields[0].matches("[A-Za-z0-9_-]{122}")
                || !fields[1].matches("[A-Za-z0-9_-]{1,96}") || fields[2].isEmpty()) {
            throw new GeneralSecurityException("Windows 设备证明格式无效");
        }
        byte[] publicKey = Base64.getUrlDecoder().decode(fields[0]);
        if (!host.equals(digest(publicKey))) {
            throw new GeneralSecurityException("Windows 设备身份与邀请不匹配");
        }
        ECPublicKey key = p256Key(publicKey);
        var signature = Signature.getInstance("SHA256withECDSA");
        signature.initVerify(key);
        signature.update(transcript(kind, mode, room, host, peer, fields[2]));
        if (!signature.verify(Base64.getUrlDecoder().decode(fields[1]))) {
            throw new GeneralSecurityException("Windows 设备身份验证失败");
        }
        return fields[2];
    }

    static ECPublicKey p256Key(byte[] publicKey) throws Exception {
        var key = (ECPublicKey) KeyFactory.getInstance("EC").generatePublic(new X509EncodedKeySpec(publicKey));
        var parameters = AlgorithmParameters.getInstance("EC");
        parameters.init(new ECGenParameterSpec("secp256r1"));
        ECParameterSpec p256 = parameters.getParameterSpec(ECParameterSpec.class);
        if (!key.getParams().getCurve().equals(p256.getCurve())
                || !key.getParams().getGenerator().equals(p256.getGenerator())
                || !key.getParams().getOrder().equals(p256.getOrder())
                || key.getParams().getCofactor() != p256.getCofactor()) {
            throw new GeneralSecurityException("Windows 设备密钥必须使用 P-256");
        }
        return key;
    }
}
