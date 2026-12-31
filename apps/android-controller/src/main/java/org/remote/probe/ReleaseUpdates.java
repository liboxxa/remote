package org.remote.probe;

import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageInstaller;
import android.content.pm.PackageManager;
import android.os.Build;
import android.os.SystemClock;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileInputStream;
import java.io.FileNotFoundException;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.math.BigInteger;
import java.net.URI;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.DigestOutputStream;
import java.security.KeyFactory;
import java.security.MessageDigest;
import java.security.Signature;
import java.security.spec.RSAPublicKeySpec;
import java.util.Arrays;
import java.util.Base64;

final class ReleaseUpdates {
    private static final int MANIFEST_LIMIT = 28 * 1024;
    private static final int PACKAGE_LIMIT = 128 * 1024 * 1024;
    private final Context app;
    private final PackageInfo installed;
    private final URI directory;
    private final byte[] modulus;
    private final SignalHttp http;

    record Release(String version, int code, String notes, String digest, int size) { }

    ReleaseUpdates(Context context) throws Exception {
        app = context.getApplicationContext();
        installed = app.getPackageManager().getPackageInfo(app.getPackageName(), PackageManager.GET_SIGNING_CERTIFICATES);
        JSONObject config;
        try (var input = app.getAssets().open("remote-update.json")) {
            var output = new ByteArrayOutputStream();
            transfer(input, output, 4096, 1000);
            config = new JSONObject(output.toString(StandardCharsets.UTF_8.name()));
        } catch (FileNotFoundException missing) {
            directory = null;
            modulus = null;
            http = null;
            return;
        }
        directory = URI.create(config.getString("base"));
        modulus = Base64.getDecoder().decode(config.getString("modulus"));
        String pin = config.getString("pin");
        if (directory.toASCIIString().length() > 512 || !"https".equals(directory.getScheme()) ||
                directory.getHost() == null || directory.getPort() == 0 || directory.getPort() > 65535 ||
                directory.getRawUserInfo() != null || directory.getRawQuery() != null || directory.getRawFragment() != null ||
                !directory.getRawPath().endsWith("/") || modulus.length != 384 ||
                (modulus[0] & 128) == 0 || (modulus[383] & 1) == 0) {
            throw new IOException("更新服务配置无效");
        }
        String publicKeyPrefix = "spki-sha256:";
        boolean pinPublicKey = pin.startsWith(publicKeyPrefix);
        if (pinPublicKey) pin = pin.substring(publicKeyPrefix.length());
        if (!pinPublicKey && pin.isEmpty()) pin = "-";
        http = new SignalHttp(pin, pinPublicKey);
    }

    String installedVersion() { return installed.versionName; }

    boolean configured() { return directory != null; }

    boolean isNewer(Release release) {
        return release != null && release.code() > installed.getLongVersionCode() &&
                (installedVersion() == null || installedVersion().endsWith("-probe") ||
                        versionOrder(release.version()) > versionOrder(installedVersion()));
    }

    Release check() throws Exception {
        var response = http.send(directory.resolve("latest.rmu"), "GET", null, null, null, 10000, MANIFEST_LIMIT);
        if (response.status != 200) throw new IOException("更新服务没有返回可用内容");
        return parse(response.body, modulus);
    }

    private static Release parse(byte[] envelope, byte[] key) throws Exception {
        if (envelope.length <= 513 || envelope.length > MANIFEST_LIMIT || envelope[512] != '\n')
            throw new IOException("版本清单格式无效");
        byte[] signature = Base64.getDecoder().decode(new String(envelope, 0, 512, StandardCharsets.US_ASCII));
        var rsa = KeyFactory.getInstance("RSA").generatePublic(new RSAPublicKeySpec(new BigInteger(1, key),
                BigInteger.valueOf(65537)));
        var verifier = Signature.getInstance("SHA256withRSA");
        verifier.initVerify(rsa);
        verifier.update(envelope, 513, envelope.length - 513);
        if (!verifier.verify(signature)) throw new IOException("无法验证发布签名");
        var json = new JSONObject(StandardCharsets.UTF_8.newDecoder()
                .decode(ByteBuffer.wrap(envelope, 513, envelope.length - 513)).toString());
        if (integer(json, "schema") != 1) throw new IOException("不支持此版本清单");
        String version = json.getString("version");
        versionOrder(version);
        int code = integer(json, "androidCode");
        String notes = json.getString("notes");
        JSONObject files = json.getJSONObject("android");
        int size = integer(files, "size");
        String digest = files.getString("sha256");
        if (code < 1 || code > 2100000000 || notes.indexOf('\0') >= 0 || notes.getBytes(StandardCharsets.UTF_8).length > 4096 ||
                size < 1 || size > PACKAGE_LIMIT || !digest.matches("[a-f0-9]{64}"))
            throw new IOException("更新文件描述无效");
        return new Release(version, code, notes, digest, size);
    }

    private static int integer(JSONObject json, String field) throws Exception {
        Object value = json.get(field);
        if (!(value instanceof Integer)) throw new IOException("版本清单字段无效");
        return (Integer) value;
    }

    private static long versionOrder(String version) {
        if (!version.matches("(0|[1-9][0-9]{0,2})\\.(0|[1-9][0-9]{0,2})\\.(0|[1-9][0-9]{0,4})"))
            throw new IllegalArgumentException("版本号无效");
        String[] parts = version.split("\\.");
        long major = Integer.parseInt(parts[0]);
        long minor = Integer.parseInt(parts[1]);
        int build = Integer.parseInt(parts[2]);
        if (major > 255 || minor > 255 || build > 65535) throw new IllegalArgumentException("版本号超出范围");
        return major * 16777216 + minor * 65536 + build;
    }

    File download(Release release) throws Exception {
        if (!isNewer(release)) throw new IOException("仅可安装较新的版本");
        File file = File.createTempFile("remote-update-", ".apk", app.getCacheDir());
        boolean verified = false;
        try {
            var connection = http.open(directory.resolve("Remote-" + release.version() + "-Android.apk"), 10000);
            try {
                if (connection.getResponseCode() != 200 ||
                        (connection.getContentLengthLong() >= 0 && connection.getContentLengthLong() != release.size()))
                    throw new IOException("更新文件长度不符");
                var hash = MessageDigest.getInstance("SHA-256");
                try (var input = connection.getInputStream();
                     var output = new DigestOutputStream(new FileOutputStream(file), hash)) {
                    if (transfer(input, output, release.size(), 300000) != release.size())
                        throw new IOException("更新文件不完整");
                }
                byte[] expected = new byte[32];
                for (int index = 0; index < expected.length; index++)
                    expected[index] = (byte) Integer.parseInt(release.digest().substring(index * 2, index * 2 + 2), 16);
                if (!MessageDigest.isEqual(expected, hash.digest())) throw new IOException("更新文件校验失败");
            } finally {
                connection.disconnect();
            }
            var archive = app.getPackageManager().getPackageArchiveInfo(file.getPath(), PackageManager.GET_SIGNING_CERTIFICATES);
            if (archive == null || !app.getPackageName().equals(archive.packageName) ||
                    archive.getLongVersionCode() != release.code() || !release.version().equals(archive.versionName) ||
                    archive.signingInfo == null || installed.signingInfo == null ||
                    !Arrays.equals(archive.signingInfo.getApkContentsSigners(), installed.signingInfo.getApkContentsSigners()))
                throw new IOException("更新安装包的应用、版本或证书不符");
            verified = true;
            return file;
        } finally {
            if (!verified) file.delete();
        }
    }

    void install(File packageFile) throws IOException {
        var installer = app.getPackageManager().getPackageInstaller();
        var params = new PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL);
        params.setAppPackageName(app.getPackageName());
        params.setSize(packageFile.length());
        if (Build.VERSION.SDK_INT >= 31) params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_REQUIRED);
        int id = installer.createSession(params);
        boolean committed = false;
        try (var session = installer.openSession(id)) {
            try (var input = new FileInputStream(packageFile);
                 var output = session.openWrite("base.apk", 0, packageFile.length())) {
                if (transfer(input, output, PACKAGE_LIMIT, 30000) != packageFile.length())
                    throw new IOException("无法暂存更新安装包");
                session.fsync(output);
            }
            var callback = new Intent(app, UpdateInstallReceiver.class);
            var result = PendingIntent.getBroadcast(app, id, callback, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_MUTABLE);
            session.commit(result.getIntentSender());
            committed = true;
        } finally {
            if (!committed) installer.abandonSession(id);
        }
    }

    private static int transfer(InputStream input, OutputStream output, int limit, long timeout) throws IOException {
        long started = SystemClock.elapsedRealtime();
        byte[] buffer = new byte[32768];
        int size = 0;
        for (int count; (count = input.read(buffer)) != -1;) {
            if (count > limit - size || SystemClock.elapsedRealtime() - started > timeout)
                throw new IOException("更新内容过长或下载超时");
            output.write(buffer, 0, count);
            size += count;
        }
        return size;
    }
}
