"""Run with python3 -I -B on an isolated GTK 3 display as an ordinary user.

No system service, network, session bus activation or privilege prompt is used.
The production UI runs with a synthetic action dispatcher and disposable XDG files.
"""
import os
from pathlib import Path
import runpy
import sys
import tempfile
import unittest
from unittest.mock import patch


class DesktopTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if os.geteuid() == 0 or not sys.flags.isolated or not os.environ.get("DISPLAY"):
            raise RuntimeError("Use a non-root test user, python3 -I and a test display")
        temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(temp.cleanup)
        cls.home = Path(temp.name)
        cls.config = cls.home / "config"
        cls.auto = cls.config / "autostart"
        env = patch.dict(os.environ, HOME=str(cls.home), XDG_CONFIG_HOME=str(cls.config),
                         XDG_CACHE_HOME=str(cls.home / "cache"), GSETTINGS_BACKEND="memory")
        env.start()
        cls.addClassCleanup(env.stop)
        source = Path(__file__).resolve().parents[2] / "deploy/full/client.py"
        cls.client = runpy.run_path(str(source), run_name="observer_fixture")
        if cls.client["GLib"].get_user_config_dir() != str(cls.config):
            raise RuntimeError("The fixture needs an isolated XDG directory")
        cls.item = cls.auto / cls.client["START_ITEM"]

    def test_autostart_is_opt_in_and_owned(self):
        preference = self.client["tray_preference"]
        self.assertFalse(self.item.exists())
        self.assertIs(preference(), False)
        self.assertFalse(self.item.exists())
        with patch("subprocess.run", side_effect=AssertionError("unexpected command")):
            self.assertTrue(self.client["run"](["tray-start", "on"])[0])
            self.assertIs(preference(), True)
            self.assertIn("Exec=/opt/observer-full/bin/tailnet-observer tray\n", self.item.read_text())
            self.assertEqual(self.item.stat().st_mode & 0o777, 0o600)
            extra = self.auto / "other.desktop"
            os.link(self.item, extra)
            self.assertIsNone(preference(False))
            self.assertTrue(self.item.exists())
            extra.unlink()
            self.assertTrue(self.client["run"](["tray-start", "off"])[0])
            self.assertIs(preference(), False)
            extra.write_text("owned by a different application\n")
            self.item.symlink_to(extra)
            self.assertIsNone(preference(True))
            self.assertIsNone(preference(False))
            self.assertTrue(self.item.is_symlink())
            self.item.unlink()
            self.item.write_text("changed\n")
            self.assertIsNone(preference(False))
            self.assertEqual(self.item.read_text(), "changed\n")
            self.item.unlink()
            self.auto.chmod(0o777)
            self.assertIsNone(preference(True))
            self.assertFalse(self.item.exists())
            self.auto.chmod(0o700)
            self.assertEqual(extra.read_text(), "owned by a different application\n")

    def test_menu_actions_and_privacy(self):
        gtk, glib = self.client["Gtk"], self.client["GLib"]
        app = self.client["Observer"]()
        app.set_application_id("org.tailnetobserver.Test")
        app.set_flags(self.client["Gio"].ApplicationFlags.NON_UNIQUE)
        fixture = {
            "State": "Running", "Self": {"Name": "atlas", "IP": "100.64.0.10"},
            "Collector": "inactive", "Probe": "off",
            "Prefs": dict(DNS=True, Routes=False, Shields=True, ExitLAN=False, HasExit=False, AdvertiseExit=False),
            "Devices": [
                dict(Name="maple", IP="100.64.0.11", State="online", Exit=True, Selected=False),
                dict(Name="birch", IP="100.64.0.12", State="offline", Exit=False, Selected=False),
                dict(Name="pine", IP="", State="expired", Exit=False, Selected=False),
            ]
        }
        requests, errors, checks = [], [], []

        def dispatch(args):
            requests.append(args)
            if args == ["snapshot"]:
                app.tray_enabled = False
                app.render(fixture)

        def buttons(widget):
            if isinstance(widget, gtk.Button):
                yield widget.get_label()
            if isinstance(widget, gtk.Container):
                for child in widget.get_children():
                    yield from buttons(child)

        def cancel():
            for window in gtk.Window.list_toplevels():
                if isinstance(window, gtk.MessageDialog):
                    window.response(gtk.ResponseType.CANCEL)
                    return False
            return True

        def check():
            self.assertTrue(app.window.get_visible())
            self.assertEqual(app.tabs.get_n_pages(), 4)
            self.assertEqual(len(app.pages[1].get_children()), 3)
            self.assertEqual(len(app.pages[2].get_children()), 6)
            app.address.set_text("100.64.0.11")
            app.refresh()
            self.assertEqual(app.address.get_text(), "100.64.0.11")
            app.popup(app.icon, 3, 0)
            self.assertGreaterEqual(len(app.menu.get_children()), 8)
            app.menu.popdown()
            app.tray_enabled = True
            app.render({})
            self.assertFalse(app.commands())
            self.assertIn("关闭", buttons(app.pages[0]))
            app.render(fixture)
            self.assertEqual(app.address.get_text(), "")
            self.assertEqual(app.commands()[0][1], "disconnect")
            for command in [("disconnect",), ("tray-start", "off")]:
                glib.timeout_add(20, cancel)
                app.request("测试取消", *command)
            self.assertEqual(requests, [["snapshot"], ["snapshot"]])
            app.render(dict(fixture, State="NeedsLogin", Prefs=None))
            self.assertEqual(app.commands()[0][1], "login-window")
            self.assertEqual(len(app.commands()), 1)
            app.render(dict(fixture, State="NeedsLogin", Prefs=None, KeyLogin=True))
            self.assertEqual(app.commands()[1][1], "login-key-window")
            glib.timeout_add(20, cancel)
            app.request("测试取消", "login-key-window")
            self.assertEqual(requests, [["snapshot"], ["snapshot"]])
            self.assertFalse(app.address.get_sensitive())
            self.assertIn("授权读取", buttons(app.pages[2]))
            app.render(dict(fixture, Collector="active"))
            self.assertEqual(list(buttons(app.pages[1])).count("测量丢包"), 1)
            self.assertFalse(app.address.get_sensitive())
            app.render(dict(fixture, Collector="active", Probe="100.64.0.11"))
            self.assertIn("停止测量", buttons(app.pages[1]))
            self.assertNotIn("测量丢包", buttons(app.pages[1]))
            self.assertIn("关闭测量", buttons(app.pages[3]))
            checks.append(True)
            app.quit()
            return False

        def failed(typ, value, trace):
            errors.append(value)
            app.quit()

        def timeout():
            errors.append(TimeoutError("GTK did not finish"))
            app.quit()
            return False

        app.dispatch = dispatch
        with patch.object(sys, "excepthook", failed), patch("subprocess.run", side_effect=AssertionError("command")):
            glib.timeout_add(250, check)
            glib.timeout_add_seconds(9, timeout)
            rc = app.run(["test"])
        if errors:
            raise errors[0]
        self.assertEqual(rc, 0)
        self.assertEqual(checks, [True])


if __name__ == "__main__":
    unittest.main()
