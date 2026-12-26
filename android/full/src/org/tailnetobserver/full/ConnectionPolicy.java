package org.tailnetobserver.full;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.net.VpnService;

// Only a previously connected, explicitly enabled VPN may resume. A boot,
// update or process restart never signs into a profile or asks for consent.
public final class ConnectionPolicy extends BroadcastReceiver {
    private static SharedPreferences prefs(Context c) {return c.getSharedPreferences("local",Context.MODE_PRIVATE);}
    static boolean automatic(Context c){return prefs(c).getBoolean("autoResume",false);}
    static void automatic(Context c,boolean enabled){
        prefs(c).edit().putBoolean("autoResume",enabled).putBoolean("resumeWanted",enabled).apply();
    }
    static void connected(Context c){
        SharedPreferences p=prefs(c);
        if(!p.getBoolean("resumeWanted",false))p.edit().putBoolean("resumeWanted",true).apply();
    }
    static void suspend(Context c){prefs(c).edit().putBoolean("resumeWanted",false).apply();}
    static boolean canResume(Context c){
        return automatic(c)&&prefs(c).getBoolean("resumeWanted",false)&&prefs(c).getBoolean("vpnApproved",false);
    }
    @Override public void onReceive(Context context,Intent intent){
        if(intent==null || (!Intent.ACTION_BOOT_COMPLETED.equals(intent.getAction()) &&
                !Intent.ACTION_MY_PACKAGE_REPLACED.equals(intent.getAction())))return;
        if(!canResume(context)||ObserverVpn.started())return;
        try{
            if(ObserverVpn.occupied(context)||VpnService.prepare(context)!=null)return;
            context.startForegroundService(new Intent(context,ObserverVpn.class).setAction(ObserverVpn.RESUME));
        }catch(RuntimeException blocked){
            // The OS refused background startup. No permission changes or retries.
            suspend(context);
        }
    }
}
