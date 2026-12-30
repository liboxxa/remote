package org.romate.probe;

import java.net.InetAddress;
import java.util.Arrays;

public final class WakePacketTest {
    public static void main(String[] args) throws Exception {
        String card = "RW1-123456789-02123456789A-1028";
        var packet = WakePacket.build("123456789", card);
        if (packet == null || packet.length != 102) throw new AssertionError();
        for (int i = 0; i < 6; i++) if (packet[i] != -1) throw new AssertionError();
        for (int i = 0; i < 16; i++) if (!Arrays.equals(new byte[]{2,18,52,86,120,-102},
                Arrays.copyOfRange(packet, 6 + i*6, 12 + i*6))) throw new AssertionError();
        if (WakePacket.build("123456780", card) != null || WakePacket.build("123456789", card+"0") != null ||
                WakePacket.build("123456789", card.replace("1028", "1029")) != null) throw new AssertionError();
        if (!WakePacket.broadcast(InetAddress.getByName("192.168.3.17"), 23).getHostAddress().equals("192.168.3.255")
                || !WakePacket.broadcast(InetAddress.getByName("172.24.3.17"), 28).getHostAddress().equals("172.24.3.31")
                || WakePacket.broadcast(InetAddress.getByName("192.168.1.1"), 15) != null
                || WakePacket.broadcast(InetAddress.getByName("198.51.100.10"), 24) != null
                || WakePacket.broadcast(InetAddress.getByName("127.0.0.1"), 8) != null
                || WakePacket.broadcast(InetAddress.getByName("10.0.1.2"), 31) != null) throw new AssertionError();
        System.out.println("Android wake packet, card and local broadcast rules passed without sending packets.");
    }
}
