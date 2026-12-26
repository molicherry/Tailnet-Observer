package org.tailnetobserver.full;

import android.content.Context;

// Test double for the running VPN and the Android network lookup.
final class ObserverVpn {
    static final String RESUME = "org.tailnetobserver.full.RESUME";
    static boolean running;
    static boolean otherVpn;
    static boolean started() { return running; }
    static boolean occupied(Context context) { return otherVpn; }
}
