package org.tailnetobserver.full;

import static org.tailnetobserver.full.Ui.*;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.content.SharedPreferences;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.net.Uri;
import android.net.VpnService;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.text.Editable;
import android.text.InputType;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.View;
import android.view.WindowManager;
import android.view.inputmethod.InputMethodManager;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONArray;
import org.json.JSONObject;
import org.tailnetobserver.full.dev.R;
import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.text.DateFormat;
import java.util.Date;
import java.util.Locale;

public final class MainActivity extends Activity {
    private static final int VPN_PERMISSION = 101;
    private static final String[] SECTIONS = {"概览", "设备", "采集", "工具", "设置"};
    private static final String[] GLYPHS = {"home", "devices", "activity", "folder", "settings"};
    private ToolsPage tools;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private SharedPreferences prefs;
    private Ui ui;
    private ScrollView scroll;
    private LinearLayout body, nav, peerList;
    private EditText address, search;
    private AlertDialog keyPrompt;
    private JSONObject view = ObserverVpn.object("idle");
    private String state = "idle", version = "", selection = "", filter = "", draft = "";
    private String pendingMessage = "";
    private int screen, segment, lastScroll;
    private boolean consent, foreground, waiting;
    private final Runnable refresh = new Runnable() {
        @Override public void run() {
            if (!foreground) return;
            JSONObject next = ObserverVpn.view();
            if (next != view && !next.toString().equals(view.toString())) {
                String nextState = next.optString("State");
                boolean changed = !state.equals(nextState) || !view.optString("Session").equals(next.optString("Session"));
                boolean prefsChanged = !view.optString("Network").equals(next.optString("Network"))
                        || !view.optString("Report").equals(next.optString("Report"))
                        || !view.optString("Transport").equals(next.optString("Transport"));
                boolean reportChanged = prefsChanged || !view.optString("Receivers").equals(next.optString("Receivers"))
                        || !view.optString("Probes").equals(next.optString("Probes"));
                boolean toolsChanged = !view.optString("Tools").equals(next.optString("Tools"))
                        || !view.optString("Transfer").equals(next.optString("Transfer"));
                if (!view.optString("Session").equals(next.optString("Session"))) {
                    if (keyPrompt != null) keyPrompt.dismiss();
                    draft = ""; filter = ""; selection = ""; pendingMessage = "";
                }
                view = next;
                state = nextState;
                if ("revoked".equals(state) || "permission".equals(state)) rememberConsent(false);
                if ("idle".equals(state) || "revoked".equals(state)) {
                    selection = "";
                    draft = "";
                    filter = "";
                }
                if (screen == 1 && peerList != null && selection.isEmpty() && !changed) {
                    deviceList();
                } else if (changed || screen == 0 || screen == 1 || (screen == 4 && prefsChanged) ||
                        (screen == 3 && (toolsChanged || prefsChanged)) ||
                        (screen == 2 && reportChanged && (address == null || !address.hasFocus()))) {
                    render(false);
                }
            }
            handler.postDelayed(this, 900);
        }
    };

    @Override public void onCreate(Bundle saved) {
        super.onCreate(saved);
        ui = new Ui(this);
        tools=new ToolsPage(this,ui);
        prefs = getSharedPreferences("local", MODE_PRIVATE);
        consent = prefs.getBoolean("vpnApproved", false);
        version = Bridge.call("version");
        if (saved != null) screen = Math.max(0, Math.min(4, saved.getInt("page")));
        LinearLayout root = ui.box(false);
        root.setBackgroundColor(ui.bg);
        scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setVerticalScrollBarEnabled(false);
        body = ui.box(false);
        body.setPadding(ui.dp(18), ui.dp(18), ui.dp(18), ui.dp(24));
        scroll.addView(body, new ScrollView.LayoutParams(MATCH, AUTO));
        root.addView(scroll,new LinearLayout.LayoutParams(MATCH,0,1));
        ui.rule(root,0);
        nav = ui.box(true);
        nav.setBackgroundColor(ui.card);
        ui.pad(nav,8,6);
        root.addView(nav,ui.size(MATCH,AUTO));
        setContentView(root);
        route(screen);
    }

    @Override protected void onSaveInstanceState(Bundle out) {
        out.putInt("page",screen);
        super.onSaveInstanceState(out);
    }
    @Override protected void onResume() {
        super.onResume();
        foreground = ObserverVpn.visible = true;
        ObserverVpn.showTools=screen==3;
        if (consent && !ObserverVpn.started()) {
            try {
                if (ObserverVpn.occupied(this) || VpnService.prepare(this) != null) rememberConsent(false);
            } catch (RuntimeException e) { rememberConsent(false); }
        }
        view = ObserverVpn.view();
        state = view.optString("State","idle");
        render(false);
        ObserverVpn.wake();
        handler.removeCallbacks(refresh);
        handler.post(refresh);
    }
    @Override protected void onPause() {
        if (keyPrompt != null) keyPrompt.dismiss();
        foreground = ObserverVpn.visible = false;
        ObserverVpn.showTools=false;
        handler.removeCallbacks(refresh);
        super.onPause();
    }
    @Override public void onBackPressed() {
        if (screen == 1 && !selection.isEmpty()) {
            selection = "";
            render(true);
            scroll.post(() -> scroll.scrollTo(0,lastScroll));
        } else if (screen != 0) route(0);
        else super.onBackPressed();
    }
    void notice(String s) { Toast.makeText(this,s,Toast.LENGTH_SHORT).show(); }
    private void hideInput() {
        getSystemService(InputMethodManager.class).hideSoftInputFromWindow(body.getWindowToken(),0);
    }
    void route(int index) {
        hideInput();
        selection = "";
        pendingMessage = "";
        screen = index;
        ObserverVpn.showTools=foreground && screen==3;
        if (ObserverVpn.showTools) ObserverVpn.wake();
        nav.removeAllViews();
        for (int i=0;i<SECTIONS.length;i++) {
            int page=i;
            boolean active = page == screen;
            int color = active ? ui.teal : ui.hint;
            LinearLayout tab=ui.box(false);
            tab.setGravity(Gravity.CENTER);
            ui.pad(tab,1,6);
            ui.icon(tab,GLYPHS[i],color,22);
            TextView text=ui.line(tab,SECTIONS[i],12,color,active,3);
            text.setGravity(Gravity.CENTER);
            tab.setSelected(active);
            tab.setContentDescription(SECTIONS[i]);
            ui.touch(tab,active ? ui.tinted : ui.card,16,v -> route(page));
            ui.flex(nav,tab,i==0 ? 0 : 4);
        }
        render(true);
    }
    private void render(boolean top) {
        if (ObserverVpn.started() || screen == 2 || !draft.isEmpty()) getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_SECURE);
        int y = top ? 0 : scroll.getScrollY();
        body.removeAllViews();
        peerList = null; address = null; search = null;
        if (screen == 0) overview();
        else if (screen == 1) devices();
        else if (screen == 2) monitor();
        else if (screen == 3) tools.render(body,view);
        else settings();
        scroll.post(() -> scroll.scrollTo(0,y));
    }
    private LinearLayout row(LinearLayout parent,int top) {
        LinearLayout box = ui.box(true);
        ui.add(parent,box,top);
        return box;
    }
    void title(String name,String desc) {
        ui.line(body,name,25,ui.text,true,4);
        ui.line(body,desc,13,ui.hint,false,7);
    }
    void item(LinearLayout panel,String icon,String name,String desc,View.OnClickListener click) {
        LinearLayout r=row(panel,0);
        ui.pad(r,0,12);
        LinearLayout mark=ui.box(true);
        mark.setGravity(Gravity.CENTER);
        mark.setBackground(ui.shape(ui.tinted,11,0));
        ui.icon(mark,icon,ui.teal,20);
        r.addView(mark,ui.size(36,36));
        LinearLayout lines=ui.box(false);
        ui.flex(r,lines,12);
        ui.line(lines,name,15,ui.text,true,0);
        if (!desc.isEmpty()) ui.line(lines,desc,12,ui.hint,false,4);
        if (click!=null) {
            ui.icon(r,"next",ui.hint,18);
            ui.touch(r,ui.card,10,click);
        }
    }
    void value(LinearLayout box,String name,String detail,int top) {
        LinearLayout r = row(box,top);
        r.addView(ui.label(name,13,ui.hint,false),ui.size(AUTO,AUTO));
        TextView t = ui.label(detail,13,ui.text,true);
        t.setGravity(Gravity.END);
        ui.flex(r,t,10);
    }
    private void rememberConsent(boolean yes) {
        consent = yes;
        prefs.edit().putBoolean("vpnApproved",yes).apply();
    }
    private void prepare() {
        if (ObserverVpn.started() || waiting) return;
        if (ObserverVpn.occupied(this)) { notice("请先断开其他 VPN，再为本应用授权"); return; }
        try {
            Intent dialog = VpnService.prepare(this);
            if (dialog == null) {
                rememberConsent(true);
                render(false);
                notice("系统 VPN 已授权，尚未连接");
            } else {
                waiting = true;
                startActivityForResult(dialog,VPN_PERMISSION);
            }
        } catch (RuntimeException e) { waiting=false; notice("系统暂时无法授权 VPN"); }
    }
    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request,result,data);
        if (tools.result(request,result,data)) return;
        if (request != VPN_PERMISSION) return;
        waiting = false;
        boolean valid = false;
        try { valid = result == RESULT_OK && !ObserverVpn.occupied(this) && VpnService.prepare(this)==null; }
        catch (RuntimeException e) { valid = false; }
        rememberConsent(valid);
        // Consent never starts a node or opens an authentication URL.
        notice(valid ? "已授权。准备好后再连接 Tailnet" : "未获得 VPN 授权，网络保持原样");
        render(false);
    }
    private void connect() {
        if (ObserverVpn.started() || waiting) return;
        if (ObserverVpn.occupied(this)) { notice("检测到其他 VPN，请先断开"); return; }
        try {
            if (!consent || VpnService.prepare(this) != null) { rememberConsent(false); prepare(); return; }
            startForegroundService(new Intent(this,ObserverVpn.class).setAction(ObserverVpn.CONNECT));
            waiting = true;
            handler.postDelayed(() -> { waiting=false; if (foreground) render(false); },1200);
        } catch (RuntimeException e) { notice("暂时无法启动 VPN，请检查系统权限"); }
    }
    private void promptKey(String session) {
        if (!foreground || waiting || keyPrompt != null || !session.equals(view.optString("Session")) ||
                !"login".equals(state) || !view.optBoolean("KeyLogin")) return;
        EditText input = new EditText(this);
        input.setHint("Tailscale Auth Key");
        input.setSingleLine(true);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD |
                InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
        input.setImeOptions(android.view.inputmethod.EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        input.setSaveEnabled(false);
        input.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
        if (android.os.Build.VERSION.SDK_INT >= 29) {
            input.setImportantForContentCapture(View.IMPORTANT_FOR_CONTENT_CAPTURE_NO_EXCLUDE_DESCENDANTS);
        }
        LinearLayout pane = ui.box(false);
        ui.pad(pane, 24, 8);
        pane.addView(input);
        AlertDialog dialog = new AlertDialog.Builder(this).setTitle("使用入网密钥")
                .setMessage("请输入 Tailscale 设备密钥。密钥仅用于本次入网，请勿填写管理 API 令牌。")
                .setView(pane).setNegativeButton("取消", null).setPositiveButton("提交", null).create();
        if (dialog.getWindow() == null) return;
        dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        keyPrompt = dialog;
        dialog.setOnDismissListener(ignored -> {
            input.getText().clear();
            if (keyPrompt == dialog) keyPrompt = null;
        });
        dialog.show();
        input.requestFocus();
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(button -> {
            if (waiting || !foreground || !session.equals(ObserverVpn.view().optString("Session"))) {
                dialog.dismiss();
                return;
            }
            byte[] key = LoginUi.takeKey(input.getText());
            if (key == null) {
                input.setError("请填写完整的设备入网密钥");
                return;
            }
            input.getText().clear();
            dialog.dismiss();
            waiting = true;
            ObserverVpn.submitKey(session, key, result -> {
                waiting = false;
                if (!foreground || isFinishing()) return;
                notice("ok".equals(result) ? "已提交，请等待入网确认" : "未确认提交，请检查设备状态");
                ObserverVpn.wake();
            });
        });
    }

    void command(String action, String value) {
        if (waiting || !foreground) return;
        waiting = true;
        ObserverVpn.command(action, value, result -> {
            waiting = false;
            if (!foreground || isFinishing()) return;
            if ("login".equals(action)) {
                JSONObject current = ObserverVpn.view();
                if (!"login".equals(current.optString("State")) || !value.equals(current.optString("Session"))) return;
                if (!result.matches("https://login[.]tailscale[.]com/a/[A-Za-z0-9_-]{8,128}")) {
                    notice("官方登录页尚未就绪，请稍后重试");
                    return;
                }
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW,Uri.parse(result))
                            .addCategory(Intent.CATEGORY_BROWSABLE).addFlags(Intent.FLAG_ACTIVITY_NO_HISTORY));
                    ObserverVpn.loginOpened(value);
                } catch (RuntimeException e) { notice("无法打开官方登录页，请检查浏览器"); }
                return;
            }
            if (!"ok".equals(result)) {
                pendingMessage = "report".equals(action) ? "请填写当前网络中可见的接收端 IPv4 地址" : "操作未完成，请重新检查连接和授权";
                if ("control".equals(action) && value.contains("\"findReceivers\""))
                    pendingMessage="暂时无法查找。请确认连接稳定，至少间隔 10 秒再试。";
                if ("control".equals(action) && value.contains("\"useReceiver\""))
                    pendingMessage="选择已失效。请重新查找并核对设备。";
                if ("control".equals(action) && (value.contains("\"savePath\"") || value.contains("\"clearPaths\"")))
                    pendingMessage="预设未更新，请核对设备、当前设置和本机存储。";
                notice(pendingMessage);
            } else pendingMessage = "";
            render(false);
        });
    }
    private boolean connected() { return "connected".equals(state); }
    String request(String kind,String key,String name,boolean enabled) {
        try {
            return new JSONObject().put("Kind",kind).put("Key",key).put("Name",name)
                    .put("Enabled",enabled).put("Session",view.getString("Session")).toString();
        } catch (Exception e) { return ""; }
    }
    void change(String title,String desc,String label,String payload) {
        if(payload.isEmpty()) { notice("连接已改变，请重新选择");return; }
        confirm(title,desc,label,() -> command("control",payload));
    }
    private String summary() {
        switch (state) {
            case "connected": return "已连接";
            case "configuring": return "正在核实网络配置";
            case "settingsError": return "设置未生效";
            case "manualLogin": return "需要重新登录";
            case "profileMismatch": return "账号尚未确认";
            case "stopping": return "正在断开";
            case "starting": case "attach": return "正在连接";
            case "login": return LoginUi.from(view.optString("LoginStage")).title;
            case "approval": return "等待设备批准";
            case "offline": return "等待网络";
            case "unavailable": return "正在核对身份";
            case "tunnel": return "隧道未建立";
            case "failed": return "启动失败";
            case "revoked": return "授权已撤销";
            case "permission": return "需要授权";
            default: return "未连接";
        }
    }
    private String description() {
        switch (state) {
            case "connected": return ObserverVpn.scope(view);
            case "configuring": return "正在等待核心确认路由和 DNS。可在设置中调整。";
            case "settingsError": return "当前账号的网络配置未通过检查，未接管新路由。";
            case "manualLogin": return "自动连接已暂停，请手动连接并完成登录。";
            case "profileMismatch": return "当前节点与所选账号不符。未建立隧道或恢复采集，请断开后重新核对。";
            case "login": return LoginUi.from(view.optString("LoginStage")).description;
            case "approval": return "请由网络管理员批准此设备。";
            case "starting": case "attach": return "正在核对设备身份与可用路由。";
            case "offline": return "网络恢复后将自动重试。";
            case "failed": case "tunnel": return "请检查系统 VPN 权限和网络，再重新连接。";
            case "unavailable": return "未取得有效的本机状态，正在重新检查。";
            case "stopping": return "正在释放隧道和采集资源。";
            default: return consent ? "系统 VPN 已授权。连接后可用 Tailscale 账号登录。" :
                    "先授权系统 VPN，再连接到你的 Tailnet。";
        }
    }
    private JSONArray peers() {
        JSONArray a=view.optJSONArray("Peers");
        return a==null ? new JSONArray() : a;
    }
    private static String ip(JSONObject p) {
        JSONArray a=p.optJSONArray("Addresses");
        return a==null ? "" : a.optString(0,"");
    }
    private static String presence(JSONObject p) {
        if (p.optBoolean("Expired")) return "密钥过期";
        if (p.optBoolean("Active")) return "活跃";
        if (p.isNull("Online")) return "状态未知";
        return p.optBoolean("Online") ? "在线" : "离线";
    }
    private static String path(String type,String relay) {
        String name=relay.isEmpty() ? "" : " · "+relay;
        switch (type) {
            case "direct_ipv4":return "IPv4 直连";
            case "direct_ipv6":return "IPv6 直连";
            case "derp":return "DERP 中继"+name;
            case "peer_relay":return "节点中继"+name;
            case "mixed":return "多条路径";
            case "idle":return "空闲";
            case "offline":return "离线";
            case "expired":return "密钥过期";
            default:return "路径未知";
        }
    }
    private static String path(JSONObject p) {
        if (p.optBoolean("Expired")) return "不可用";
        if (!p.optBoolean("Active")) return "暂无活动路径";
        return path(p.optString("Path"),p.optString("Relay"));
    }
    private static String clock(long when) {
        return when <= 0 ? "暂无回执" : DateFormat.getTimeInstance(DateFormat.MEDIUM).format(new Date(when));
    }
    private static String number(double n) {
        return String.format(Locale.ROOT, n < 1 ? "%.2f" : "%.1f", n);
    }
    static String bytes(long n) {
        if (n < 0) return "—";
        if (n < 1024) return n + " B";
        int unit = 0;
        double amount = n;
        while (amount >= 1024 && unit < 6) {amount /= 1024; unit++;}
        return number(amount) + " " + new String[]{"B","KiB","MiB","GiB","TiB","PiB","EiB"}[unit];
    }
    private String quality(JSONObject q) {
        if (q==null) return "等待被动样本";
        String loss=q.isNull("loss_percent") ? "" : "估算丢包 "+number(q.optDouble("loss_percent"))+"%";
        JSONArray paths=q.optJSONArray("paths");
        if (paths==null || paths.length()==0) return loss.isEmpty() ? "样本不足" : loss;
        JSONObject p=paths.optJSONObject(0);
        return "RTT "+number(p.optDouble("p50_ms"))+" ms" + (loss.isEmpty() ? "" : "   "+loss);
    }
    private LinearLayout stat(String label,String value) {
        LinearLayout b=ui.box(false);
        ui.line(b,value,22,ui.text,true,0);
        ui.line(b,label,12,ui.hint,false,4);
        return b;
    }
    private void overview() {
        LinearLayout brand=row(body,2);
        ImageView logo=new ImageView(this);
        logo.setImageResource(R.drawable.observer);
        brand.addView(logo,ui.size(34,34));
        ui.flex(brand,ui.label("Tailnet Observer",19,ui.text,true),10);
        brand.addView(ui.pill("Full",ui.teal,ui.tinted));
        LinearLayout hero=ui.box(false);
        hero.setBackground(ui.shape(INK,23,0));
        ui.pad(hero,20,20);
        ui.add(body,hero,20);
        LinearLayout headline=row(hero,0);
        LinearLayout info=ui.box(false);
        ui.flex(headline,info,0);
        ui.line(info,connected() ? view.optString("Name","本机") : "本机网络",13,PALE,false,0);
        ui.line(info,summary(),28,WHITE,true,5);
        headline.addView(new Orbit(this,connected()),ui.size(82,70));
        ui.line(hero,description(),13,PALE,false,7);
        if (connected()) {
            JSONObject plan=view.optJSONObject("Plan");
            JSONArray local=plan==null ? null : plan.optJSONArray("Local");
            if (local!=null && local.length()>0) {
                String addr=local.optString(0);
                LinearLayout ip=row(hero,8);
                ui.pad(ip,0,7);
                ui.flex(ip,ui.label(addr,16,LIME,true),0);
                ui.icon(ip,"copy",LIME,19);
                ui.touch(ip,INK,8,v -> copy(addr));
            }
        }
        if ("failed".equals(version)) {
            ui.line(hero,"核心未加载，请重新安装完整开发包。",14,LIME,true,16);
        } else if (!ObserverVpn.started()) {
            ui.add(hero,ui.button(consent ? "连接 Tailnet" : "授权系统 VPN",LIME,INK,v -> {
                if (consent) connect(); else prepare();
            }),17);
        } else if (!"stopping".equals(state)) {
            if ("login".equals(state)) {
                LoginUi login = LoginUi.from(view.optString("LoginStage"));
                String session = view.optString("Session");
                if (!login.button.isEmpty() && !session.isEmpty()) {
                    ui.add(hero,ui.button(login.button,LIME,INK,v -> command("login",session)),16);
                }
                if (view.optBoolean("KeyLogin") && !session.isEmpty()) {
                    ui.add(hero, ui.button("使用入网密钥",0xff21534d,WHITE,v -> promptKey(session)),12);
                }
            }
            ui.add(hero,ui.button(connected() ? "断开连接" : "停止连接",0xff21534d,WHITE,v -> command("stop","")),12);
        }
        if (!connected()) {
            LinearLayout steps=ui.panel(body,15);
            ui.line(steps,"连接准备",16,ui.text,true,0);
            step(steps,"1","系统 VPN 授权",consent ? "已授权" : "待授权",consent);
            ui.rule(steps,0);
            String status = "login".equals(state) ? LoginUi.from(view.optString("LoginStage")).step :
                    "approval".equals(state) ? "待批准" : "starting".equals(state) || "attach".equals(state) ? "连接中" : "未连接";
            step(steps,"2","加入 Tailnet",status,false);
            ui.rule(steps,0);
            step(steps,"3","开启监控采集","可选",false);
            LinearLayout rules=ui.panel(body,14);
            ui.pad(rules,16,4);
            item(rules,"globe","网络设置","默认只连接 Tailnet 设备。再次连接会恢复本账号的选择。",v -> route(4));
            return;
        }
        JSONArray a=peers();
        int active=0,direct=0,relays=0;
        for(int i=0;i<a.length();i++){
            JSONObject p=a.optJSONObject(i);
            if(p.optBoolean("Active")) active++;
            String k=p.optString("Path");
            if(k.startsWith("direct_")) direct++;
            if("derp".equals(k) || "peer_relay".equals(k)) relays++;
        }
        LinearLayout counts=ui.panel(body,15);
        LinearLayout metrics=row(counts,0);
        ui.flex(metrics,stat("可见",String.valueOf(a.length())),0);
        ui.flex(metrics,stat("活跃",String.valueOf(active)),4);
        ui.flex(metrics,stat("直连",String.valueOf(direct)),4);
        ui.flex(metrics,stat("中继",String.valueOf(relays)),4);
        LinearLayout recent=ui.panel(body,14);
        LinearLayout head=row(recent,0);
        ui.flex(head,ui.label("当前连接",16,ui.text,true),0);
        TextView all=ui.label("全部设备  ›",13,ui.teal,true);
        ui.pad(all,4,6);
        ui.touch(all,ui.card,8,v -> route(1));
        head.addView(all);
        if(!view.optBoolean("Measured")) ui.line(recent,"核心样本暂不可用，仅显示状态快照。",13,ui.warn,false,8);
        if(active==0) ui.line(recent,"尚无活跃连接，设备仍可能在线。",13,ui.hint,false,14);
        for(int i=0;i<Math.min(3,active);i++) peerRow(recent,a.optJSONObject(i));
        LinearLayout server=ui.panel(body,14);
        ui.pad(server,16,4);
        item(server,"activity","监控采集",reportTitle(view.optJSONObject("Report")),v -> route(2));
    }
    private void step(LinearLayout parent,String index,String name,String tag,boolean done) {
        LinearLayout r=row(parent,0);
        ui.pad(r,0,13);
        TextView bullet=ui.label(done ? "✓":index,13,done ? INK : ui.hint,true);
        bullet.setGravity(Gravity.CENTER);
        bullet.setBackground(ui.shape(done ? LIME : ui.bg,14,0));
        r.addView(bullet,ui.size(26,26));
        ui.flex(r,ui.label(name,14,ui.text,false),10);
        r.addView(ui.label(tag,13,done ? ui.teal : ui.hint,done));
    }
    private void devices() {
        if (!selection.isEmpty()) {
            JSONArray peers=peers();
            for(int i=0;i<peers.length();i++){
                JSONObject p=peers.optJSONObject(i);
                if(selection.equals(peerKey(p))) { detail(p); return; }
            }
            selection="";
        }
        title("网络设备",connected() ? "当前网络 · "+peers().length()+" 台可见设备" : "查看设备的连接路径、收发流量和质量");
        if(!connected()) {
            empty("devices","连接后查看设备","这里只显示本机在当前 Tailnet 内可见的设备。");
            return;
        }
        search=field("按设备名称或 IP 搜索",filter);
        ui.add(body,search,16);
        LinearLayout tabs=row(body,12);
        String[] names={"全部","活跃","离线","过期"};
        for(int i=0;i<names.length;i++) {
            int k=i;
            TextView t=ui.label(names[i],13,i==segment ? ui.teal:ui.hint,i==segment);
            t.setGravity(Gravity.CENTER);
            t.setMinHeight(ui.dp(40));
            ui.touch(t,i==segment ? ui.tinted : ui.card,12,v -> {segment=k; hideInput(); render(false);});
            ui.flex(tabs,t,i==0 ? 0:5);
        }
        peerList=ui.panel(body,12);
        ui.pad(peerList,14,5);
        deviceList();
        search.addTextChangedListener(new Watch(){
            @Override public void afterTextChanged(Editable e) {filter=e.toString(); deviceList();}
        });
    }
    private void deviceList() {
        if(peerList==null)return;
        peerList.removeAllViews();
        JSONArray a=peers();
        for(int i=0;i<a.length();i++){
            JSONObject p=a.optJSONObject(i);
            String name=p.optString("Name");
            if(segment==1&&!p.optBoolean("Active")||segment==2&&!"离线".equals(presence(p))||segment==3&&!p.optBoolean("Expired"))continue;
            String hay=name+" "+p.optJSONArray("Addresses");
            if(!hay.toLowerCase(Locale.ROOT).contains(filter.trim().toLowerCase(Locale.ROOT)))continue;
            if(peerList.getChildCount()>0) ui.rule(peerList,0);
            peerRow(peerList,p);
        }
        if(peerList.getChildCount()==0){
            TextView label=ui.line(peerList,a.length()>0 ? "没有匹配的设备" : "当前网络未提供可见对端",14,ui.hint,false,0);
            ui.pad(label,4,18);
        }
    }
    private String peerKey(JSONObject p) { return p.optString("Key"); }
    private void peerRow(LinearLayout parent,JSONObject p) {
        LinearLayout row=ui.box(false);
        ui.pad(row,1,13);
        ui.add(parent,row,0);
        LinearLayout r=row(row,0);
        TextView t=ui.label(p.optString("Name"),16,ui.text,true);
        ui.flex(r,t,0);
        int color=p.optBoolean("Expired") ? ui.warn : p.optBoolean("Online")||p.optBoolean("Active") ? ui.teal:ui.hint;
        r.addView(ui.label(presence(p),12,color,true));
        ui.icon(r,"next",ui.hint,16);
        ui.line(row,(ip(p).isEmpty() ? "" : ip(p)+"   ·   ")+path(p),13,ui.hint,false,5);
        JSONObject traffic=p.optJSONObject("Interval");
        if(traffic!=null) {
            ui.line(row,p.optInt("Seconds")+" 秒    ↑ "+bytes(traffic.optLong("tx_bytes",-1))+
                    "     ↓ "+bytes(traffic.optLong("rx_bytes",-1)),13,ui.teal,false,6);
        }
        if(p.optBoolean("Active"))ui.line(row,quality(p.optJSONObject("Quality")),12,ui.hint,false,4);
        ui.touch(row,ui.card,10,v -> {
            boolean fromHome=screen==0;
            if (fromHome) route(1);
            lastScroll=fromHome ? 0 : scroll.getScrollY();
            selection=peerKey(p);
            hideInput();
            render(true);
        });
    }
    private void detail(JSONObject p) {
        TextView back=ui.line(body,"‹   全部设备",14,ui.teal,true,0);
        ui.pad(back,1,12);
        ui.touch(back,ui.bg,8,v -> onBackPressed());
        title(p.optString("Name"),presence(p)+"   ·   "+path(p));
        LinearLayout addr=ui.panel(body,16);
        ui.line(addr,"Tailnet 地址",15,ui.text,true,0);
        JSONArray ips=p.optJSONArray("Addresses");
        if (ips==null||ips.length()==0) ui.line(addr,"未提供",13,ui.hint,false,10);
        else for (int i=0;i<ips.length();i++) {
            String ip=ips.optString(i);
            LinearLayout r=row(addr,8);
            ui.pad(r,0,6);
            ui.flex(r,ui.label(ip,14,ui.teal,false),0);
            ui.icon(r,"copy",ui.teal,18);
            ui.touch(r,ui.card,8,v -> copy(ip));
        }
        pathTimeline(p);
        LinearLayout traffic=ui.panel(body,12);
        ui.line(traffic,"收发流量",16,ui.text,true,0);
        traffic(traffic,"最近 "+p.optInt("Seconds")+" 秒",p.optJSONObject("Interval"));
        traffic(traffic,"本次计数周期累计",p.optJSONObject("Totals"));
        if(p.isNull("Interval"))ui.line(traffic,"至少需要两次连续采样。重连后会重新计算。",12,ui.hint,false,10);
        LinearLayout q=ui.panel(body,12);
        ui.line(q,"连接质量",16,ui.text,true,0);
        JSONObject stats=p.optJSONObject("Quality");
        if(stats==null)ui.line(q,"还没有足够的被动样本。",13,ui.hint,false,10);
        else {
            value(q,"入站估算丢包",stats.isNull("loss_percent") ? "样本不足" : number(stats.optDouble("loss_percent"))+"%",12);
            if(stats.optLong("positions")>0) value(q,"缺失 / 序列位置",stats.optLong("missing")+" / "+stats.optLong("positions"),9);
            JSONArray paths=stats.optJSONArray("paths");
            if(paths!=null)for(int i=0;i<paths.length();i++) {
                JSONObject m=paths.optJSONObject(i);
                value(q,"心跳采样路径",path(m.optString("path"),""),12);
                value(q,"RTT 中位数",number(m.optDouble("p50_ms"))+" ms",9);
                value(q,"抖动",m.isNull("jitter_ms") ? "样本不足" : number(m.optDouble("jitter_ms"))+" ms",9);
                value(q,"心跳应答",m.optInt("count")+" 次",9);
            }
            if(stats.optBoolean("limited"))ui.line(q,"仅保留最近一组连续心跳。",12,ui.warn,false,10);
        }
        ui.line(q,"来自隧道序列和心跳。估算丢包可能受乱序影响，无法推算某个应用的丢包率。",12,ui.hint,false,12);
        JSONArray trend=p.optJSONArray("Trend");
        if(trend!=null && trend.length()>0) {
            LinearLayout metrics=ui.panel(body,12);
            ui.line(metrics,"被动质量趋势",16,ui.text,true,0);
            ui.line(metrics,"最近 15 分钟 · 仅显示有样本的时间段",12,ui.hint,false,6);
            metric(metrics,trend,"Loss","入站估算丢包","%");
            metric(metrics,trend,"RTT","心跳 RTT"," ms");
            metric(metrics,trend,"Jitter","抖动"," ms");
        }
        new PathPanel(this,ui,view,p).show(body);
        probes(p);
        JSONArray recent=p.optJSONArray("Recent");
        if(recent!=null && recent.length()>0) {
            LinearLayout changes=ui.panel(body,12);
            ui.line(changes,"最近的路径变化",16,ui.text,true,0);
            for(int i=0;i<recent.length();i++){
                JSONObject e=recent.optJSONObject(i);
                String from=e.optBoolean("Initial") ? "首次观测" : path(e.optString("From"),e.optString("PreviousRelay"));
                String kind=e.optString("Direct");
                String event="first".equals(kind) ? "首次建立直连" : "restored".equals(kind) ? "恢复直连" : "路径变化";
                ui.line(changes,clock(e.optLong("At"))+"   "+event,13,ui.text,true,12);
                ui.line(changes,from+" → "+path(e.optString("To"),e.optString("Relay")),12,ui.hint,false,4);
            }
        }
        if(!p.optBoolean("Expired")&&ip(p).contains(".")) {
            ui.add(body,ui.button("填入采集接收端",ui.tinted,ui.teal,v -> {draft=ip(p);route(2);}),15);
        }
    }
    private void metric(LinearLayout box,JSONArray points,String key,String label,String unit){
        double max=0; int count=0;
        for (int i=0;i<points.length();i++){
            JSONObject p=points.optJSONObject(i);
            if (p!=null && !p.isNull(key)) {max=Math.max(max,p.optDouble(key));count++;}
        }
        if(count==0)return;
        String caption="峰值 "+number(max)+unit+" · "+count+" 次";
        value(box,label,caption,14);
        box.addView(new MetricStrip(ui,points,key,System.currentTimeMillis(),max,label+caption),ui.size(MATCH,46));
    }
    private void pathTimeline(JSONObject p) {
        LinearLayout box=ui.panel(body,12);
        ui.line(box,"最近 15 分钟",16,ui.text,true,0);
        LinearLayout bar=row(box,9);
        long end=System.currentTimeMillis()/60000;
        JSONArray cells=p.optJSONArray("Timeline");
        java.util.ArrayList<String> details=new java.util.ArrayList<>();
        for(int i=0;i<15;i++) {
            long at=(end-14+i)*60000L;
            String state="",relay=""; int count=0;
            if(cells!=null)for(int j=0;j<cells.length();j++){
                JSONObject m=cells.optJSONObject(j);
                if(m.optLong("At")==at){state=m.optString("Path");relay=m.optString("Relay");count=m.optInt("Switches");break;}
            }
            String text=clock(at)+"   "+(state.isEmpty()?"未采样":path(state,relay))+(count>0?"  ·  "+count+" 次变化":"");
            details.add(0,text);
            int color=state.startsWith("direct")?ui.teal:("derp".equals(state)||"peer_relay".equals(state))?ui.warn:
                    "mixed".equals(state)?0xff8175d7:("expired".equals(state)||"offline".equals(state))?ui.bad:
                    state.isEmpty()?ui.line:"idle".equals(state)?ui.tinted:ui.hint;
            View cell=new View(this);
            cell.setBackground(ui.shape(color,4,0));
            cell.setContentDescription(text);
            LinearLayout.LayoutParams lp=ui.size(0,24);
            lp.weight=1; lp.leftMargin=i==0?0:ui.dp(3);bar.addView(cell,lp);
        }
        value(box,"14 分钟前","当前分钟",5);
        ui.line(box,"绿 · 直连      橙 · 中继      紫 · 多路径      红 · 离线或过期",12,ui.hint,false,9);
        ui.add(box,ui.button("查看逐分钟记录",ui.tinted,ui.teal,v ->
                new AlertDialog.Builder(this).setTitle("路径与采样记录").setItems(details.toArray(new String[0]),null)
                .setPositiveButton("关闭",null).show()),13);
    }
    private void probes(JSONObject peer) {
        JSONArray all=view.optJSONArray("Probes");
        int n=all==null?0:all.length();
        boolean selected=false;
        for(int i=0;i<n;i++){
            JSONObject p=all.optJSONObject(i);
            if(peer!=null && !peerKey(peer).equals(p.optString("Key")))continue;
            selected=true;
            LinearLayout box=ui.panel(body,14);
            ui.line(box,"主动测量 · "+p.optString("Name"),16,ui.text,true,0);
            value(box,"探测超时率",p.isNull("Loss") ? "暂无有效样本" : number(p.optDouble("Loss"))+"%",12);
            value(box,"回包 / 超时",p.optInt("Received")+" / "+p.optInt("Timeout"),8);
            JSONArray results=p.optJSONArray("Results");
            if(results!=null)for(int j=results.length()-1;j>=0;j--){
                JSONObject r=results.optJSONObject(j);
                String text=!r.isNull("RTT")?number(r.optDouble("RTT"))+" ms":
                        "timeout".equals(r.optString("Outcome"))?"超时":"未计入";
                value(box,clock(r.optLong("At")),text,7);
            }
            ui.line(box,"最近 12 次本机结果。防火墙也可能导致超时，不能当作业务丢包率。",12,ui.hint,false,10);
        }
        if(peer==null && n==0){
            JSONObject report=view.optJSONObject("Report");
            if(report!=null && "reporting".equals(report.optString("State")))
                ui.add(body,ui.button("选择测量对端",ui.tinted,ui.teal,v -> route(1)),14);
        }
        if(selected) {
            String payload=request("passive","","",false);
            ui.add(body,ui.button("恢复被动采集",ui.tinted,ui.teal,v ->
                change("结束本轮测量？","将清除本轮对端选择和本机预览，保留已经上报的历史。","结束测量",payload)),14);
        }else if(peer!=null && peer.optBoolean("ProbeEligible")){
            boolean add=n==1;
            String payload=request("probe",peerKey(peer),"",add);
            String label=add ? "添加第二台测量设备" : n==2?"替换测量对端":"测量这个对端";
            ui.add(body,ui.button(label,ui.tinted,ui.teal,v ->
                    change(label+"？",peer.optString("Name")+" · "+(add?"与原设备轮换。":n==2?"替换此前的两台设备。":"")+
                    "本轮会重启采集并核对授权。每台每 5 分钟至多一次 ICMP，合计每小时至多 12 次。可能影响路径选择。停止连接后清除测量选择。","开始测量",payload)),14);
        }
    }
    private void traffic(LinearLayout panel,String label,JSONObject t) {
        if(t==null)return;
        ui.line(panel,label,12,ui.hint,false,13);
        value(panel,"发送",bytes(t.optLong("tx_bytes",-1))+"   ·   "+t.optLong("tx_packets")+" 包",7);
        value(panel,"接收",bytes(t.optLong("rx_bytes",-1))+"   ·   "+t.optLong("rx_packets")+" 包",7);
    }
    private void copy(String ip) {
        getSystemService(ClipboardManager.class).setPrimaryClip(ClipData.newPlainText("Tailnet IP",ip));
        notice("已复制地址");
    }
    void empty(String icon,String title,String desc) {
        LinearLayout card=ui.panel(body,22);
        ui.pad(card,21,26);
        LinearLayout mark=ui.box(true);
        mark.setGravity(Gravity.CENTER);
        mark.setBackground(ui.shape(ui.tinted,18,0));
        ui.icon(mark,icon,ui.teal,28);
        card.addView(mark,ui.size(52,52));
        ui.line(card,title,19,ui.text,true,19);
        ui.line(card,desc,14,ui.hint,false,9);
        ui.add(card,ui.button("返回概览",INK,LIME,v -> route(0)),20);
    }
    private abstract static class Watch implements TextWatcher {
        public void onTextChanged(CharSequence s,int start,int before,int count) {}
        public void beforeTextChanged(CharSequence s,int start,int count,int after) {}
    }
    EditText field(String hint,String content) {
        EditText field=new EditText(this);
        field.setBackground(ui.shape(ui.card,12,ui.line));
        ui.pad(field,14,12);
        field.setMinHeight(ui.dp(50));
        field.setHint(hint);
        field.setText(content);
        field.setSingleLine(true);
        field.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS | InputType.TYPE_TEXT_VARIATION_VISIBLE_PASSWORD);
        field.setImeOptions(android.view.inputmethod.EditorInfo.IME_ACTION_DONE | android.view.inputmethod.EditorInfo.IME_FLAG_NO_PERSONALIZED_LEARNING);
        field.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
        field.setTextColor(ui.text);
        field.setTextSize(14);
        field.setHintTextColor(ui.hint);
        return field;
    }
    private String reportTitle(JSONObject report) {
        String state=report==null ? "" : report.optString("State");
        switch(state) {
            case "verifying":return "正在核验接收端";
            case "pending":return "等待管理员批准";
            case "reconnecting":return "正在重连接收端";
            case "approved":return "已批准，等待首次回执";
            case "reporting":return ReceiptGap.stale(report.optLong("LastAck"),System.currentTimeMillis())
                    ? "上次回执已超过 90 秒或时钟异常，请核对" : "已收到上报回执";
            case "delayed":return "上报延迟，正在等待恢复";
            case "denied":return "申请已拒绝、过期或撤销";
            case "rejected":return "接收端拒绝上报，采集已停止";
            case "storageError":return "采集已停止，无法保存停用状态";
            case "mismatch":return "无法核实接收端或本机身份";
            case "unavailable":return "暂时无法上报，请核对地址并重试";
            default:return "未开启";
        }
    }
    private void receiptEvidence(LinearLayout card) {
        JSONObject gap = view.optJSONObject("ReceiptGap");
        if (gap == null) return;
        long age = android.os.SystemClock.elapsedRealtime() - gap.optLong("AsOf");
        if (age < 0 || age >= ReceiptGap.KEEP_MS) return;
        long start = gap.optLong("From"), end = gap.optLong("To");
        DateFormat stamp = DateFormat.getDateTimeInstance(DateFormat.SHORT, DateFormat.MEDIUM);
        ui.line(card,"回执间隔较长，可能与手机休眠有关",14,ui.text,true,16);
        ui.line(card,"R09 v1 · 低置信度 · 本机采集器 → 当前接收端",12,ui.hint,false,4);
        ui.line(card,stamp.format(new Date(start))+" 至 "+stamp.format(new Date(end))+
                "，相邻采样相隔 "+((end-start)/1000)+" 秒。系统时钟显示约 "+(gap.optLong("Sleep")/1000)+
                " 秒处于深度睡眠。",13,ui.text,false,7);
        String after = gap.optBoolean("LaterReceipt") ? "随后收到回执，可能来自补传。" : "尚未观察到后续回执。";
        ui.line(card,after+"接收端故障或网络变化也可能影响上报，不能由此判断 VPN 中断。请对照服务端历史和手机后台限制。",12,ui.hint,false,6);
    }

    private void searchReceivers() {
        hideInput();
        if(address!=null)address.clearFocus();
        command("control",request("findReceivers","","",false));
    }
    private void receiverPanel(JSONObject search) {
        if(search==null)return;
        String stage=search.optString("State");
        LinearLayout card=ui.panel(body,14);
        ui.line(card,"同网接收端",16,ui.text,true,0);
        if("checking".equals(stage)){
            ui.line(card,"正在核对在线的 Observer 接收端…",14,ui.teal,false,10);
            ui.add(card,ui.button("取消查找",ui.tinted,ui.teal,
                    v -> command("control",request("cancelDiscovery","","",false))),12);
            return;
        }
        JSONArray choices=search.optJSONArray("Choices");
        if("choose".equals(stage)&&choices!=null&&choices.length()>0){
            ui.line(card,"已核验服务，点选设备申请采集。结果保留 1 分钟。",13,ui.hint,false,8);
            for(int i=0;i<choices.length();i++){
                JSONObject choice=choices.optJSONObject(i);
                if(choice==null)continue;
                String key=choice.optString("Key");
                String name=choice.optString("Name"), ip=choice.optString("Address");
                if(key.isEmpty()||ip.isEmpty()||name.isEmpty())continue;
                String payload=request("useReceiver",key,"",false);
                item(card,"activity",name,ip+"  ·  已核验",v -> change("申请监控采集？",
                        name+"  ·  "+ip+"\n\n管理员批准后，上报此手机可见的设备状态、连接路径、收发统计和质量，不含通信内容。下次会在同一身份下恢复。","申请并开启",payload));
            }
        }else{
            String text="首次配置可直接查找，无需记住地址。只核对当前网络中使用默认名称或服务标签的在线设备。";
            if("empty".equals(stage))text="未找到能核验的接收端。可检查服务和网络权限，或在下方手动填写地址。";
            if("expired".equals(stage))text="连接或候选已变化，请重新查找。";
            ui.line(card,text,13,ui.hint,false,9);
        }
        boolean ready="ready".equals(stage);
        ui.add(card,ui.button(ready ? "查找接收端" : "重新查找",
                ready ? INK : ui.tinted, ready ? LIME : ui.teal,v -> searchReceivers()),12);
    }
    private void monitor() {
        title("监控采集","可选开启，关闭后仍可使用 VPN。");
        JSONObject report=view.optJSONObject("Report");
        if(!connected()) {
            empty("activity","连接后设置采集","加入 Tailnet 后，可申请将本机的连接状态和流量统计发送到你指定的 Observer 接收端。");
            if (ObserverVpn.started() && report!=null && !"off".equals(report.optString("State"))) {
                ui.add(body,ui.button("关闭采集",ui.tinted,ui.teal,v -> command("pause","")),14);
            }
            return;
        }
        if(report==null) report=new JSONObject();
        LinearLayout card=ui.panel(body,16);
        ui.line(card,reportTitle(report),17,ui.text,true,0);
        String server=report.optString("Server","");
        String dest=report.optString("Address","");
        String agent=report.optString("Agent","");
        if(!dest.isEmpty()) value(card,"接收端",dest,14);
        if(!agent.isEmpty() && "pending".equals(report.optString("State"))) {
            ui.line(card,"请在接收端「采集器」核对本机名称和申请编号，批准后将自动采集。",13,ui.hint,false,12);
            ui.line(card,agent,12,ui.teal,false,8).setTextIsSelectable(true);
        }
        value(card,"服务端版本",server.isEmpty() ? "未取得" : server,12);
        value(card,"最近批次回执",clock(report.optLong("LastAck")),12);
        ui.line(card,"回执只代表对应批次已送达。",12,ui.hint,false,9);
        receiptEvidence(card);
        String status=report.optString("State","off");
        if("reconnecting".equals(status)) {
            long retry=report.optLong("RetryAt");
            if(retry>0)value(card,"预计下次核对",clock(retry),12);
            ui.line(card,"只重试当前接收端。关闭采集可取消重试，VPN 保持连接。",13,ui.hint,false,8);
        }
        boolean denied="denied".equals(status);
        boolean started=!"off".equals(status);
        if(denied) ui.line(card,"采集和主动测量已停止。VPN 仍可使用。重新申请需管理员批准，不会补传旧授权下的数据。",13,ui.hint,false,12);
        if("rejected".equals(status)) ui.line(card,"请先核对接收端的注册信息和版本。修复前不会自动重试。",13,ui.hint,false,12);
        if("storageError".equals(status)) ui.line(card,"请检查本机可用空间，再点关闭采集，避免下次连接时重试。",13,ui.hint,false,12);
        if(started && !denied) ui.add(card,ui.button("关闭采集",ui.tinted,ui.teal,v -> command("pause","")),14);
        probes(null);
        JSONObject discover=view.optJSONObject("Receivers");
        if(!started)receiverPanel(discover);
        LinearLayout form=ui.panel(body,14);
        ui.line(form,discover==null ? "接收端地址" : "手动填写地址",15,ui.text,true,0);
        address=field("Tailnet IPv4 地址",draft.isEmpty() ? dest : draft);
        address.addTextChangedListener(new Watch(){
            @Override public void afterTextChanged(Editable e){draft=e.toString();}
        });
        ui.add(form,address,10);
        ui.line(form,"仅连接已核验的同网设备，使用端口 8080。也可以从设备详情填入。",12,ui.hint,false,9);
        ui.line(form,"管理员批准后，上报设备状态、路径、流量计数和被动质量。不开启公网回退，不采集通信内容。下次连接会在同一身份下恢复。",13,ui.hint,false,13);
        if(!pendingMessage.isEmpty())ui.line(form,pendingMessage,13,ui.bad,false,10);
        ui.add(form,ui.button(denied ? "重新申请采集" : started ? "核对并重新申请" : "申请并开启采集",INK,LIME,v -> {
            String target=address.getText().toString().trim();
            if(target.isEmpty()) {
                if(!started && discover!=null) {
                    String stage=discover.optString("State");
                    if("choose".equals(stage)) notice("请从上方选择已核验的接收端");
                    else if(!"checking".equals(stage))searchReceivers();
                } else notice("请填写接收端地址");
                return;
            }
            hideInput();
            address.clearFocus();
            if(denied) confirm("重新申请采集？","请核对接收端地址。新的申请需要管理员重新批准，原采集队列不会发送。","提交申请",() -> command("report",target));
            else if(started) confirm("重新核对采集目标","将停止当前采集。切换接收端时不会沿用此前的授权和待发数据。","继续",() -> command("report",target));
            else command("report",target);
        }),17);
    }
    void confirm(String title,String description,String yes,Runnable action) {
        new AlertDialog.Builder(this).setTitle(title).setMessage(description)
                .setNegativeButton("取消",null).setPositiveButton(yes,(d,w) -> action.run()).show();
    }
    private void toggle(LinearLayout card,String icon,String name,boolean on,String kind,String hint) {
        ui.rule(card,0);
        String payload=request(kind,"","",!on);
        String verb=on ? "关闭" : "开启";
        item(card,icon,name,(on ? "已开启" : "已关闭")+"  ·  "+hint,
                v -> change(verb+name+"？",hint+"。连接可能短暂重建。",verb,payload));
    }
    private void exits(JSONObject net) {
        JSONArray list=net.optJSONArray("Exits");
        int count=list==null ? 0 : list.length();
        String[] names=new String[count+1], actions=new String[count+1];
        names[0]="不使用出口节点";
        actions[0]=request("exit","","",false);
        for(int i=0;i<count;i++) {
            JSONObject option=list.optJSONObject(i);
            names[i+1]=option.optString("Name");
            actions[i+1]=request("exit",option.optString("Key"),"",true);
        }
        new AlertDialog.Builder(this).setTitle("出口节点")
                .setItems(names,(dialog,pos) -> change(pos==0 ? "停用出口节点？" : "使用 "+names[pos]+"？",
                    pos==0 ? "恢复手机原有的上网线路。" : "手机应用的默认流量将经过此节点。不可用时默认线路可能中断。本地局域网访问默认关闭。",
                    "应用选择",actions[pos])).setNegativeButton("取消",null).show();
    }
    private void networkSettings(LinearLayout card) {
        JSONObject net=view.optJSONObject("Network");
        if(net==null || view.optString("Session").isEmpty()) {
            item(card,"globe","网络偏好","连接后可选网络 DNS、子网、出口节点和入站保护",null);
            return;
        }
        boolean exit=!net.optString("Exit").isEmpty();
        item(card,"globe","出口节点",exit ? net.optString("ExitName") : "不使用 · 保留当前上网线路",v -> exits(net));
        if(exit) toggle(card,"devices","访问本地局域网",net.optBoolean("LAN"),"lan","使用出口时保留本地设备的直达路径");
        toggle(card,"globe","使用 Tailnet DNS",net.optBoolean("DNS"),"dns",
                net.optBoolean("DNS") && net.optInt("AppliedDNS")==0 ? "尚未收到可用的网络 DNS" : "使用网络管理员提供的 DNS 设置");
        String subnets = net.optBoolean("Subnets") ? (exit ? "当前使用出口节点的路由" :
                "已接收 " + net.optInt("AppliedSubnets") + " 条子网路由") : "仅使用此网络批准且核心已启用的路由";
        toggle(card,"devices","接受子网路由",net.optBoolean("Subnets"),"subnets",subnets);
        toggle(card,"shield","阻止传入连接",net.optBoolean("Shield"),"shield","阻止对端主动连接，包括文件接收和共享");
    }
    private void settings() {
        title("设置","管理本机的 VPN、监控与应用信息。");
        LinearLayout card=ui.panel(body,17);
        ui.pad(card,16,5);
        item(card,"shield","系统 VPN",consent ? "已授权 · "+summary() : "未授权",consent ? null : v -> prepare());
        ui.rule(card,0);
        networkSettings(card);
        ui.rule(card,0);
        item(card,"account","账号与文件","切换账号、Taildrop 与 Taildrive",v -> route(3));
        ui.rule(card,0);
        item(card,"activity","监控采集",connected() ? reportTitle(view.optJSONObject("Report")) : "连接后可配置",v -> route(2));
        JSONObject presets=view.optJSONObject("Presets");
        JSONArray drafts=presets==null ? null : presets.optJSONArray("items");
        if (connected() && drafts!=null && drafts.length()+presets.optInt("hidden")>0) {
            int hidden=presets.optInt("hidden");
            String clear=request("clearPaths","","",false);
            ui.rule(card,0);
            item(card,"activity","清除选路预设","可用 "+drafts.length()+" 条 · 过期或设备不可用 "+hidden+" 条",
                    v -> change("清除全部预设？","只清除当前账号和网络保存在本机的选路预设。正在使用的连接保持不变。","清除",clear));
        }
        if(connected()){
            ui.rule(card,0);
            item(card,"phone","退出本机账号","关闭采集并注销此设备",v ->
                    confirm("退出本机账号","这会断开当前 VPN，关闭自动采集。下次使用需要重新登录。","退出",() -> command("logout","")));
        }
        LinearLayout system=ui.panel(body,14);
        ui.line(system,"后台连接",16,ui.text,true,0);
        String transport=view.optString("Transport");
        value(system,"当前网络",transport.isEmpty() ? "未取得" : transport,12);
        boolean auto=ConnectionPolicy.automatic(this);
        ui.rule(system,14);
        item(system,"phone","自动恢复连接",auto ? "已开启 · 手动断开后暂停，重新连接后恢复" :
                "已关闭 · 允许在开机、应用更新或系统回收后重新连接",v -> {
            if(!connected()&&!auto){notice("请先连接并登录，再开启自动恢复");return;}
            confirm(auto?"关闭自动恢复？":"下次自动恢复连接？",
                    auto?"下次开机或更新后需要手动连接。":"仅恢复本机已登录的连接和已批准的采集。存在其他 VPN 或需要重新授权时将暂停。受系统后台策略限制。",
                    auto?"关闭":"开启",() -> {
                if(!connected()&&!auto){notice("请先连接");return;}
                ConnectionPolicy.automatic(this,!auto);
                if(ObserverVpn.started())startService(new Intent(this,ObserverVpn.class).setAction(ObserverVpn.RESUME));
                render(false);
            });
        });
        ui.rule(system,0);
        boolean notifications=getSystemService(android.app.NotificationManager.class).areNotificationsEnabled();
        item(system,"activity","连接通知",notifications?"已允许 · 可从通知栏断开或关闭采集":"未允许 · 不影响 VPN 功能",v -> {
            if(!notifications && android.os.Build.VERSION.SDK_INT>=33)
                requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS},102);
            else try {startActivity(new Intent(android.provider.Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                    .putExtra(android.provider.Settings.EXTRA_APP_PACKAGE,getPackageName()));}
                catch(RuntimeException e){notice("请在系统设置中管理应用通知");}
        });
        ui.line(system,"后台降低界面采样频率，网络变化时重新识别连接。系统省电策略可能推迟后台工作。",12,ui.hint,false,6);
        LinearLayout about=ui.panel(body,14);
        ui.line(about,"关于应用",16,ui.text,true,0);
        value(about,"客户端版本",version.equals("failed") ? "未加载" : version+" · 开发预览",14);
        value(about,"Tailscale 核心",view.optString("Core","1.106.6")+" · ARM64",10);
        JSONObject report=view.optJSONObject("Report");
        String server=report==null ? "" : report.optString("Server");
        value(about,"服务端版本",server.isEmpty() ? "未取得" : server,10);
        ui.rule(about,14);
        item(about,"info","开源许可与声明","查看第三方组成与许可",v -> licenses());
        ui.line(body,"断开连接会保留本机身份。退出账号会注销本机。系统设置中撤销 VPN 授权后，应用会停止连接。",12,ui.hint,false,16);
    }
    private void licenses() {
        try (BufferedReader in=new BufferedReader(new InputStreamReader(getAssets().open("licenses.txt"),StandardCharsets.UTF_8))) {
            StringBuilder text=new StringBuilder();
            for(String line;(line=in.readLine())!=null;)text.append(line).append('\n');
            TextView note=ui.label(text.toString(),12,ui.text,false);
            ui.pad(note,18,14);
            note.setBackgroundColor(ui.card);
            note.setTextIsSelectable(true);
            ScrollView container=new ScrollView(this);
            container.addView(note);
            new AlertDialog.Builder(this).setTitle("开源许可与声明").setView(container).setPositiveButton("关闭",null).show();
        } catch (Exception e) {notice("无法打开本地许可文件");}
    }
    // A decorative mark. It has no relationship to the number of peers.
    static final class Orbit extends View {
        private final Paint paint=new Paint(Paint.ANTI_ALIAS_FLAG);
        private final boolean active;
        Orbit(Activity a,boolean on) {
            super(a);active=on;
            setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        }
        @Override protected void onDraw(Canvas c) {
            c.scale(getWidth()/82f,getHeight()/70f);
            paint.setStyle(Paint.Style.STROKE);
            paint.setStrokeWidth(1);
            paint.setColor(0xff34635c);
            c.drawCircle(47,35,32,paint);
            paint.setColor(0xff4e8073);
            c.drawCircle(47,35,24,paint);
            paint.setStyle(Paint.Style.FILL);
            paint.setColor(active ? LIME : 0xff245951);
            c.drawCircle(47,35,17,paint);
            paint.setColor(active ? INK : LIME);
            paint.setStyle(Paint.Style.STROKE);
            paint.setStrokeCap(Paint.Cap.ROUND);
            paint.setStrokeJoin(Paint.Join.ROUND);
            paint.setStrokeWidth(2);
            Path p=new Path();
            p.moveTo(47,25);p.lineTo(55,28);p.lineTo(55,34);p.quadTo(55,41,47,45);
            p.quadTo(39,41,39,34);p.lineTo(39,28);p.close();c.drawPath(p,paint);
            if(active) {c.drawLine(43.5f,34,46,37,paint);c.drawLine(46,37,51,32,paint);}
            paint.setStyle(Paint.Style.FILL);
            paint.setColor(LIME);
            c.drawCircle(19,20,3,paint);
            c.drawCircle(69,45,2.5f,paint);
        }
    }
}
