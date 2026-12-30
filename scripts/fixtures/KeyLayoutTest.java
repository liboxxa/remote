package org.romate.probe;

import java.util.Arrays;

public final class KeyLayoutTest {
    private static void held(KeyLayout layout, int directions, int buttons, int... expected) {
        var actual = layout.held(directions, buttons);
        if (!Arrays.equals(actual, expected)) throw new AssertionError(Arrays.toString(actual));
    }

    private static void reject(String text) {
        try { KeyLayout.read(text); } catch (IllegalArgumentException ok) { return; }
        throw new AssertionError("Accepted invalid layout");
    }

    public static void main(String[] args) {
        held(KeyLayout.defaults(0), 9, 1, 'W', 'D', 32);
        held(KeyLayout.defaults(1), 6, 0, 37, 40);
        held(KeyLayout.defaults(2), 0, 3, 162, 'C', 'V');
        var keys = KeyLayout.defaults(0);
        keys.keys.add(new KeyLayout.Button('D', KeyLayout.ALT | KeyLayout.CTRL, 42, 62));
        keys.keys.add(new KeyLayout.Button(162, 0, 84, 70));
        held(keys, 8, 48, 162, 164, 'D');
        held(keys, 8, 16, 162, 164, 'D');
        held(keys, 8, 0, 'D');
        held(keys, 0, 0);
        keys.scale = 150;
        keys.alpha = 20;
        keys.free = true;
        keys.stick = false;
        for (int i = keys.keys.size(); i < KeyLayout.MAX; ++i)
            keys.keys.add(new KeyLayout.Button(160 + (i % 3) * 2, i & 7, i * 7, 100 - i * 8));
        var text = keys.share();
        if (!KeyLayout.read(text).share().equals(text)) throw new AssertionError("share code did not round trip");
        for (int i = 0; i < text.length(); i++) {
            reject(text.substring(0, i) + (text.charAt(i) == 'A' ? 'B' : 'A') + text.substring(i + 1));
            reject(text.substring(0, i));
        }
        reject(null);
        reject("RK1-" + "a".repeat(1000));
        for (int code : new int[]{0, 1, 91, 92, 255}) {
            keys.keys.get(0).key = code;
            reject(keys.share());
        }
        if (KeyLayout.directions(.41f, -.60f, 0) != 9 ||
                KeyLayout.directions(.32f, -.34f, 9) != 9 ||
                KeyLayout.directions(.22f, -.22f, 9) != 0 ||
                KeyLayout.directions(Float.NaN, 1, 1) != 0) throw new AssertionError("stick dead zone");
        System.out.println("Layout limits, import integrity, modifier ownership and stick dead zone verified.");
    }
}
