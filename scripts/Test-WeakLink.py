"""Offline checks for the synthetic feedback harness."""

import unittest

from weak_link import WeakLink, cursor_ages, marker_start_ready, presentation_window, repair_results


class MarkerTiming(unittest.TestCase):
    def test_cursor_age_includes_waits_between_reports(self):
        # Events and replies share the viewer clock. At 500 ms the last
        # report is still for the 410 ms sample. A late gap is not zero.
        events = [0.25, 410.25, 492.25, 501.25, 505.25]
        writes = {1: (411, 1), 2: (495, 2), 3: (502, 3)}
        self.assertEqual(cursor_ages(events, writes, {1: 442, 2: 502.25, 3: 503.5}),
                         [90, 91, 10, 11, 3, 4])
        self.assertEqual(cursor_ages(events, writes, {2: 504.5}), [13])
        self.assertEqual(cursor_ages(events, writes, {1: 520}), [])

    def test_repairs_count_exact_callbacks_separately_from_parity_and_retries(self):
        drops = [["lab-withheld", str(i)] for i in range(1, 6)] + [["lab-withheld-again", "3"]]
        sent = set(range(1, 10))
        callbacks = [1, 1, 2, 5, 6, 8]
        packets = [["lab-parity", "1234", "1216"] for _ in range(5)]
        self.assertEqual(repair_results(drops + packets, sent, callbacks, False), (3, 5, 1))
        self.assertEqual(repair_results(drops, sent, [7, 9], True), (0, 5, 1))
        for trace, stamps, disabled in [
            (drops[1:] + packets, sent, False),
            (drops + packets + [drops[1]], sent, False),
            (drops + packets, sent - {3}, False),
            (drops + packets, sent, True),
            (drops + packets[:4], sent, False),
            (drops + packets[:4] + [["lab-parity", "456", "1233"]], sent, False),
        ]:
            with self.assertRaises(RuntimeError):
                repair_results(trace, stamps, callbacks, disabled)

    def test_requires_approval_and_two_distinct_frames_from_this_stream(self):
        stream = [["lab-frame", "10000"], ["lab-stamp", "11", "0"], ["lab-stamp", "12", "0"]]
        shown = ["4 11 316", "4 12 378"]
        self.assertFalse(marker_start_ready(stream, shown))
        stream.append(["lab-enabled", "10080"])
        self.assertFalse(marker_start_ready(stream, ["4 11 316", "4 11 376", "4 19 389", "5 12 76"]))
        self.assertTrue(marker_start_ready(stream, shown))
        stream.append(["lab-pause", "10200", "heartbeat-timeout"])
        self.assertFalse(marker_start_ready(stream, shown))
        stream.append(["lab-enabled", "10350"])
        self.assertFalse(marker_start_ready(stream, shown))

    def test_window_uses_send_time_but_measures_gaps_on_webview_clock(self):
        emitted = [["lab-stamp", str(stamp), "1", str(when), str(width)]
                   for stamp, when, width in [(9, 119999, 960), (10, 120000, 1280), (11, 120125, 1280),
                                              (12, 120200, 960), (13, 141999, 960), (14, 142000, 960)]]
        shown = [(4, 9, 800), (4, 10, 850), (5, 11, 910), (4, 19, 920), (4, 12, 990),
                 (4, 12, 1000), (4, 13, 21000), (4, 14, 21010)]
        self.assertEqual(presentation_window(emitted, shown, 120000, 142000),
                         (4, {1280: 1, 960: 2}, [140, 20010]))

    def test_cliff_gap_includes_last_actual_callback_before_the_rate_change(self):
        emitted = [["lab-stamp", str(stamp), "1", str(when), "960"]
                   for stamp, when in [(10, 10111), (11, 10202), (12, 10244), (13, 10450), (14, 10999), (15, 11000)]]
        shown = [(4, 10, 201), (4, 10, 209), (5, 11, 250), (4, 24, 290),
                 (4, 12, 501), (4, 14, 551), (4, 15, 620)]
        self.assertEqual(presentation_window(emitted, shown, 10244, 11000, include_previous=True),
                         (3, {960: 2}, [300, 50]))
        self.assertEqual(presentation_window(emitted, shown[2:], 10244, 11000, include_previous=True),
                         (3, {960: 2}, [50]))

    def test_fastedge_uses_same_cliff_as_wideedge_on_a_shorter_route(self):
        lab = WeakLink("fastedge")
        self.addCleanup(lab.folder.cleanup)
        env = lab.environment
        self.assertEqual([env["REMOTE_TEST_" + k] for k in ("NORMAL", "LIMIT", "DELAY", "QUEUE", "CONDITION")],
                         ["55000", "550", "39", "3900", "wideedge"])


if __name__ == "__main__":
    unittest.main()
