package org.tailnetobserver.full;

import android.app.AlertDialog;
import android.widget.LinearLayout;

import org.json.JSONArray;
import org.json.JSONObject;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

// This panel belongs to a device detail snapshot. Retain the captured
// session and opaque choices through both dialogs, including on refresh.
final class PathPanel {
    private static final String[] MODES = {"off", "auto", "manual", "assist"};
    private static final String[] LABELS = {"默认路径", "自动择优", "手动指定", "配合对端"};
    private final MainActivity app;
    private final Ui ui;
    private final JSONObject peer;
    private final String key, session;
    private final JSONArray peers;
    private final Set<String> targets = new HashSet<>(), sites = new HashSet<>(), chosen = new HashSet<>();
    private JSONObject policy, preset;
    private final boolean canStore;

    PathPanel(MainActivity app, Ui ui, JSONObject frame, JSONObject peer) {
        this.app = app;
        this.ui = ui;
        this.peer = peer;
        key = peer.optString("PathKey");
        session = frame.optString("Session");
        peers = frame.optJSONArray("Peers");
        JSONObject saved = frame.optJSONObject("Presets");
        JSONArray items = saved == null ? null : saved.optJSONArray("items");
        for (int i = 0; items != null && i < items.length(); i++) {
            JSONObject item = items.optJSONObject(i);
            if (item != null && key.equals(item.optString("peer"))) preset = item;
        }
        canStore = items != null && (preset != null || items.length() + saved.optInt("hidden") < 8);
        JSONArray paths = frame.optJSONArray("Paths");
        for (int i = 0; paths != null && i < paths.length(); i++) {
            JSONObject entry = paths.optJSONObject(i);
            if (entry == null) continue;
            targets.add(entry.optString("peer"));
            if (key.equals(entry.optString("peer"))) policy = entry;
            JSONArray relays = entry.optJSONArray("relays");
            for (int j = 0; relays != null && j < relays.length(); j++) {
                JSONObject site = relays.optJSONObject(j);
                if (site == null) continue;
                sites.add(site.optString("id"));
                if (entry == policy) chosen.add(site.optString("id"));
            }
        }
    }

    private static String mode(String value) {
        for (int i = 0; i < MODES.length; i++) if (MODES[i].equals(value)) return LABELS[i];
        return "未知";
    }

    private static String reason(String value) {
        switch (value) {
            case "session_changed": return "会话已变化，重新测量";
            case "checking_direct": return "正在确认直连恢复";
            case "checking_relay": return "正在确认中继优势";
            case "manual": return "使用指定中继";
            case "relay_unavailable": return "中继未就绪或质量不足";
            case "assisting": return "跟随对端的选择";
            case "waiting_peer": return "等待对端选择共同中继";
            case "holding": return "短时保持，避免频繁切换";
            case "direct_recovered": return "直连已恢复";
            case "better_relay": return "内网中继持续更好";
            case "direct_better": return "直连质量更好";
            case "relaying": return "使用内网中继";
            case "cooldown": return "刚回到默认路径，继续观察";
            case "direct_unknown": return "没有可核实的直连样本";
            case "sampling": return "正在测量";
            case "native_preferred": return "直连未持续劣化";
            case "no_advantage": return "中继没有明显优势";
            default: return "正在确认路径";
        }
    }

    private static String state(String name) {
        switch (name) {
            case "ready": return "可用";
            case "waiting_peer": return "等待对端同意";
            case "probing": return "测量中";
            default: return "连接中";
        }
    }

    private String name(String ref) {
        for (int i = 0; i < peers.length(); i++) {
            JSONObject p = peers.optJSONObject(i);
            if (p != null && ref.equals(p.optString("PathKey"))) return p.optString("Name");
        }
        return "未识别的设备";
    }

    private static String metric(JSONObject q, String field, String unit) {
        if (q.isNull(field)) return "—";
        double n = q.optDouble(field);
        return (n > 0 && n < .1 ? "<0.1" : String.format(Locale.ROOT, "%.1f", n)) + unit;
    }

    private void quality(LinearLayout card, String name, JSONObject q, String hint) {
        if (q == null) return;
        String replies = q.optInt("sent") == 0 ? "—" : q.optInt("replies") + "/" + q.optInt("sent");
        ui.line(card, name + "   ·   回包 " + replies, 13, ui.text, true, 14);
        ui.line(card, "RTT " + metric(q, "rtt_ms", " ms") + "   超时率 " + metric(q, "loss_pct", "%") +
                "   抖动 " + metric(q, "jitter_ms", " ms"), 12, ui.hint, false, 5);
        if (!hint.isEmpty()) ui.line(card, hint, 12, ui.teal, false, 4);
    }

    void show(LinearLayout parent) {
        if (session.isEmpty() || peers == null || key.isEmpty() || policy == null && !peer.optBoolean("Online")) return;
        LinearLayout card = ui.panel(parent, 12);
        ui.line(card, "连接选路", 16, ui.text, true, 0);
        if (sites.contains(key)) {
            ui.line(card, "此设备已作为候选中继。为避免循环，连接它时始终使用默认路径。", 12, ui.hint, false, 8);
            return;
        }
        if (policy == null) {
            ui.line(card, "当前使用默认路径。双方可在 Full 选择同一台内网 DERP，一端自动择优或手动指定，另一端配合。", 13, ui.hint, false, 8);
        } else {
            String via = policy.optString("relay");
            String route = via.isEmpty() ? "默认路径" : "内网 DERP · " + name(via);
            ui.line(card, mode(policy.optString("mode")) + "   →   " + route, 14, ui.teal, true, 8);
            JSONObject hints = policy.optJSONObject("hints");
            JSONArray sites = hints == null ? null : hints.optJSONArray("relays");
            int seconds = hints == null ? 0 : hints.optInt("wait");
            String wait = seconds > 0 ? " · 采样时剩余约 " + seconds + " 秒" : "";
            ui.line(card, reason(policy.optString("reason")) + wait, 12, ui.hint, false, 4);
            quality(card, "直连", policy.optJSONObject("direct"), hints == null ? "" : hints.optString("direct"));
            JSONArray rs = policy.optJSONArray("relays");
            for (int i = 0; rs != null && i < rs.length(); i++) {
                JSONObject r = rs.optJSONObject(i);
                if (r != null) quality(card, name(r.optString("id")) + " · " + state(r.optString("state")), r.optJSONObject("quality"),
                        sites == null ? "" : sites.optString(i));
            }
            JSONObject delta = policy.optJSONObject("delta");
            if (!via.isEmpty() && hints != null && delta != null && delta.optInt("rounds") >= 6) {
                ui.line(card, "中继相对直连 · " + delta.optInt("rounds") + " 轮探测", 13, ui.text, true, 12);
                ui.line(card, "往返 " + change(delta,"rtt_ms"," ms") + "   超时率 " +
                        change(delta,"loss_points"," 个百分点") + "   抖动 " + change(delta,"jitter_ms"," ms"),
                        12, ui.hint, false, 6);
            }
            ui.line(card, "本次内网中继  ↑ " + policy.optLong("sent") + " 包   ↓ " + policy.optLong("received") +
                    " 包\n近 10 轮选路探测，分数越低越好。超时率不代表业务丢包率。", 12, ui.hint, false, 12);
        }
        ui.add(card, ui.button("选择连接路径", ui.tinted, ui.teal, v -> choose()), 14);
        if (!peer.optBoolean("Online")) return;
        JSONArray stored = preset == null ? null : preset.optJSONArray("relays");
        JSONArray active = new JSONArray();
        JSONArray current = policy == null ? null : policy.optJSONArray("relays");
        for (int i = 0; current != null && i < current.length(); i++) {
            JSONObject item = current.optJSONObject(i);
            if (item != null) active.put(item.optString("id"));
        }
        boolean matches = stored != null && policy != null && policy.optString("mode").equals(preset.optString("mode"))
                && active.toString().equals(stored.toString());
        if (stored != null) {
            StringBuilder note = new StringBuilder("本机预设 · ").append(mode(preset.optString("mode")));
            for (int i = 0; i < stored.length(); i++) note.append(" · ").append(name(stored.optString(i)));
            if (matches) note.append(" · 与本轮一致");
            ui.line(card, note.toString(), 13, ui.text, true, 12);
            if (!matches) ui.add(card, ui.button("填入预设并核对", ui.tinted, ui.teal, v -> review(stored)), 9);
        }
        if (!matches && policy != null && canStore && active.length() > 0)
            ui.add(card, ui.button(preset == null ? "保存本轮设置为预设" : "更新本机预设",
                    ui.tinted, ui.teal, v -> save(active)), 9);
    }

    private static String change(JSONObject delta, String field, String unit) {
        double value = delta.optDouble(field, Double.NaN);
        if (!Double.isFinite(value)) return "—";
        if (value == 0) return "持平";
        return (value < 0 ? "↓ " : "↑ ") + (Math.abs(value) < .1 ? "<0.1" :
                String.format(Locale.ROOT, "%.1f", Math.abs(value))) + unit;
    }

    private void review(JSONArray stored) {
        ArrayList<JSONObject> selected = new ArrayList<>();
        for (int i = 0; i < stored.length(); i++) {
            String id = stored.optString(i);
            for (int j = 0; j < peers.length(); j++) {
                JSONObject p = peers.optJSONObject(j);
                if (p != null && p.optBoolean("Online") && !targets.contains(id) && !id.equals(key)
                        && !id.isEmpty() && id.equals(p.optString("PathKey"))) selected.add(p);
            }
        }
        for (int i = 1; i < MODES.length; i++) {
            if (MODES[i].equals(preset.optString("mode")) && selected.size() == stored.length()
                    && !selected.isEmpty() && selected.size() <= (i == 2 ? 1 : 3)) {
                submit(i, selected);
                return;
            }
        }
        app.notice("部分候选已不可用，请重新选择路径");
    }

    private void save(JSONArray active) {
        String kind = policy.optString("mode");
        StringBuilder text = new StringBuilder(title(peer)).append(" · ").append(mode(kind));
        for (int i = 0; i < active.length(); i++) text.append("\n中继 · ").append(name(active.optString(i)));
        text.append("\n\n预设在本机保留 30 天，不会自动应用。可以在设置里清除。");
        try {
            String payload = new JSONObject().put("Kind","savePath").put("Key",key).put("Name",kind)
                    .put("Relays",active).put("Session",session).toString();
            app.change("保存选路预设？",text.toString(),"保存",payload);
        } catch (org.json.JSONException e) {
            app.notice("请刷新后再保存");
        }
    }

    private void choose() {
        if (!peer.optBoolean("Online")) {
            submit(0, new ArrayList<>());
            return;
        }
        new AlertDialog.Builder(app).setTitle("连接 " + peer.optString("Name"))
                .setItems(new String[]{"默认路径 · 停止选路测量", "自动择优 · 直连恢复后切回",
                        "手动指定 · 中继失效时回退", "配合对端 · 仅跟随已同意的中继"}, (d, i) -> {
                    if (i == 0) submit(i, new ArrayList<>());
                    else pick(i);
                }).setNegativeButton("取消", null).show();
    }

    private static String title(JSONObject p) {
        JSONArray a = p.optJSONArray("Addresses");
        return p.optString("Name") + (a != null && a.length() > 0 ? " · " + a.optString(0) : "");
    }

    private void pick(int mode) {
        ArrayList<JSONObject> choices = new ArrayList<>();
        ArrayList<String> names = new ArrayList<>();
        for (int i = 0; i < peers.length(); i++) {
            JSONObject p = peers.optJSONObject(i);
            if (p == null || !p.optBoolean("Online")) continue;
            String id = p.optString("PathKey");
            if (id.isEmpty() || id.equals(key) || targets.contains(id)) continue;
            choices.add(p);
            names.add(title(p));
        }
        if (choices.isEmpty()) {
            app.notice("暂无可用的其他在线设备，请先连接可信的内网 DERP");
            return;
        }
        boolean manual = mode == 2;
        boolean[] checked = new boolean[choices.size()];
        for (int i = 0; i < choices.size(); i++) checked[i] = chosen.contains(choices.get(i).optString("PathKey"));
        String[] rows = names.toArray(new String[0]);
        AlertDialog.Builder dialog = new AlertDialog.Builder(app)
                .setTitle(manual ? "选择一台可信中继" : "选择一至三台可信中继").setNegativeButton("取消", null);
        if (manual) {
            dialog.setItems(rows, (d, i) -> {
                ArrayList<JSONObject> selected = new ArrayList<>();
                selected.add(choices.get(i));
                submit(mode, selected);
            }).show();
            return;
        }
        AlertDialog list = dialog.setMultiChoiceItems(rows, checked, (d, i, selected) -> checked[i] = selected)
                .setPositiveButton("下一步", null).show();
        list.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v -> {
            ArrayList<JSONObject> selected = new ArrayList<>();
            for (int i = 0; i < checked.length; i++) if (checked[i]) selected.add(choices.get(i));
            if (selected.isEmpty() || selected.size() > 3) {
                app.notice("请选一至三台运行 Observer DERP 的设备");
                return;
            }
            list.dismiss();
            submit(mode, selected);
        });
    }

    private void submit(int index, ArrayList<JSONObject> relays) {
        if (index == 0 && policy == null) {
            app.notice("当前已使用默认路径");
            return;
        }
        JSONArray refs = new JSONArray();
        StringBuilder text = new StringBuilder(title(peer));
        for (JSONObject p : relays) {
            refs.put(p.optString("PathKey"));
            text.append("\n中继 · ").append(title(p));
        }
        text.append(index == 0 ? "\n\n停止该连接的选路探测，恢复默认路径。" :
                "\n\n请只选择运行 Observer DERP 的可信设备。双方同意后每 2 秒测量一次，会增加耗电和流量。仅本次连接有效，不会更换系统出口。");
        try {
            String payload = new JSONObject().put("Kind","path").put("Key",key).put("Name",MODES[index])
                    .put("Relays",refs).put("Session",session).toString();
            app.change(LABELS[index], text.toString(), "确认", payload);
        } catch (org.json.JSONException e) {
            app.notice("请刷新后重新选择");
        }
    }
}
