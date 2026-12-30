package org.tailnetobserver.full;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.VpnService;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.system.OsConstants;

import java.net.NetworkInterface;
import java.util.concurrent.atomic.AtomicBoolean;
import org.json.JSONArray;
import org.json.JSONObject;
import org.tailnetobserver.full.dev.R;

public final class ObserverVpn extends VpnService {
    static final String CONNECT = "org.tailnetobserver.full.CONNECT";
    static final String RESUME = "org.tailnetobserver.full.RESUME";
    private static final String PAUSE = "org.tailnetobserver.full.PAUSE";
    private static final String STOP = "org.tailnetobserver.full.STOP";
    private static final String CHANNEL = "connection";
    private static final int NOTIFICATION = 20;
    private static final Handler main = new Handler(Looper.getMainLooper());
    private static volatile ObserverVpn running;
    private static volatile JSONObject snapshot = object("idle");
    static volatile boolean visible;
    static volatile boolean showTools;
    private final ReceiptGap receipts = new ReceiptGap();
    private final AtomicBoolean closing = new AtomicBoolean(false);
    private HandlerThread thread;
    private Handler io;
    private ConnectivityManager networks;
    private boolean monitoring, opened, resuming;
    private String lastLink = "", lastMessage = "";
    private Network lastNetwork;

    static JSONObject view() { return snapshot; }
    static boolean started() { return running != null; }
    static JSONObject object(String state) {
        JSONObject obj = new JSONObject();
        try { obj.put("State", state); } catch (Exception impossible) { throw new AssertionError(); }
        return obj;
    }
    // Never call prepare to take over another app's VPN.
    static boolean occupied(Context context) {
        try {
            ConnectivityManager cm = context.getSystemService(ConnectivityManager.class);
            for (Network n : cm.getAllNetworks()) {
                NetworkCapabilities cap = cm.getNetworkCapabilities(n);
                if (cap != null && cap.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return true;
            }
            return false;
        } catch (RuntimeException failure) { return true; }
    }
    interface Result { void complete(String status); }
    // One local, foreground request. No Intent, preferences or generic JSON command.
    static void submitKey(String session, byte[] key, Result result) {
        ObserverVpn s = running;
        if (s == null || !visible || s.closing.get() || !s.io.post(() -> {
            boolean ok = false;
            try {
                JSONObject current = snapshot;
                if (visible && running == s && !s.closing.get() && s.opened &&
                        current.optBoolean("KeyLogin") && "login".equals(current.optString("State")) &&
                        session.equals(current.optString("Session"))) {
                    ok = Bridge.submitKey(session, key);
                }
            } finally {
                java.util.Arrays.fill(key, (byte) 0);
            }
            if (running == s && !s.closing.get()) s.refreshSoon();
            final boolean sent = ok;
            main.post(() -> result.complete(sent && running == s && !s.closing.get() ? "ok" : "failed"));
        })) {
            java.util.Arrays.fill(key, (byte) 0);
            result.complete("closed");
        }
    }
    static void command(String op, String value, Result result) {
        ObserverVpn s = running;
        if (s == null || s.closing.get()) { result.complete("closed"); return; }
        if ("stop".equals(op)) {
            ConnectionPolicy.suspend(s);
            s.finishVpn("idle");
            result.complete("ok");
            return;
        }
        s.io.post(() -> {
            if (s.closing.get() || running != s) { main.post(() -> result.complete("closed")); return; }
            if (!"login".equals(op) && !"logout".equals(op) && !"report".equals(op) && !"pause".equals(op) && !"control".equals(op)) {
                main.post(() -> result.complete("failed"));
                return;
            }
            String reply = Bridge.call(op, value, null);
            if ("control".equals(op)) {
                try {
                    JSONObject cmd=new JSONObject(value);
                    String kind=cmd.optString("Kind");
                    if("share".equals(kind)&&!"ok".equals(reply))ShareTree.clear(cmd.optString("Key"));
                    if("ok".equals(reply) && ("stopShare".equals(kind)||"removeShare".equals(kind)||
                            "switch".equals(kind)||"addAccount".equals(kind)||("shield".equals(kind)&&cmd.optBoolean("Enabled"))))
                        ShareTree.clear();
                }catch(Exception e){ShareTree.clear();}
            }
            if ("logout".equals(op) && "ok".equals(reply)) {
                ConnectionPolicy.suspend(s);
                s.finishVpn("idle");
            }
            else s.refreshSoon();
            main.post(() -> result.complete("login".equals(op) && (running != s || s.closing.get()) ? "" : reply));
        });
    }
    static void loginOpened(String session) {
        ObserverVpn s = running;
        if (s == null || s.closing.get()) return;
        s.io.post(() -> {
            if (s.closing.get() || running != s) return;
            if ("ok".equals(Bridge.call("loginOpened", session, null))) s.refreshSoon();
        });
    }
    static void wake() {
        ObserverVpn s = running;
        if (s != null && !s.closing.get()) s.refreshSoon();
    }
    static void document(android.net.Uri uri,String value,boolean save,Result result) {
        ObserverVpn s=running;
        if(s==null||s.closing.get()||uri==null||!"content".equals(uri.getScheme())){
            result.complete("closed");return;
        }
        s.io.post(() -> {
            String status="failed";
            if(!s.closing.get()&&running==s) {
                android.os.CancellationSignal cancel=new android.os.CancellationSignal();
                Runnable timeout=cancel::cancel;
                main.postDelayed(timeout,8000);
                try(ParcelFileDescriptor file=s.getContentResolver().openFileDescriptor(uri,save?"rw":"r",cancel)){
                    status=Bridge.transfer(value,file);
                }catch(Exception e){status="failed";}
                finally{main.removeCallbacks(timeout);}
            }
            String reply=status;
            s.refreshSoon();
            main.post(() -> result.complete(reply));
        });
    }

    @Override public void onCreate() {
        super.onCreate();
        networks = getSystemService(ConnectivityManager.class);
        thread = new HandlerThread("Observer VPN");
        thread.start();
        io = new Handler(thread.getLooper());
    }
    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        String action=intent==null ? RESUME : intent.getAction();
        if (STOP.equals(action)) {
            ConnectionPolicy.suspend(this);
            finishVpn("idle");
            return START_NOT_STICKY;
        }
        int restart=ConnectionPolicy.automatic(this)?START_STICKY:START_NOT_STICKY;
        if (running!=null || closing.get()) {
            if(PAUSE.equals(action)) command("pause","",status -> {
                if(!"ok".equals(status)) wake();
            });
            return restart;
        }
        resuming=RESUME.equals(action);
        if ((!resuming && !CONNECT.equals(action)) || (resuming && !ConnectionPolicy.canResume(this))) {
            finishVpn("idle");return START_NOT_STICKY;
        }
        try {
            if (occupied(this) || VpnService.prepare(this) != null) {
                finishVpn("permission");
                return START_NOT_STICKY;
            }
            running = this;
            snapshot = object("starting");
            Bridge.service = this;
            NotificationManager nm = getSystemService(NotificationManager.class);
            nm.createNotificationChannel(new NotificationChannel(CHANNEL, "VPN 连接", NotificationManager.IMPORTANCE_LOW));
            startForeground(NOTIFICATION, notification("正在准备连接"));
            networks.registerDefaultNetworkCallback(callback, io);
            monitoring = true;
            refreshSoon();
        } catch (RuntimeException e) { finishVpn("failed"); }
        return restart;
    }
    @Override public void onRevoke() { ConnectionPolicy.suspend(this); finishVpn("revoked"); }
    @Override public void onDestroy() { finishVpn("idle"); super.onDestroy(); }

    private void finishVpn(String state) {
        if (!closing.compareAndSet(false, true)) return;
        if (running == this) snapshot = object("stopping");
        if (Bridge.service == this) Bridge.service = null;
        ShareTree.clear();
        io.removeCallbacks(poll);
        io.post(() -> {
            boolean stopped = !opened || "ok".equals(Bridge.call("close"));
            main.post(() -> {
                if (monitoring) {
                    try { networks.unregisterNetworkCallback(callback); }
                    catch (IllegalArgumentException e) { monitoring = false; }
                }
                if (running == this || running == null) {
                    running = null;
                    snapshot = object(stopped ? state : "failed");
                }
                stopForeground(STOP_FOREGROUND_REMOVE);
                stopSelf();
                thread.quitSafely();
            });
        });
    }
    private Notification notification(String message) {
        PendingIntent open = PendingIntent.getActivity(this, 1, new Intent(this, MainActivity.class),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 2, new Intent(this, ObserverVpn.class).setAction(STOP),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder note=new Notification.Builder(this, CHANNEL).setSmallIcon(R.drawable.vpn).setContentTitle("Tailnet Observer")
                .setContentText(message).setOngoing(true).setOnlyAlertOnce(true).setContentIntent(open)
                .setVisibility(Notification.VISIBILITY_PRIVATE);
        JSONObject report=snapshot.optJSONObject("Report");
        if(report!=null && !"off".equals(report.optString("State","off"))){
            PendingIntent pause=PendingIntent.getService(this,3,new Intent(this,ObserverVpn.class).setAction(PAUSE),
                    PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
            note.addAction(new Notification.Action.Builder(null,"关闭采集",pause).build());
        }
        return note.addAction(new Notification.Action.Builder(null,"断开",stop).build()).build();
    }
    private final ConnectivityManager.NetworkCallback callback = new ConnectivityManager.NetworkCallback() {
        @Override public void onAvailable(Network n) { refreshSoon(); }
        @Override public void onLost(Network n) { refreshSoon(); }
        @Override public void onLinkPropertiesChanged(Network n, LinkProperties lp) { refreshSoon(); }
        @Override public void onCapabilitiesChanged(Network n,NetworkCapabilities caps) { refreshSoon(); }
    };
    private void refreshSoon() {
        if (closing.get()) return;
        io.removeCallbacks(poll);
        io.post(poll);
    }
    private JSONObject underlay(Network n) throws Exception {
        if (n == null) return null;
        NetworkCapabilities cap = networks.getNetworkCapabilities(n);
        LinkProperties lp = networks.getLinkProperties(n);
        if (cap == null || cap.hasTransport(NetworkCapabilities.TRANSPORT_VPN) || lp == null || lp.getInterfaceName() == null) return null;
        NetworkInterface iface = NetworkInterface.getByName(lp.getInterfaceName());
        if (iface == null) return null;
        JSONArray ips = new JSONArray();
        for (LinkAddress a : lp.getLinkAddresses()) {
            String address = a.getAddress().getHostAddress();
            int scope = address.indexOf('%');
            if (scope >= 0) address = address.substring(0, scope);
            ips.put(address + "/" + a.getPrefixLength());
        }
        JSONArray dns = new JSONArray();
        for (java.net.InetAddress ip : lp.getDnsServers()) dns.put(ip.getHostAddress());
        return new JSONObject().put("Name", iface.getName()).put("Index", iface.getIndex()).put("DNS",dns)
                .put("MTU", iface.getMTU()).put("Addresses", ips);
    }
    private boolean attach(JSONObject plan) throws Exception {
        if (closing.get() || VpnService.prepare(this) != null) return false;
        Builder builder = new Builder().setSession("Tailnet Observer").setMtu(1280).setBlocking(false)
                .allowFamily(OsConstants.AF_INET).allowFamily(OsConstants.AF_INET6)
                .addDisallowedApplication(getPackageName());
        JSONArray local = plan.getJSONArray("Local"), routes = plan.getJSONArray("Routes");
        if (local.length() == 0 || local.length() > 2 || routes.length() > 1024) return false;
        for (int i = 0; i < local.length(); ++i) {
            String ip = local.getString(i);
            builder.addAddress(ip, ip.contains(":") ? 128 : 32);
        }
        for (int i = 0; i < routes.length(); ++i) {
            String ip = routes.getString(i);
            builder.addRoute(ip, ip.contains(":") ? 128 : 32);
        }
        JSONArray subnets=plan.optJSONArray("Networks");
        if (subnets!=null) for(int i=0;i<subnets.length();i++){
            String[] prefix=subnets.getString(i).split("/",-1);
            if(prefix.length!=2) return false;
            builder.addRoute(prefix[0],Integer.parseInt(prefix[1]));
        }
        JSONArray dns=plan.optJSONArray("DNS");
        if(dns!=null) for(int i=0;i<dns.length();i++) builder.addDnsServer(dns.getString(i));
        JSONArray domains=plan.optJSONArray("Domains");
        if(domains!=null) for(int i=0;i<domains.length();i++) builder.addSearchDomain(domains.getString(i));
        builder.setConfigureIntent(PendingIntent.getActivity(this,1,new Intent(this, MainActivity.class),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE));
        if (closing.get()) return false;
        try (ParcelFileDescriptor fd = builder.establish()) {
            return !closing.get() && fd != null && Bridge.attach(fd, plan.getLong("ID"));
        }
    }
    private final Runnable poll = new Runnable() {
        @Override public void run() {
            if (closing.get()) return;
            try {
                Network network = networks.getActiveNetwork();
                JSONObject link = underlay(network);
                String text = link == null ? "" : link.toString();
                if (!opened && link != null) {
                    String result = Bridge.call("open", getNoBackupFilesDir().getAbsolutePath() + "/observer", link);
                    if (!"ok".equals(result) && !"offline".equals(result)) { finishVpn("failed"); return; }
                    opened = "ok".equals(result);
                } else if (opened && (!text.equals(lastLink) || !java.util.Objects.equals(network, lastNetwork))) {
                    if (!"ok".equals(Bridge.call("link", "", link))) { finishVpn("failed"); return; }
                }
                if (opened && network!=null && link!=null && !java.util.Objects.equals(network,lastNetwork)) {
                    // Tell Android which network carries the protected sockets.
                    if(!setUnderlyingNetworks(new Network[]{network})) setUnderlyingNetworks(null);
                }
                lastLink = text;
                lastNetwork = network;
                JSONObject update = opened ? new JSONObject(Bridge.call("view")) : object("offline");
                if ("attach".equals(update.optString("State"))) {
                    if (!attach(update.getJSONObject("Plan"))) { finishVpn("tunnel"); return; }
                    update = new JSONObject(Bridge.call("view"));
                }
                if (closing.get()) return;
                String state = update.getString("State");
                if ("failed".equals(state)) { finishVpn("failed"); return; }
                if (resuming && ("login".equals(state)||"approval".equals(state))) {
                    ConnectionPolicy.suspend(ObserverVpn.this);
                    finishVpn("manualLogin");return;
                }
                if ("connected".equals(state)) {
                    resuming=false;
                    ConnectionPolicy.connected(ObserverVpn.this);
                }
                if (!snapshot.optString("Session").isEmpty() && !update.optString("Session").isEmpty() &&
                        !snapshot.optString("Session").equals(update.optString("Session"))) ShareTree.clear();
                if (visible && showTools && opened && !update.optString("Session").isEmpty()) {
                    JSONObject tools=new JSONObject(Bridge.call("tools"));
                    if(update.optString("Session").equals(tools.optString("Session"))) update.put("Tools",tools);
                }
                NetworkCapabilities caps=network==null?null:networks.getNetworkCapabilities(network);
                if(caps!=null && link!=null) update.put("Transport", caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ?
                        "Wi-Fi" : caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) ? "移动网络" : "其他网络");
                addReceiptEvidence(update);
                snapshot = update;
                String message = "connected".equals(state) ? "已连接 · "+scope(update) :
                        "login".equals(state) ? LoginUi.from(update.optString("LoginStage")).title :
                        "approval".equals(state) ? "等待管理员批准设备" :
                        "offline".equals(state) ? "等待网络" : "正在连接";
                JSONObject report=update.optJSONObject("Report");
                if(report!=null && !"off".equals(report.optString("State","off"))) {
                    switch(report.optString("State")){
                        case "reporting":
                            message += ReceiptGap.stale(report.optLong("LastAck"),System.currentTimeMillis())
                                    ? " · 回执待核对" : " · 已收到上报回执";
                            break;
                        case "pending":message+=" · 等待审批";break;
                        case "reconnecting":message+=" · 正在重连接收端";break;
                        case "denied":message+=" · 采集授权失效";break;
                        case "storageError":
                        case "rejected":message+=" · 采集已停止";break;
                        case "delayed":message+=" · 上报延迟";break;
                        default:message+=" · 采集待核实";
                    }
                }
                if (!lastMessage.equals(message)) {
                    getSystemService(NotificationManager.class).notify(NOTIFICATION, notification(message));
                    lastMessage = message;
                }
                io.removeCallbacks(this);
                io.postDelayed(this, "connected".equals(state) ? (visible ? 4000 : 15000) :
                        "offline".equals(state) && !visible ? 30000 : visible ? 2500 : 8000);
            } catch (Exception e) { finishVpn("failed"); }
        }
    };
    // Runs on the existing worker. Retain no identifiers in the time series.
    private void addReceiptEvidence(JSONObject update) {
        JSONObject report = update.optJSONObject("Report");
        if (report == null) { receipts.clear(); return; }
        long run = report.optLong("MonitorRun");
        long count = report.optLong("Receipts");
        report.remove("MonitorRun");
        report.remove("Receipts");
        String session = update.optString("Session");
        String state = report.optString("State");
        boolean reporting = "reporting".equals(state);
        if (!"connected".equals(update.optString("State")) || session.isEmpty()
                || (!reporting && !"delayed".equals(state))) {
            receipts.clear();
            return;
        }
        if (!session.equals(snapshot.optString("Session"))) receipts.clear();
        long before = android.os.SystemClock.elapsedRealtime();
        long awake = android.os.SystemClock.uptimeMillis();
        long wall = System.currentTimeMillis();
        long elapsed = android.os.SystemClock.elapsedRealtime();
        if (elapsed < before || elapsed - before > 50) { receipts.clear(); return; }
        ReceiptGap.Finding note = receipts.observe(new ReceiptGap.Sample(wall, elapsed, awake, run, count,
                report.optLong("LastAck"), !visible, reporting));
        if (note == null) return;
        try {
            JSONObject summary = new JSONObject();
            summary.put("From",note.from);
            summary.put("To",note.to);
            summary.put("Sleep",note.sleep);
            summary.put("AsOf",note.asOf);
            summary.put("LaterReceipt",count > note.previousReceipts);
            update.put("ReceiptGap",summary);
        } catch (org.json.JSONException invalid) {
            // Missing local evidence must never interrupt an active tunnel.
            receipts.clear();
        }
    }

    static String scope(JSONObject update) {
        JSONObject config=update.optJSONObject("Network");
        if(config==null) return "仅 Tailnet 设备";
        String route=!config.optString("Exit").isEmpty() ? "使用出口节点" :
                config.optBoolean("Subnets") ? "Tailnet 与已批准子网" : "仅 Tailnet 设备";
        return route+(config.optInt("AppliedDNS")>0 ? " · 网络 DNS" : "");
    }
}
