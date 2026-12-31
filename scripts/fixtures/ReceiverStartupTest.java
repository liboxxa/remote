package org.remote.probe;

import static org.remote.probe.ReceiverStartup.Action.*;

public final class ReceiverStartupTest {
    private static void check(ReceiverStartup.Action actual, ReceiverStartup.Action expected) {
        if (actual != expected) throw new AssertionError(actual + " instead of " + expected);
    }

    public static void main(String[] args) {
        // The ordinary path must not incur a timer, reload or network probe.
        var online = new ReceiverStartup(7, 1000, false);
        check(online.advance(7, 1000, 3, false), START);
        check(online.advance(7, 1010, 3, true), IGNORE);

        var cold = new ReceiverStartup(8, 1000, true);
        check(cold.advance(8, 1000, 0, false), WAIT);
        check(cold.advance(8, 5400, 3, false), WAIT);
        if (cold.nextCheck(5400) != 250) throw new AssertionError("route delay");
        check(cold.advance(8, 5599, 3, false), WAIT);
        check(cold.advance(8, 5650, 3, false), RELOAD);
        if (cold.nextCheck(5650) != 1200) throw new AssertionError("reload delay");
        check(cold.advance(8, 5655, 3, true), WAIT); // old page's duplicate finish
        cold.pageStarted();
        check(cold.advance(8, 5660, 3, false), WAIT);
        check(cold.advance(8, 5680, 3, true), START);
        check(cold.advance(8, 5690, 3, true), IGNORE);
        check(cold.advance(8, 9500, 0, false), IGNORE);

        // Losing the route just before connecting also invalidates a warm page.
        var flapping = new ReceiverStartup(9, 0, false);
        check(flapping.advance(9, 0, 0, false), WAIT);
        check(flapping.advance(9, 510, 1, false), WAIT);
        check(flapping.advance(9, 720, 0, false), WAIT);
        check(flapping.advance(9, 810, 1, false), WAIT);
        check(flapping.advance(9, 1050, 2, false), WAIT);
        check(flapping.advance(9, 1120, 2, false), WAIT);
        check(flapping.advance(9, 1300, 2, false), RELOAD);
        flapping.pageStarted();
        check(flapping.advance(10, 1320, 2, true), IGNORE);
        check(flapping.advance(9, 1340, 2, true), IGNORE);

        var missing = new ReceiverStartup(10, 1000, true);
        check(missing.advance(10, 1000, 0, false), WAIT);
        check(missing.advance(10, 7200, 0, false), EXPIRED);
        check(missing.advance(10, 7300, 3, false), IGNORE);

        var late = new ReceiverStartup(11, 1000, true);
        check(late.advance(11, 1000, 4, false), WAIT);
        check(late.advance(11, 1250, 4, false), RELOAD);
        late.pageStarted();
        check(late.advance(11, 3100, 4, true), EXPIRED);
        check(late.advance(11, 3120, 4, true), IGNORE);

        var briefDrop = new ReceiverStartup(12, 0, true);
        check(briefDrop.advance(12, 100, 1, false), WAIT);
        briefDrop.lost(1);
        check(briefDrop.advance(12, 350, 1, false), WAIT);
        briefDrop.lost(2);
        check(briefDrop.advance(12, 600, 1, false), RELOAD);
        briefDrop.pageStarted();
        check(briefDrop.advance(12, 610, 0, true), EXPIRED);
        check(briefDrop.advance(12, 611, 1, true), IGNORE);

        var unknown = new ReceiverStartup(13, 0, false);
        check(unknown.advance(13, 0, -1, false), START);
        System.out.println("Receiver startup passed online, offline, flapping, cancellation and timeout checks.");
    }
}
