"""Local Linux Full controls. Run unprivileged through tailnet-observer desktop."""
import json
import os
import re
import stat
import subprocess
import sys
import threading
import time
from contextlib import ExitStack

try:
    import gi
    gi.require_version("Gtk", "3.0")
    from gi.repository import Gio, GLib, Gtk
except (ImportError, ValueError):
    sys.exit("桌面需要 Python 3、PyGObject 和 GTK 3。可继续使用 tailnet-observer status。")

CLIENT = "/opt/observer-full/bin/tailnet-observer"
START_ITEM = "tailnet-observer-tray.desktop"
START_TEXT = ("[Desktop Entry]\nType=Application\nName=Tailnet Observer\n"
              "Icon=network-vpn\nTerminal=false\nExec=" + CLIENT + " tray\n").encode("ascii")
ELEVATE = "/usr/bin/pkexec"
URL = re.compile(r"https://login\.tailscale\.com/a/[A-Za-z0-9_-]{8,128}")
STATE = {"Running": "已连接", "Stopped": "已断开", "NoState": "未配置",
         "NeedsLogin": "需要登录", "NeedsMachineAuth": "等待设备批准",
         "Starting": "正在连接", "InUseOtherUser": "其他用户正在使用"}
PEER = {"online": "在线", "offline": "离线", "expired": "密钥已过期"}
COLLECTOR = {"active": "进程运行中", "inactive": "已停止", "failed": "启动失败"}
OPTIONS = (
    ("DNS", "dns", "接受网络 DNS", "采用这张网络提供的名称解析设置"),
    ("Routes", "routes", "接受子网路由", "允许通过网络中的子网路由器访问其他网段"),
    ("Shields", "shields", "屏蔽入站连接", "会阻止其他节点主动连接本机"),
    ("ExitLAN", "exit-lan", "使用出口时访问局域网", "仅在已选择出口节点时适用"),
    ("AdvertiseExit", "advertise-exit", "将本机发布为出口", "还需系统支持转发，并在控制台批准"),
)


def tray_start(change=None):
    """Manage only the signed-in desktop user's own unmodified launcher."""
    if os.getuid() == 0 or os.getuid() != os.geteuid():
        return None
    config = GLib.get_user_config_dir()
    if not os.path.isabs(config):
        return None
    with ExitStack() as stack:
        directory = None
        for name in (config, "autostart"):
            if change is True:
                try:
                    os.mkdir(name, 0o700, dir_fd=directory)
                except FileExistsError:
                    pass
            try:
                directory = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=directory)
            except FileNotFoundError:
                return False
            stack.callback(os.close, directory)
            info = os.fstat(directory)
            if info.st_uid != os.getuid() or info.st_mode & 0o022:
                return None
        try:
            before = os.stat(START_ITEM, dir_fd=directory, follow_symlinks=False)
        except FileNotFoundError:
            if change is not True:
                return False
            fd = os.open(START_ITEM, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600, dir_fd=directory)
            with os.fdopen(fd, "wb") as target:
                target.write(START_TEXT)
                target.flush()
                os.fsync(target.fileno())
            os.fsync(directory)
            before = os.stat(START_ITEM, dir_fd=directory, follow_symlinks=False)
        if (not stat.S_ISREG(before.st_mode) or before.st_uid != os.getuid() or before.st_nlink != 1
                or before.st_size != len(START_TEXT) or before.st_mode & 0o022):
            return None
        fd = os.open(START_ITEM, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory)
        with os.fdopen(fd, "rb") as source:
            if not os.path.samestat(before, os.fstat(source.fileno())) or source.read(len(START_TEXT) + 1) != START_TEXT:
                return None
            if change is False:
                if not os.path.samestat(before, os.stat(START_ITEM, dir_fd=directory, follow_symlinks=False)):
                    return None
                os.unlink(START_ITEM, dir_fd=directory)
                os.fsync(directory)
                return False
        return True


def tray_preference(change=None):
    try:
        return tray_start(change)
    except (OSError, ValueError):
        return None


def clear_key(buf):
    if isinstance(buf, bytearray):
        buf[:] = b"\0" * len(buf)


def submit_key(credential):
    # No echo, argv, environment, file, output capture or diagnostic export.
    try:
        if not isinstance(credential, bytearray) or not 1 <= len(credential) <= 256:
            return False, None
        result = subprocess.run([ELEVATE, CLIENT, "login-key-window"], input=credential,
                                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                timeout=135, check=False, close_fds=True)
        if result.returncode == 0:
            return True, "已提交入网请求。请核对连接状态，部分网络还需批准设备。"
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return False, None
    finally:
        clear_key(credential)
    return False, None


def run(args):
    if args and args[0] in ("login-key", "login-key-window"):
        return False, None
    if args in (["tray-start", "on"], ["tray-start", "off"]):
        enable = args[1] == "on"
        return tray_preference(enable) is enable, "登录启动选项已更新。下次登录当前桌面时生效。"
    # Only a whitelisted application command is privileged. No desktop,
    # shell, browser, URL, account password or general-purpose terminal.
    reading = args in (["snapshot"], ["read-settings"])
    local = args == ["snapshot"] or args[:1] == ["preset-window"]
    cmd = ([CLIENT] if local else [ELEVATE, CLIENT]) + (["snapshot"] if reading else args)
    try:
        p = subprocess.run(cmd, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                           stderr=subprocess.DEVNULL, timeout=12 if args == ["snapshot"] else 135,
                           check=False, close_fds=True)
        if p.returncode != 0 or len(p.stdout) > 1048576:
            return False, None
        if reading:
            data = json.loads(p.stdout)
            if (not isinstance(data, dict) or data.get("State") not in STATE or
                    not isinstance(data.get("Devices"), list)):
                return False, None
            return True, data
        text = p.stdout.decode("utf-8").strip()
        if args == ["login-window"]:
            return (True, text) if URL.fullmatch(text) else (False, None)
        if args[0] in ("monitor", "probe") and re.fullmatch(r"[\u4e00-\u9fff0-9a-z ，。（）-]{1,180}", text):
            return True, text
        return True, "本机已接受操作，请核对最新状态。"
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return False, None


def passive_text(old, sample, elapsed):
    """Render the same single-interval inbound estimate as the Full dashboard."""
    if not old or not sample or not 1 <= elapsed < 60:
        return ""
    paths = {"direct_ipv4": "直连 IPv4", "direct_ipv6": "直连 IPv6", "peer_relay": "设备中继"}
    if not isinstance(sample, dict) or not isinstance(old, dict):
        return ""
    slot = sample.get("Slot")
    if not isinstance(slot, str) or not re.fullmatch("[0-9a-f]{32}", slot) or slot != old.get("Slot"):
        return ""
    keys = ("Received", "Missing", "Pongs")
    if any(type(v.get(k)) is not int or not 0 <= v[k] < 2**64 for v in (old, sample) for k in keys):
        return ""
    rx, gaps, fresh = (sample[k] - old[k] for k in keys)
    total = rx + gaps
    if min(rx, gaps, fresh) < 0 or total >= 2**32:
        return ""
    loss = "—"
    if total:
        pct = 100 * gaps / total
        loss = ("<0.01%" if 0 < pct < .01 else ">99.99%" if 99.99 < pct < 100
                else f"{int(pct * 100 + .5) / 100:g}%") + f"（{gaps:,}/{total:,}）"
    values = sample.get("RTTUS") or []
    if not isinstance(values, list) or len(values) > min(24, sample["Pongs"]) or any(
            type(n) is not int or not 1 <= n <= 10_000_000 for n in values):
        return ""
    values = values[-fresh:] if fresh else []
    latency = "心跳 RTT — · 抖动 —"
    if values:
        path = paths.get(sample.get("Path"))
        if not path:
            return ""
        median = sorted(values)[(len(values) - 1) // 2]
        diffs = [abs(a - b) for a, b in zip(values, values[1:])]
        jitter = f"{sum(diffs) / len(diffs) / 1000:g} ms" if diffs else "—"
        latency = f"{path} · 心跳 RTT {median / 1000:g} ms · 抖动 {jitter}"
        if fresh > len(values):
            latency += f" · 最近 {len(values)} 次回应"
    if not total and not values:
        return ""
    return f"被动 · 入站估算丢包 {loss}\n{latency}"


PATH_MODES = {"off": "默认路径", "auto": "自动择优", "manual": "手动指定", "assist": "配合对端"}
PATH_STATE = {"connecting": "连接中", "waiting_peer": "等待对端同意", "probing": "测量中", "ready": "可用"}
PATH_REASON = {
    "connecting": "正在连接", "session_changed": "重新测量", "checking_direct": "正在确认直连恢复",
    "checking_relay": "正在确认中继优势", "manual": "已选指定中继", "relay_unavailable": "中继未就绪或质量不足",
    "assisting": "跟随对端", "waiting_peer": "等待对端选择", "native": "默认路径", "holding": "短时保持",
    "direct_recovered": "直连已恢复", "better_relay": "中继持续更好", "direct_better": "直连更好",
    "relaying": "使用内网中继", "cooldown": "回切后继续观察", "direct_unknown": "直连未确认",
    "sampling": "正在测量", "native_preferred": "直连未持续劣化", "no_advantage": "中继无明显优势",
}


def path_text(item, names):
    def quality(q):
        def number(k, unit):
            n = q.get(k)
            if n is None:
                return "—"
            return ("<0.1" if 0 < n < 0.1 else f"{n:.1f}") + unit
        if not q["sent"]:
            return "RTT —   超时率 —   抖动 —   回包 —"
        return ("RTT " + number("rtt_ms", " ms") + "   超时率 " + number("loss_pct", "%") +
                "   抖动 " + number("jitter_ms", " ms") + f'   回包 {q["replies"]}/{q["sent"]}')

    relay = item.get("relay")
    route = "内网 DERP · " + names.get(relay, relay) if relay else "默认路径"
    summary = [PATH_MODES[item["mode"]] + "  →  " + route + "   ·   " + PATH_REASON.get(item["reason"], "等待刷新"),
               "直连   " + quality(item["direct"])]
    hints = item.get("hints")
    if hints:
        if hints["wait"]:
            summary[0] += f'   ·   采样时剩余约 {hints["wait"]} 秒'
        summary.append("    " + hints["direct"])
    for i, r in enumerate(item["relays"]):
        summary.append(names.get(r["id"], r["id"]) + " · " + PATH_STATE[r["state"]] + "   " + quality(r["quality"]))
        if hints:
            summary.append("    " + hints["relays"][i])
    if hints:
        delta = item.get("delta")
        if delta and relay and item["mode"] == "auto":
            def change(n, unit):
                if not n:
                    return "持平"
                return ("↓ " if n < 0 else "↑ ") + ("<0.1" if abs(n) < .1 else f"{abs(n):.1f}") + unit
            summary.append(f'中继相对直连 · {delta["rounds"]} 轮探测 · 往返 ' + change(delta["rtt_ms"], " ms") +
                           " · 超时率 " + change(delta["loss_points"], " 个百分点") +
                           " · 抖动 " + change(delta["jitter_ms"], " ms"))
        summary.append("近 10 轮选路探测，分数越低越好。超时率不代表业务丢包率。")
    summary.append(f'本次内网中继  ↑ {item["sent"]} 包   ↓ {item["received"]} 包')
    return "\n".join(summary)


def path_choices(panel, peers, ip):
    eligible = set(panel["Members"])
    targets = {p["peer"] for p in panel["Paths"]}
    return [d for d in peers if d.get("State") == "online" and d["IP"] in eligible and
            d["IP"] != ip and d["IP"] not in targets]


def path_preset(panel, peers, ip):
    saved = panel.get("Presets") or {}
    available = {d["IP"] for d in path_choices(panel, peers, ip)}
    if not any(d.get("State") == "online" and d.get("IP") == ip for d in peers):
        return None
    for item in saved.get("items", []):
        if item.get("peer") != ip:
            continue
        mode = item.get("mode")
        relays = item.get("relays")
        if (mode not in ("manual", "assist", "auto") or not isinstance(relays, list) or
                not 1 <= len(relays) <= (1 if mode == "manual" else 3) or
                len(set(relays)) != len(relays) or not all(r in available for r in relays)):
            return None
        return mode, list(relays)
    return None


def caption(text, secondary=False):
    item = Gtk.Label(label=text, xalign=0)
    item.set_line_wrap(True)
    item.set_max_width_chars(58)
    if secondary:
        item.get_style_context().add_class("dim-label")
    return item


def block(spacing=8):
    return Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=spacing)


def button(title, callback, suggested=False):
    b = Gtk.Button.new_with_label(title)
    b.connect("clicked", lambda _: callback())
    if suggested:
        b.get_style_context().add_class("suggested-action")
    return b


def row(parent, title, hint, control=None):
    line = Gtk.Box(spacing=14)
    info = block(4)
    info.pack_start(caption(title), False, False, 0)
    if hint:
        info.pack_start(caption(hint, True), False, False, 0)
    line.pack_start(info, True, True, 0)
    if control:
        control.set_valign(Gtk.Align.CENTER)
        line.pack_end(control, False, False, 0)
    parent.pack_start(line, False, False, 4)


class Observer(Gtk.Application):
    def __init__(self, hidden=False):
        super().__init__(application_id="org.tailnetobserver.Full")
        self.hidden, self.window, self.icon = hidden, None, None
        self.busy, self.state, self.closing = False, {}, False
        self.read_at = None
        self.menu = None
        self.tray_enabled = None
        self.edit_path = None
        self.metrics = {}

    def do_activate(self):
        if self.window:
            self.open()
            return
        self.window = Gtk.ApplicationWindow(application=self)
        self.window.set_title("Tailnet Observer")
        self.window.set_default_size(625, 542)
        self.window.set_size_request(460, 380)
        self.window.set_position(Gtk.WindowPosition.CENTER)
        self.window.set_icon_name("network-vpn")
        self.window.connect("delete-event", self.close)
        header = Gtk.HeaderBar(title="Tailnet Observer", subtitle="Linux Full · 1.106.6")
        header.set_show_close_button(True)
        self.refresh_button = button("刷新", self.refresh)
        header.pack_end(self.refresh_button)
        self.window.set_titlebar(header)
        body = block(14)
        body.set_border_width(18)
        self.window.add(body)
        self.headline = caption("正在检查本机服务…")
        self.headline.get_style_context().add_class("title")
        self.headline.set_selectable(True)
        body.pack_start(self.headline, False, False, 0)
        self.tabs = Gtk.Notebook()
        self.pages = []
        for title in ("连接", "设备", "网络设置", "监控"):
            page = block(10)
            page.set_border_width(16)
            scroll = Gtk.ScrolledWindow()
            scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
            scroll.add(page)
            self.tabs.append_page(scroll, Gtk.Label(label=title))
            self.pages.append(page)
        body.pack_start(self.tabs, True, True, 0)
        self.notice = caption("VPN 和监控可独立运行。关闭窗口不会断开连接。", True)
        self.notice.set_selectable(True)
        body.pack_end(self.notice, False, False, 0)
        self.icon = Gtk.StatusIcon.new_from_icon_name("network-vpn")
        self.icon.set_tooltip_text("Tailnet Observer")
        self.icon.connect("activate", lambda _: self.open())
        self.icon.connect("notify::embedded", self.tray_changed)
        self.icon.connect("popup-menu", self.popup)
        self.icon.set_visible(True)
        body.show_all()
        if not self.hidden:
            self.open()
        else:
            GLib.timeout_add(1600, self.check_tray)
        self.refresh()
        GLib.timeout_add_seconds(25, self.tick)

    def open(self, tab=None):
        self.hidden = False
        self.window.show_all()
        if tab is not None:
            self.tabs.set_current_page(tab)
        self.window.present()

    def tray_changed(self, *_):
        if not self.closing and not self.icon.is_embedded():
            GLib.timeout_add(1400, self.check_tray)

    def check_tray(self):
        if not self.closing and not self.icon.is_embedded() and not self.window.get_visible():
            self.notice.set_text("当前桌面未提供传统托盘，请使用这个窗口或命令行。")
            self.open()
        return False

    def close(self, *_):
        if self.icon.is_embedded():
            self.window.hide()
        else:
            self.finish()
        return True

    def finish(self):
        if self.busy:
            self.open()
            self.notice.set_text("正在核对操作结果，请稍后退出。")
            return
        self.closing = True
        self.icon.set_visible(False)
        self.quit()

    def tick(self):
        if not self.busy and not self.closing:
            self.refresh()
        return not self.closing

    def refresh(self):
        self.dispatch(["snapshot"])

    def dispatch(self, args, credential=None):
        if self.busy or self.closing or (credential is not None and args != ["login-key-window"]):
            clear_key(credential)
            return
        self.busy = True
        self.tabs.set_sensitive(False)
        self.refresh_button.set_sensitive(False)

        def worker():
            ok, value = submit_key(credential) if args == ["login-key-window"] else run(args)
            tray_enabled = tray_preference() if args in (["snapshot"], ["read-settings"]) else None
            GLib.idle_add(self.done, args, ok, value, tray_enabled)

        try:
            threading.Thread(target=worker, daemon=True).start()
        except RuntimeError:
            clear_key(credential)
            self.done(args, False, None)

    def done(self, args, ok, value, tray_enabled=None):
        self.busy = False
        self.tabs.set_sensitive(True)
        self.refresh_button.set_sensitive(True)
        if args in (["snapshot"], ["read-settings"]):
            self.tray_enabled = tray_enabled
            if args == ["read-settings"]:
                self.notice.set_text("已刷新本次网络设置。后台刷新仍使用普通权限。" if ok else "未获得设置。请核对本机授权。")
            self.render(value if ok else self.state if args == ["read-settings"] else {})
            if not self.window.get_visible() and not self.hidden:
                self.check_tray()
            return False
        if args == ["login-window"] and ok:
            try:
                Gtk.show_uri_on_window(self.window, value, Gtk.get_current_event_time())
                value = "请在官方页面完成批准，然后刷新。"
            except GLib.Error:
                ok = False
        failure = "未确认操作。请核对本机权限、迁移状态及目标，刷新后再试。"
        if args[0] == "tray-start":
            failure = "无法核实桌面启动项。请检查个人启动应用目录或同名文件，不要修改其他应用的启动项。"
        if args == ["login-key-window"]:
            failure = "未能提交入网请求。请确认设备尚未登录，检查本机授权及设备密钥。"
        if args[0] == "probe":
            failure = "未确认回显设置。请核对采集器和在线设备，不能选择接收端或本机。"
        if args[0] == "path-window":
            failure = "选路未确认。请刷新，检查设备、入站权限和两端的 Full 核心版本。"
            if ok:
                self.edit_path = None
                value = "已更新本次连接的偏好。请在设备下方核对实际路径和对端状态。"
        if args[0] == "preset-window":
            failure = "未能更新预设。请核对当前设备、用户目录权限和预设条数。"
            value = "已更新本机预设，当前连接未改变。"
        self.notice.set_text(value if ok else failure)
        self.refresh()
        return False

    def request(self, title, *args):
        if self.busy or self.closing:
            return
        self.open()
        prompt = Gtk.MessageDialog(transient_for=self.window, modal=True,
                                   message_type=Gtk.MessageType.QUESTION, text=title)
        secret = None
        if args[0] == "read-settings":
            prompt.format_secondary_text("只读取一次本机设置，不修改网络。")
        elif args[0] == "tray-start":
            prompt.format_secondary_text("仅调整当前用户的桌面启动项，不修改系统服务或 VPN。桌面没有托盘时会打开窗口。")
        elif args[0] == "probe":
            prompt.format_secondary_text(
                "只重启采集进程，不切换 VPN。关闭后不再发起新测量。" if args[1] == "off" else
                "仅本次开机有效。只重启采集进程，获批并收到上报回执后每五分钟最多向此设备发送一个 ICMP 回显。"
                "超时率用于参考，无法反映具体业务丢包。请勿选择接收端。")
        elif args[0] == "preset-window":
            prompt.format_secondary_text("仅更新当前用户在本机的选路预设。有效期 30 天，不自动应用，也不会中断现有连接。")
        elif args[0] == "path-window":
            prompt.format_secondary_text(
                "停止本连接的择路测量，恢复核心的默认选路。" if args[3] == "off" else
                "双方都须在 Full 中同意使用同一台可信中继。每 2 秒比较直连和候选路径，可能短暂影响本连接。"
                "仅本次核心会话有效，不会更换系统出口。")
        elif args[0] == "monitor":
            prompt.format_secondary_text("仅管理本机采集器。新申请须在接收端批准，首次上报以网络面板为准。")
        elif args[0] == "login-window":
            prompt.format_secondary_text("将通过当前桌面的浏览器打开 Tailscale 官方登录页。")
        elif args == ("login-key-window",):
            prompt.format_secondary_text("填写 Tailscale 设备入网密钥（Auth Key）。仅本次提交，不保存密钥。")
            secret = Gtk.Entry()
            secret.set_visibility(False)
            secret.set_input_purpose(Gtk.InputPurpose.PASSWORD)
            secret.set_placeholder_text("Tailscale Auth Key")
            prompt.get_message_area().pack_start(secret, False, False, 0)
            secret.show()
            secret.grab_focus()
        else:
            prompt.format_secondary_text("这可能中断本机联网或远程访问。请确认已保存工作且可以从独立控制台恢复。")
        prompt.add_button("取消", Gtk.ResponseType.CANCEL)
        prompt.add_button("继续", Gtk.ResponseType.OK)
        prompt.set_default_response(Gtk.ResponseType.CANCEL)
        self.busy = True
        credential = None
        try:
            decision = prompt.run()
            if secret is not None and decision == Gtk.ResponseType.OK:
                if not 1 <= secret.get_text_length() <= 256:
                    self.notice.set_text("请填写有效的 Tailscale 设备入网密钥。")
                    return
                credential = bytearray(secret.get_text(), "ascii")
        except UnicodeEncodeError:
            self.notice.set_text("密钥中不能含有非 ASCII 字符。")
            return
        finally:
            if secret is not None:
                secret.set_text("")
            prompt.destroy()
            self.busy = False
        if decision == Gtk.ResponseType.OK:
            self.notice.set_text("正在更新本机预设…" if args[0] == "preset-window" else
                                 "正在核对桌面启动项…" if args[0] == "tray-start" else "正在请求本机授权并核对结果…")
            if credential is None:
                self.dispatch(list(args))
            else:
                self.dispatch(list(args), credential)

    def commands(self):
        state = self.state.get("State")
        if state == "Running":
            return [("断开连接", "disconnect"), ("退出登录", "logout")]
        if state == "Stopped":
            return [("连接", "connect"), ("退出登录", "logout")]
        if state == "NeedsLogin":
            actions = [("登录 Tailscale", "login-window")]
            if self.state.get("KeyLogin") is True:
                actions.append(("使用入网密钥", "login-key-window"))
            return actions
        return []

    def popup(self, _icon, number, timestamp):
        self.menu = Gtk.Menu()

        def add(title, callback=None):
            item = Gtk.MenuItem.new_with_label(title)
            if callback:
                item.connect("activate", lambda _: callback())
            else:
                item.set_sensitive(False)
            self.menu.append(item)

        add("Tailnet Observer · " + STATE.get(self.state.get("State"), "尚未核实"))
        add("打开客户端", lambda: self.open(0))
        if not self.busy:
            for title, cmd in self.commands():
                add(title, lambda t=title, c=cmd: self.request(t, c))
        self.menu.append(Gtk.SeparatorMenuItem())
        add("网络设备", lambda: self.open(1))
        add("网络设置", lambda: self.open(2))
        add("监控", lambda: self.open(3))
        add("退出客户端", self.finish)
        self.menu.show_all()
        self.menu.popup(None, None, None, None, number, timestamp)

    def startup_row(self, home):
        starts = self.tray_enabled
        if starts is None:
            row(home, "桌面启动项未核实", "保留现有文件，请检查当前用户的启动应用目录。")
            return
        title = "关闭" if starts else "开启"
        row(home, "登录桌面后启动托盘 · " + ("开" if starts else "关"), "只影响当前用户，后台 VPN 独立运行",
            button(title, lambda: self.request(title + "登录时启动托盘", "tray-start", "off" if starts else "on")))

    def render(self, data, repaint=False):
        # CLOCK_BOOTTIME includes suspend. Hidden windows and expired samples
        # do not bridge a long sleep or a change of profile.
        now = time.clock_gettime(time.CLOCK_BOOTTIME)
        elapsed = now - self.read_at if self.read_at is not None else 0
        before = {d["Passive"]["Slot"]: d["Passive"] for d in self.state.get("Devices", [])
                  if d.get("Passive")}
        if not repaint:
            self.read_at = now
            self.metrics = {}
        self.state = data
        for i, page in enumerate(self.pages):
            if i == 3 and data and hasattr(self, "address") and self.address.get_parent():
                # Keep text and keyboard focus during unchanged periodic reads.
                if self.monitor_key == self.monitor_signature(data):
                    continue
            for widget in page.get_children():
                page.remove(widget)
        state = data.get("State")
        current = data.get("Self") or {}
        name = current.get("Name") or "本机"
        desc = STATE.get(state, "无法确认本机 Full 服务")
        self.icon.set_tooltip_text("Tailnet Observer · " + desc)
        self.headline.set_text("   ·   ".join(s for s in (name, desc, current.get("IP")) if s))
        home, devices, prefs, monitor = self.pages
        if not data:
            row(home, "当前无法读取连接", "请核对 observer-tailscaled.service 是否已启动，或使用本机终端执行 tailnet-observer status。")
            self.startup_row(home)
            for page in (devices, prefs, monitor):
                row(page, "本机状态尚未核实", "服务恢复后请刷新。")
            self.tabs.show_all()
            return
        peers = data.get("Devices", [])
        versions = "客户端 " + (data.get("ClientVersion") or "未知") + "   ·   服务端 " + (data.get("ServerVersion") or "未确认")
        if data.get("ServerVersion") and data.get("ServerReceipt"):
            versions += "   ·   回执 " + data["ServerReceipt"]
        row(home, "本机 VPN", versions)
        actions = Gtk.Box(spacing=12)
        for title, cmd in self.commands():
            actions.pack_start(button(title, lambda t=title, c=cmd: self.request(t, c), cmd != "logout"), False, False, 0)
        home.pack_start(actions, False, False, 2)
        if state == "Running":
            row(home, "底层网络", data.get("Environment") or "未取得近 15 分钟内的核心记录。旧版可能不提供此项。")
        online = sum(p["State"] == "online" for p in peers)
        row(home, "网络设备", f"{len(peers)} 台可见 · {online} 台在线" if state == "Running" else "连接后查看设备", button("查看设备", lambda: self.open(1)))
        row(home, "网络设置", "DNS、子网路由、入站保护与出口节点", button("设置", lambda: self.open(2)))
        row(home, "采集器", COLLECTOR.get(data.get("Collector"), "进程状态未知"), button("管理监控", lambda: self.open(3)))
        self.startup_row(home)
        if not peers:
            row(devices, "暂无可见设备", "请检查本机连接和访问策略。")
        elif any(d.get("Passive") for d in peers):
            row(devices, "被动连接质量", "自动读取最近区间。入站按对端发往本机的隧道序号缺口估算，包含保活和迟到的影响。心跳 RTT 取中位数，缺少样本时留空。")
        transport = data.get("Transport") or {}
        paths = {p["peer"]: p for p in transport.get("Paths", [])}
        members = set(transport.get("Members", []))
        names = {d["IP"]: d["Name"] for d in peers}
        used = {r["id"] for p in paths.values() for r in p["relays"]}
        presets = transport.get("Presets")
        if presets and (presets["items"] or presets["hidden"]):
            row(devices, "本机选路预设", f'可用 {len(presets["items"])} 条 · 过期或设备不可用 {presets["hidden"]} 条',
                button("清除预设", lambda stamp=transport["Stamp"]:
                       self.request("清除当前账号和网络的全部预设？", "preset-window", stamp, "clear")))
        if self.edit_path and self.edit_path[0] != transport.get("Stamp"):
            self.edit_path = None
        for d in peers:
            ip = d["IP"]
            control = Gtk.Box(spacing=6)
            if d["Exit"] and not d["Selected"]:
                control.pack_start(button("设为出口", lambda a=ip: self.request("使用出口 " + a, "exit-node", a)), False, False, 0)
            if (data.get("Collector") == "active" and data.get("Probe") == "off" and
                    d["State"] == "online" and ip and ":" not in ip):
                control.pack_start(button("测量丢包", lambda a=ip: self.request("测量到 " + a + " 的回显丢包", "probe", a)), False, False, 0)
            if ip and data.get("Probe") == ip:
                control.pack_start(button("停止测量", self.probe_off), False, False, 0)
            status = PEER.get(d["State"], "未知") + (" · 当前出口" if d["Selected"] else "")
            sample = d.get("Passive") or {}
            if not repaint:
                self.metrics[ip] = passive_text(before.get(sample.get("Slot")), sample, elapsed)
            metrics = self.metrics.get(ip, "")
            route = "   ·   " + d["Route"] if d.get("Route") else ""
            hint = (ip or "地址未知") + route + ("\n" + metrics if metrics else "")
            policy = paths.get(ip)
            if policy:
                hint += "\n" + path_text(policy, names)
            if ip in members and (policy or (ip not in used and d["State"] == "online")):
                control.pack_start(button("选路", lambda target=ip: self.path_toggle(target)), False, False, 0)
            row(devices, d["Name"] + " · " + status, hint, control)
            if self.edit_path and self.edit_path[1] == ip:
                self.path_editor(devices, transport, peers, d, names, policy)
        if not data.get("Prefs"):
            row(prefs, "读取网络设置", "此设备限制了普通用户读取偏好。只授权本次查询。", button("授权读取", lambda: self.request("查看网络设置", "read-settings")))
        for field, cmd, title, note in OPTIONS if data.get("Prefs") else ():
            val = (data.get("Prefs") or {}).get(field)
            if val is None:
                row(prefs, title, "当前权限下未读取到设置")
                continue
            change = "关闭" if val else "开启"
            ctl = button(change, lambda t=change+title, c=cmd, v=val: self.request(t, c, "off" if v else "on"))
            if state not in ("Running", "Stopped") or field == "ExitLAN" and not val and not data["Prefs"]["HasExit"]:
                ctl.set_sensitive(False)
            row(prefs, title + (" · 开" if val else " · 关"), note, ctl)
        if (data.get("Prefs") or {}).get("HasExit"):
            row(prefs, "出口节点", "使用本机直接访问互联网", button("停用出口", lambda: self.request("停用出口节点", "exit-node", "off")))
        elif data.get("Prefs"):
            row(prefs, "出口节点", "从可用设备中选择", button("去选择", lambda: self.open(1)))
        if not hasattr(self, "address") or not self.address.get_parent():
            self.monitor_key = self.monitor_signature(data)
            can_start = data.get("Collector") in ("inactive", "failed") and state == "Running" and data.get("Probe", "off") == "off"
            active = data.get("Collector") == "active"
            self.monitor_status = caption(COLLECTOR.get(data.get("Collector"), "未核实"))
            monitor.pack_start(self.monitor_status, False, False, 0)
            tip = "请先登录并连接 VPN。" if state != "Running" else "输入接收端的 Tailnet IPv4。批准后自动上报，请在面板核对首报。"
            if active:
                tip = "启动进程后可能仍在等待批准，请在面板核对授权和首报。"
            monitor.pack_start(caption(tip, True), False, False, 0)
            self.address = Gtk.Entry()
            self.address.set_max_length(45)
            self.address.set_placeholder_text("接收端的 Tailnet IPv4")
            self.address.set_sensitive(can_start)
            monitor.pack_start(self.address, False, False, 0)
            apply_button = button("申请注册", self.enroll, True)
            apply_button.set_sensitive(can_start)
            monitor.pack_start(apply_button, False, False, 0)
            start = button("启动采集", lambda: self.request("启动采集", "monitor", "on"))
            start.set_sensitive(can_start)
            stop = button("停止采集", lambda: self.request("停止采集", "monitor", "off"))
            stop.set_sensitive(active)
            row(monitor, "已有注册", "继续使用本机已核实的目标", start)
            row(monitor, "暂停上报", "保留授权和现有 VPN，清除测量选择", stop)
            probe = data.get("Probe", "off")
            if probe == "off":
                row(monitor, "回显丢包 · 未开启", "启动采集后，在设备列表选择一个在线对端", button("查看设备", lambda: self.open(1)))
            else:
                target = probe if probe not in ("unknown", "unresolved") else "未核实"
                row(monitor, "回显目标 · " + target, "选择仅本次开机有效，实际发包以面板记录为准", button("关闭测量", self.probe_off))
        self.monitor_status.set_text(COLLECTOR.get(data.get("Collector"), "未核实") + "\n" + versions)
        self.tabs.show_all()

    @staticmethod
    def monitor_signature(data):
        return (data.get("Self"), data.get("State"), data.get("Collector"), data.get("Probe"))

    def path_toggle(self, ip):
        panel = self.state.get("Transport")
        if not panel or ip not in panel["Members"]:
            return
        choice = next((p for p in panel["Paths"] if p["peer"] == ip), {})
        self.edit_path = None if self.edit_path and self.edit_path[1] == ip else (
            panel["Stamp"], ip, choice.get("mode", "off"), [r["id"] for r in choice.get("relays", [])])
        self.render(self.state, repaint=True)

    def path_editor(self, parent, panel, peers, device, names, policy):
        stamp, ip, selected, picked = self.edit_path
        section = block(6)
        section.set_margin_start(14)
        parent.pack_start(section, False, False, 8)
        mode = Gtk.ComboBoxText()
        for value, title in PATH_MODES.items():
            mode.append(value, title)
        mode.set_active_id(selected)
        row(section, "此设备的连接路径", "本机选自动或手动，对端选配合。双方指定同一台运行 Observer DERP 的可信设备。", mode)
        choices = path_choices(panel, peers, ip)
        saved = path_preset(panel, peers, ip)
        if saved:
            def prefill():
                if self.edit_path and self.edit_path[:2] == (stamp, ip):
                    self.edit_path = (stamp, ip, saved[0], list(saved[1]))
                    self.render(self.state, repaint=True)
            row(section, "本机预设 · " + PATH_MODES[saved[0]], "、".join(names[r] for r in saved[1]) +
                " · 填入后需手动应用", button("填入预设", prefill))
        if panel.get("Presets") is not None and policy and device["State"] == "online":
            active = [r["id"] for r in policy["relays"]]
            if (policy["mode"], active) != saved and all(r in {d["IP"] for d in choices} for r in active):
                label = "将正在使用的设置保存为预设"
                title = label + " · " + device["Name"] + "\n" + PATH_MODES[policy["mode"]] + " · " + "、".join(names[r] for r in active)
                section.pack_start(button(label, lambda: self.request(title, "preset-window", stamp, ip,
                                                                      policy["mode"], *active)), False, False, 0)
        switches = []
        for d in choices:
            addr = d["IP"]
            check = Gtk.CheckButton.new_with_label(d["Name"] + "   " + addr)
            check.set_active(addr in picked)
            section.pack_start(check, False, False, 0)
            switches.append((addr, check))
        detail = caption("", True)

        def apply():
            if not self.edit_path or self.edit_path[:2] != (stamp, ip):
                return
            _, _, kind, relays = self.edit_path
            selected_names = [names[r] + " (" + r + ")" for r in relays]
            title = PATH_MODES[kind] + " · " + device["Name"] + " (" + ip + ")"
            if selected_names:
                title += "\n" + "、".join(selected_names)
            self.request(title, "path-window", stamp, ip, kind, *relays)

        submit = button("应用选路", apply, True)
        actions = Gtk.Box(spacing=10)
        actions.pack_start(detail, True, True, 0)
        actions.pack_end(submit, False, False, 0)
        section.pack_start(actions, False, False, 4)

        def changed(*_):
            kind = mode.get_active_id()
            if kind not in PATH_MODES:
                return
            enabled = kind != "off"
            checked = [a for a, c in switches if c.get_active()] if enabled else []
            previous = self.edit_path[3] if self.edit_path and self.edit_path[:2] == (stamp, ip) else []
            relays = [r for r in previous if r in checked] + [r for r in checked if r not in previous]
            limit = 1 if kind == "manual" else 3
            for _, check in switches:
                check.set_sensitive(enabled and (check.get_active() or len(relays) < limit))
            detail.set_text("恢复默认并停止测量" if not enabled else
                            "没有可选的在线设备" if not switches else
                            "仅选择一台可信中继" if kind == "manual" else "选择一至三台可信中继")
            submit.set_sensitive((enabled and device["State"] == "online" and 1 <= len(relays) <= limit)
                                 or (not enabled and bool(policy)))
            self.edit_path = (stamp, ip, kind, relays)

        mode.connect("changed", changed)
        for _, check in switches:
            check.connect("toggled", changed)
        changed()

    def probe_off(self):
        self.request("关闭回显丢包测量", "probe", "off")

    def enroll(self):
        from ipaddress import ip_address
        raw = self.address.get_text().strip()
        try:
            addr = ip_address(raw)
            if addr.version != 4 or not 0x64400000 <= int(addr) <= 0x647fffff or str(addr) != raw:
                raise ValueError()
        except ValueError:
            self.notice.set_text("请填写接收端的 Tailnet IPv4，不要填写网址、端口或令牌。")
            return
        self.request("向 " + raw + " 申请注册", "monitor", raw)


if __name__ == "__main__":
    if os.geteuid() == 0 or sys.argv[1:] not in (["desktop"], ["tray"]):
        sys.exit("请从普通桌面用户启动 tailnet-observer desktop。")
    app = Observer(sys.argv[1] == "tray")
    sys.exit(app.run([CLIENT]))
