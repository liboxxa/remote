package org.remote.probe;

import java.io.ByteArrayOutputStream;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.zip.CRC32;

// A layout has no actions, scripts, timestamps, device identifiers or credentials.
// Touch and gamepad buttons can only hold a supported key and optional modifiers.
final class KeyLayout {
    static final int MAX = 12;
    static final int CTRL = 1, ALT = 2, SHIFT = 4;
    static final LinkedHashMap<Integer, String> KEYS = new LinkedHashMap<>();
    static {
        KEYS.put(32, "空格"); KEYS.put(13, "回车"); KEYS.put(27, "Esc"); KEYS.put(9, "Tab");
        KEYS.put(160, "Shift"); KEYS.put(162, "Ctrl"); KEYS.put(164, "Alt");
        for (int i = 'A'; i <= 'Z'; i++) KEYS.put(i, Character.toString((char) i));
        for (int i = '0'; i <= '9'; i++) KEYS.put(i, Character.toString((char) i));
        for (int i = 1; i <= 12; i++) KEYS.put(111 + i, "F" + i);
        KEYS.put(37, "←"); KEYS.put(38, "↑"); KEYS.put(39, "→"); KEYS.put(40, "↓");
        KEYS.put(8, "退格"); KEYS.put(46, "Del"); KEYS.put(36, "Home"); KEYS.put(35, "End");
        KEYS.put(33, "上页"); KEYS.put(34, "下页");
    }
    static final String[] BUTTONS = { "A", "B", "X", "Y", "L1", "R1", "L2", "R2", "Select", "Start", "L3", "R3" };

    static final class Button {
        int key, modifiers, x, y;
        Button(int key, int modifiers, int x, int y) {
            if (!KEYS.containsKey(key) || modifiers < 0 || modifiers > 7 || !coordinate(x) || !coordinate(y))
                throw new IllegalArgumentException();
            this.key = key;
            this.modifiers = modifiers;
            this.x = x; this.y = y;
        }

        String label() {
            return ((modifiers & CTRL) != 0 ? "Ctrl+" : "") +
                    ((modifiers & ALT) != 0 ? "Alt+" : "") +
                    ((modifiers & SHIFT) != 0 ? "Shift+" : "") + KEYS.get(key);
        }
    }

    final List<Button> keys = new ArrayList<>();
    int x = 19, y = 72, alpha = 76, scale = 100;
    boolean free, arrows, stick = true;

    static KeyLayout defaults(int slot) {
        KeyLayout result = new KeyLayout();
        result.arrows = slot == 1;
        result.stick = slot != 2;
        result.keys.add(new Button(slot == 2 ? 'C' : 32, slot == 2 ? CTRL : 0, 80, 83));
        result.keys.add(new Button(slot == 2 ? 'V' : 'E', slot == 2 ? CTRL : 0, 91, 69));
        result.keys.add(new Button(slot == 2 ? 'Z' : 'F', slot == 2 ? CTRL : 0, 69, 69));
        result.keys.add(new Button(slot == 2 ? 'S' : 'R', slot == 2 ? CTRL : 0, 80, 55));
        return result;
    }

    // Up, left, down and right. All modifiers precede ordinary keys on
    // press. The receiver releases keys in reverse order.
    int[] held(int directions, int buttons) {
        var set = new LinkedHashSet<Integer>();
        int modifiers = 0;
        for (int i = 0; i < keys.size(); i++) if ((buttons & (1 << i)) != 0) {
            Button button = keys.get(i);
            modifiers |= button.modifiers;
            if (button.key == 162) modifiers |= CTRL;
            if (button.key == 164) modifiers |= ALT;
            if (button.key == 160) modifiers |= SHIFT;
        }
        if ((modifiers & CTRL) != 0) set.add(162);
        if ((modifiers & ALT) != 0) set.add(164);
        if ((modifiers & SHIFT) != 0) set.add(160);
        int[] pad = arrows ? new int[]{38, 37, 40, 39} : new int[]{'W', 'A', 'S', 'D'};
        for (int i = 0; i < 4; i++) if ((directions & (1 << i)) != 0) set.add(pad[i]);
        for (int i = 0; i < keys.size(); i++) if ((buttons & (1 << i)) != 0) set.add(keys.get(i).key);
        return set.stream().mapToInt(Integer::intValue).toArray();
    }

    static int directions(float x, float y, int previous) {
        if (!Float.isFinite(x) || !Float.isFinite(y)) return 0;
        int result = 0;
        if (-y > ((previous & 1) != 0 ? .26f : .39f)) result |= 1;
        if (-x > ((previous & 2) != 0 ? .26f : .39f)) result |= 2;
        if ( y > ((previous & 4) != 0 ? .26f : .39f)) result |= 4;
        if ( x > ((previous & 8) != 0 ? .26f : .39f)) result |= 8;
        return result;
    }

    String share() {
        var bytes = new ByteArrayOutputStream();
        bytes.write((free ? 1 : 0) | (arrows ? 2 : 0) | (stick ? 4 : 0));
        bytes.write(x); bytes.write(y); bytes.write(alpha); bytes.write(scale);
        for (Button key : keys) {
            bytes.write(key.key); bytes.write(key.modifiers); bytes.write(key.x); bytes.write(key.y);
        }
        var crc = new CRC32();
        crc.update(bytes.toByteArray());
        for (int shift = 24; shift >= 0; shift -= 8) bytes.write((int) (crc.getValue() >>> shift));
        return "RK1-" + Base64.getUrlEncoder().withoutPadding().encodeToString(bytes.toByteArray());
    }

    static KeyLayout read(String code) {
        if (code == null || code.length() > 84 || !code.startsWith("RK1-")) throw new IllegalArgumentException();
        byte[] data = Base64.getUrlDecoder().decode(code.substring(4));
        int end = data.length - 4;
        if (end < 5 || end > 5 + MAX * 4 || (end - 5) % 4 != 0 || (data[0] & ~7) != 0 ||
                !coordinate(data[1]) || !coordinate(data[2]) || data[3] < 20 || data[3] > 100 ||
                (data[4] & 255) < 70 || (data[4] & 255) > 150) throw new IllegalArgumentException();
        KeyLayout result = new KeyLayout();
        result.free = (data[0] & 1) != 0;
        result.arrows = (data[0] & 2) != 0;
        result.stick = (data[0] & 4) != 0;
        result.x = data[1]; result.y = data[2]; result.alpha = data[3]; result.scale = data[4] & 255;
        for (int i = 5; i < end; i += 4) result.keys.add(new Button(data[i] & 255, data[i+1], data[i+2], data[i+3]));
        if (!result.share().equals(code)) throw new IllegalArgumentException();
        return result;
    }

    private static boolean coordinate(int value) { return value >= 0 && value <= 100; }
}
