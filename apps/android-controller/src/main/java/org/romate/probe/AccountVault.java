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

import javax.crypto.Cipher;
import javax.crypto.KeyGenerator;
import javax.crypto.SecretKey;
import javax.crypto.spec.GCMParameterSpec;

final class AccountVault {
    private static final String ENTRY = "session";
    private static final String KEY = "romate-account-session-v1";
    private static final String TRANSFORM = "AES/GCM/NoPadding";
    private final SharedPreferences preferences;

    AccountVault(Context context) {
        preferences = context.getSharedPreferences("account-vault-v1", Context.MODE_PRIVATE);
    }

    AccountClient load() {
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
                return new AccountClient(new JSONObject(new String(plaintext, StandardCharsets.UTF_8)));
            } finally {
                Arrays.fill(plaintext, (byte) 0);
            }
        } catch (Exception unavailable) {
            clear();
            return null;
        }
    }

    void save(AccountClient client) throws Exception {
        var cipher = Cipher.getInstance(TRANSFORM);
        cipher.init(Cipher.ENCRYPT_MODE, key(true));
        byte[] plaintext = client.savedSession().toString().getBytes(StandardCharsets.UTF_8);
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
