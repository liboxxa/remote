package org.romate.probe;

import android.content.Context;
import android.content.SharedPreferences;
import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;

import org.json.JSONObject;

import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.util.Arrays;
import java.util.Base64;
import java.util.Properties;

import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

final class AccountVault {
    private static final String ENTRY = "session";
    private static final String KEY = "romate-account-session-v1";
    private static final String TRANSFORM = "AES/GCM/NoPadding";
    private final SharedPreferences preferences;
    private final SharedPreferences windowsAccess;
    private final SharedPreferences wakeCards;

    AccountVault(Context context) {
        preferences = context.getSharedPreferences("account-vault-v1", Context.MODE_PRIVATE);
        windowsAccess = context.getSharedPreferences("windows-access-v1", Context.MODE_PRIVATE);
        wakeCards = context.getSharedPreferences("local-wake-cards-v1", Context.MODE_PRIVATE);
    }

    AccountClient load(Properties trial) {
        String sealed = preferences.getString(ENTRY, "");
        if (sealed.isEmpty()) return null;
        try {
            if (sealed.length() > 4096) throw new IllegalArgumentException("oversized session");
            byte[] box = Base64.getDecoder().decode(sealed);
            if (box.length < 29) throw new IllegalArgumentException("truncated session");
            var cipher = Cipher.getInstance(TRANSFORM);
            cipher.init(Cipher.DECRYPT_MODE, key(false), new GCMParameterSpec(128, box, 0, 12));
            byte[] plaintext = cipher.doFinal(box, 12, box.length - 12);
            try {
                var saved = new JSONObject(new String(plaintext, StandardCharsets.UTF_8));
                if (trial != null && saved.getString("origin").equals(trial.getProperty("previousOrigin")) &&
                        saved.getString("pin").equals(trial.getProperty("previousFingerprint"))) {
                    saved.put("origin", trial.getProperty("origin")).put("pin", trial.getProperty("fingerprint"));
                    var migrated = new AccountClient(saved);
                    // 保留原会话字段。续期之前 AccountClient 会主动清空内存中的短期登录令牌。
                    try { saveSession(saved); } catch (Exception unavailable) { /* 下次启动重试迁移。 */ }
                    return migrated;
                }
                return new AccountClient(saved);
            } finally {
                Arrays.fill(plaintext, (byte) 0);
            }
        } catch (Exception unavailable) {
            clear();
            return null;
        }
    }

    void save(AccountClient client) throws Exception {
        saveSession(client.savedSession());
    }

    private void saveSession(JSONObject session) throws Exception {
        var cipher = Cipher.getInstance(TRANSFORM);
        cipher.init(Cipher.ENCRYPT_MODE, key(true));
        byte[] plaintext = session.toString().getBytes(StandardCharsets.UTF_8);
        try {
            byte[] nonce = cipher.getIV();
            if (nonce.length != 12) throw new IllegalStateException("unsupported IV size");
            byte[] sealed = cipher.doFinal(plaintext);
            byte[] box = Arrays.copyOf(nonce, nonce.length + sealed.length);
            System.arraycopy(sealed, 0, box, nonce.length, sealed.length);
            if (!preferences.edit().putString(ENTRY, Base64.getEncoder().encodeToString(box)).commit()) {
                throw new java.io.IOException("account session could not be saved");
            }
        } finally {
            Arrays.fill(plaintext, (byte) 0);
        }
    }

    void clear() {
        preferences.edit().remove(ENTRY).apply();
    }

    byte[] rememberedAccess(String host) {
        String sealed = windowsAccess.getString(host, "");
        if (sealed.isEmpty()) return null;
        try {
            if (sealed.length() > 128) throw new IllegalArgumentException("oversized Windows access record");
            byte[] box = Base64.getDecoder().decode(sealed);
            var cipher = Cipher.getInstance(TRANSFORM);
            cipher.init(Cipher.DECRYPT_MODE, key(false), new GCMParameterSpec(128, box, 0, 12));
            cipher.updateAAD(accessIdentity(host));
            byte[] grant = cipher.doFinal(box, 12, box.length - 12);
            if (grant.length == 47) return grant;
            Arrays.fill(grant, (byte) 0);
        } catch (Exception unavailable) {
            // A missing or changed Keystore key invalidates this saved grant.
        }
        forgetRememberedAccess(host);
        return null;
    }

    void saveRememberedAccess(String host, String grant) throws Exception {
        var cipher = Cipher.getInstance(TRANSFORM);
        cipher.init(Cipher.ENCRYPT_MODE, key(true));
        cipher.updateAAD(accessIdentity(host));
        byte[] raw = grant.getBytes(StandardCharsets.US_ASCII);
        try {
            byte[] nonce = cipher.getIV();
            if (nonce.length != 12) throw new IllegalStateException("unsupported IV size");
            byte[] encrypted = cipher.doFinal(raw);
            byte[] box = Arrays.copyOf(nonce, nonce.length + encrypted.length);
            System.arraycopy(encrypted, 0, box, nonce.length, encrypted.length);
            if (!windowsAccess.edit().putString(host, Base64.getEncoder().encodeToString(box)).commit()) {
                throw new java.io.IOException("Windows access could not be saved");
            }
        } finally {
            Arrays.fill(raw, (byte) 0);
        }
    }

    void forgetRememberedAccess(String host) {
        windowsAccess.edit().remove(host).apply();
    }

    void forgetWakeCard(String device) {
        wakeCards.edit().remove(device).apply();
    }

    String loadWakeCard(String device) {
        try {
            String saved = wakeCards.getString(device, "");
            if (saved.length() != 80) return "";
            byte[] box = Base64.getDecoder().decode(saved);
            if (box.length != 59) return "";
            var cipher = Cipher.getInstance(TRANSFORM);
            cipher.init(Cipher.DECRYPT_MODE, key(false), new GCMParameterSpec(128, box, 0, 12));
            cipher.updateAAD(("romate-wake/1\n" + device).getBytes(StandardCharsets.UTF_8));
            return new String(cipher.doFinal(box, 12, 47), StandardCharsets.US_ASCII);
        } catch (Exception unavailable) { return ""; }
    }

    void saveWakeCard(String device, String value) throws Exception {
        if (value.length() != 31 || (!wakeCards.contains(device) && wakeCards.getAll().size() >= 128))
            throw new java.io.IOException("invalid wake card or storage limit");
        var cipher = Cipher.getInstance(TRANSFORM);
        cipher.init(Cipher.ENCRYPT_MODE, key(true));
        cipher.updateAAD(("romate-wake/1\n" + device).getBytes(StandardCharsets.UTF_8));
        byte[] sealed = cipher.doFinal(value.getBytes(StandardCharsets.US_ASCII));
        if (cipher.getIV().length != 12 || sealed.length != 47) throw new java.io.IOException("unexpected storage format");
        byte[] box = Arrays.copyOf(cipher.getIV(), 59);
        System.arraycopy(sealed, 0, box, 12, 47);
        if (!wakeCards.edit().putString(device, Base64.getEncoder().encodeToString(box)).commit())
            throw new java.io.IOException("wake card could not be saved");
    }

    private static byte[] accessIdentity(String host) {
        if (!host.matches("[0-9a-f]{64}")) throw new IllegalArgumentException("invalid Windows identity");
        return ("romate-windows-access/1\n" + host).getBytes(StandardCharsets.US_ASCII);
    }

    private static synchronized SecretKey key(boolean create) throws Exception {
        var store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        var current = store.getKey(KEY, null);
        if (current instanceof SecretKey secret) return secret;
        if (!create) throw new IllegalStateException("missing account key");
        var generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore");
        generator.init(new KeyGenParameterSpec.Builder(KEY,
                KeyProperties.PURPOSE_ENCRYPT | KeyProperties.PURPOSE_DECRYPT)
                .setKeySize(256).setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build());
        return generator.generateKey();
    }
}
