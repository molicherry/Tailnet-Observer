"""Offline GTK presentation and input tests. No display, socket or VPN required."""
import subprocess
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
            cls.client = runpy.run_path(str(source))
            cls.describe = staticmethod(cls.client["passive_text"])

    def test_private_path_display(self):
        report = {"mode": "auto", "peer": "B", "reason": "better_relay", "relay": "R",
                  "sent": 8, "received": 9, "direct": {"sent": 4, "replies": 0, "loss_pct": 100},
                  "relays": [{"id": "R", "state": "ready", "quality": {
                      "sent": 6, "replies": 6, "rtt_ms": 0.02, "loss_pct": 0, "jitter_ms": 1.5}}]}
        text = self.client["path_text"](report, {"R": "demo-site"})
        for word in ["内网 DERP · demo-site", "RTT —", "100.0%", "<0.1 ms", "1.5 ms", "6/6", "↑ 8 包"]:
            self.assertIn(word, text)
        self.assertNotIn("剩余约", text)
        report["hints"] = {"wait": 16, "direct": "4 次超时 · 采样 4/6 轮", "relays": ["达到候选门槛 · 3.0 分"]}
        detail = self.client["path_text"](report, {"R": "demo-site"})
        for word in ["超时率", "剩余约 16 秒", "4 次超时 · 采样 4/6 轮", "达到候选门槛", "不代表业务丢包率"]:
            self.assertIn(word, detail)
        report["direct"] = {"sent": 0, "replies": 0}
        del report["hints"]
        idle = self.client["path_text"](report, {"R": "demo-site"})
        self.assertIn("回包 —", idle)
        self.assertNotIn("0/0", idle)
        peers = [{"IP": x, "State": "online" if x != "gone" else "offline"} for x in ("A", "B", "R", "gone", "foreign")]
        panel = {"Members": ["A", "B", "R", "gone"], "Paths": [report]}
        self.assertEqual(self.client["path_choices"](panel, peers, "A"), [peers[2]])

    def test_path_presets_keep_order_and_never_elevate(self):
        peers = [{"IP": n, "State": "online"} for n in ("A", "B", "C")]
        item = {"peer": "A", "mode": "assist", "relays": ["C", "B"]}
        panel = {"Members": ["A", "B", "C"], "Paths": [], "Presets": {"items": [item], "hidden": 0}}
        resolve = self.client["path_preset"]
        self.assertEqual(resolve(panel, peers, "A"), ("assist", ["C", "B"]))
        self.assertIsNone(resolve(panel, peers, "C"))
        for choice in (["A"], ["B", "B"], [], ["B", "X"]):
            item["relays"] = choice
            self.assertIsNone(resolve(panel, peers, "A"))
        item["relays"] = ["B"]
        peers[1]["State"] = "offline"
        self.assertIsNone(resolve(panel, peers, "A"))
        peers[1]["State"] = "online"
        panel["Paths"] = [{"peer": "B"}]
        self.assertIsNone(resolve(panel, peers, "A"))
        for cmd in (["preset-window", "a" * 32, "clear"], ["preset-window", "a" * 32, "A", "manual", "B"]):
            with patch.object(subprocess, "run", return_value=SimpleNamespace(stdout=b"", returncode=0)) as call:
                ok, _ = self.client["run"](cmd)
                self.assertTrue(ok)
                self.assertEqual(call.call_args.args[0], [self.client["CLIENT"], *cmd])

    def test_probe_difference_is_local_and_distinguishes_small_changes(self):
        item = {"mode": "auto", "reason": "relaying", "relay": "R", "sent": 6, "received": 5,
                "direct": {"sent": 10, "replies": 9, "loss_pct": 10, "rtt_ms": 72, "jitter_ms": 2.5},
                "relays": [{"id": "R", "state": "ready", "quality": {
                    "sent": 10, "replies": 10, "loss_pct": 0, "rtt_ms": 58, "jitter_ms": 2.51}}],
                "hints": {"wait": 0, "direct": "117.0 分", "relays": ["63.0 分"]},
                "delta": {"rounds": 10, "rtt_ms": -14, "loss_points": -10, "jitter_ms": 0.01}}
        text = self.client["path_text"](item, {"R": "demo"})
        for value in ("10 轮探测", "↓ 14.0 ms", "↓ 10.0 个百分点", "↑ <0.1 ms"):
            self.assertIn(value, text)
        del item["delta"]
        self.assertNotIn("相对直连", self.client["path_text"](item, {"R": "demo"}))

    def test_credential_stays_in_pipe(self):
        for mode in ("submit", "cancel", "timeout", "too-long"):
            with self.subTest(mode=mode):
                secret = bytearray(b"synthetic-" * (30 if mode == "too-long" else 5))
                def invoke(cmd, **kwargs):
                    self.assertEqual(cmd, [self.client["ELEVATE"], self.client["CLIENT"], "login-key-window"])
                    self.assertIs(kwargs["input"], secret)
                    self.assertTrue(any(secret))
                    self.assertEqual(kwargs["stdout"], subprocess.DEVNULL)
                    self.assertEqual(kwargs["stderr"], subprocess.DEVNULL)
                    self.assertNotIn("env", kwargs)
                    if mode == "timeout":
                        raise subprocess.TimeoutExpired(cmd, 1)
                    return SimpleNamespace(returncode=0 if mode == "submit" else 1)
                with patch("subprocess.run", side_effect=invoke) as call:
                    ok, text = self.client["submit_key"](secret)
                    self.assertEqual(call.call_count, 0 if mode == "too-long" else 1)
                self.assertFalse(any(secret))
                self.assertEqual(ok, mode == "submit")
                self.assertNotIn("synthetic", str(text))

    def test_key_command_cannot_enter_generic_runner(self):
        with patch("subprocess.run", side_effect=AssertionError("unexpected command")):
            for command in ("login-key", "login-key-window"):
                self.assertEqual(self.client["run"]([command]), (False, None))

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
