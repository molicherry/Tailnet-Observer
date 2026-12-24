"""Offline GTK formatter tests. No display, host socket or VPN required."""
from pathlib import Path
import runpy
import sys
from types import SimpleNamespace
import unittest
from unittest.mock import patch


class PassiveTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        gtk = SimpleNamespace(Application=object)
        repo = SimpleNamespace(Gio=None, GLib=None, Gtk=gtk)
        gi = SimpleNamespace(require_version=lambda *_: None, repository=repo)
        source = Path(__file__).resolve().parents[2] / "deploy/full/client.py"
        with patch.dict(sys.modules, {"gi": gi, "gi.repository": repo}):
            cls.describe = staticmethod(runpy.run_path(str(source))["passive_text"])

    def setUp(self):
        self.old = {"Slot": "a" * 32, "Received": 1000, "Missing": 5, "Pongs": 3}
        self.new = dict(self.old, Received=1099, Missing=6, Pongs=6,
                        RTTUS=[500, 12300, 16800, 14100], Path="direct_ipv4")

    def test_existing_heartbeat_suffix_and_gaps(self):
        text = self.describe(self.old, self.new, 25)
        self.assertIn("1%（1/100）", text)
        self.assertIn("直连 IPv4 · 心跳 RTT 14.1 ms · 抖动 3.6 ms", text)
        self.assertIn("最近 4 次回应", self.describe(self.old, dict(self.new, Pongs=10), 25))

    def test_missing_and_measured_zero(self):
        self.assertIn("抖动 —", self.describe(self.old, dict(self.new, Pongs=4), 25))
        self.assertIn("心跳 RTT —", self.describe(self.old, dict(self.new, Pongs=3, RTTUS=[12000]*3), 25))
        self.assertEqual("", self.describe(self.old, dict(self.new, Pongs=3), 25))
        self.assertIn("丢包 —", self.describe(self.old, dict(self.new, Received=1000, Missing=5), 25))
        zero = dict(self.new, Missing=5, RTTUS=[11000, 11000, 11000])
        self.assertIn("丢包 0%", self.describe(self.old, zero, 25))
        self.assertIn("抖动 0 ms", self.describe(self.old, zero, 25))

    def test_no_cross_owner_or_discontinuity(self):
        for old in [None, self.new, dict(self.old, Slot="b" * 32), dict(self.old, Received=5000)]:
            self.assertEqual("", self.describe(old, self.new, 25))
        for elapsed in [.2, 60, 120]:
            self.assertEqual("", self.describe(self.old, self.new, elapsed))
        self.assertEqual("", self.describe(self.old, dict(self.new, Path="derp"), 25))
        self.assertEqual("", self.describe(self.old, dict(self.new, RTTUS=[0]), 25))


if __name__ == "__main__":
    unittest.main()
