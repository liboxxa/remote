"""Offline checks for the synthetic Android feedback harness."""

import unittest

from weak_link import marker_start_ready, presentation_window


class MarkerTiming(unittest.TestCase):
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


if __name__ == "__main__":
    unittest.main()
