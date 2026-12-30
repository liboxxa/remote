package org.romate.probe;

import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.UnknownHostException;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.Arrays;
import java.util.Locale;

final class WakePacket {
    private WakePacket() {}

    static byte[] build(String code, String value) {
        if (code == null || value == null || value.length() != 31 ||
                !value.matches("RW1-[1-9][0-9]{8}-[0-9A-F]{12}-[0-9A-F]{4}") ||
                !value.substring(4, 13).equals(code)) return null;
        try {
            // Detect transcription errors. The card conveys no control rights.
            byte[] check = MessageDigest.getInstance("SHA-256").digest(
                    value.substring(0, 26).getBytes(StandardCharsets.US_ASCII));
            if (!String.format(Locale.ROOT, "%02X%02X", check[0], check[1]).equals(value.substring(27))) return null;
        } catch (NoSuchAlgorithmException unavailable) {
            return null;
        }
        var mac = new byte[6];
        for (int i = 0; i < 6; i++) mac[i] = (byte) Integer.parseInt(value.substring(14 + 2*i, 16 + 2*i), 16);
        if ((mac[0] & 1) != 0 || Arrays.equals(mac, new byte[6])) return null;
        byte[] bytes = new byte[102];
        Arrays.fill(bytes, 0, 6, (byte) 0xff);
        for (int i = 0; i < 16; ++i) System.arraycopy(mac, 0, bytes, 6 + 6*i, 6);
        return bytes;
    }

    static InetAddress broadcast(InetAddress source, int bits) throws UnknownHostException {
        if (!(source instanceof Inet4Address) || !source.isSiteLocalAddress() || bits > 30) return null;
        byte[] ip = source.getAddress();
        if (bits < (ip[0] == 10 ? 8 : (ip[0] & 255) == 172 ? 12 : 16)) return null;
        for (int bit = bits; bit < 32; bit++) ip[bit / 8] |= (byte) (128 >> (bit % 8));
        return InetAddress.getByAddress(ip);
    }
}
