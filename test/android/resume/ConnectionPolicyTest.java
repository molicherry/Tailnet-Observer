package org.tailnetobserver.full;

import android.content.Context;
import android.content.Intent;
import android.net.VpnService;

// Compile only with the real ConnectionPolicy.java and the JVM stubs in this tree.
public final class ConnectionPolicyTest {
    private static void check(boolean condition, String message) {
        if (!condition) throw new AssertionError(message);
    }

    // Recreate the receiver for every signal, retaining only private preferences.
    private static void signal(Context c, String action) {
        new ConnectionPolicy().onReceive(c, new Intent(action));
    }

    private static void exercise(String action) {
        Context c = new Context();
        signal(c, action);
        ConnectionPolicy.connected(c);
        signal(c, action);
        check(!ConnectionPolicy.automatic(c), "connection must not opt the user in");
        ConnectionPolicy.automatic(c, true);
        signal(c, action);
        check(!ConnectionPolicy.canResume(c), "last approval missing");
        c.preferences.edit().putBoolean("vpnApproved", true).apply();
        new ConnectionPolicy().onReceive(c, null);
        signal(c, null);
        signal(c, "android.intent.action.PACKAGE_REPLACED");
        ObserverVpn.running = true;
        signal(c, action);
        ObserverVpn.running = false;
        ObserverVpn.otherVpn = true;
        signal(c, action);
        ObserverVpn.otherVpn = false;
        check(c.attempts == 0 && VpnService.calls == 0, "must not even prepare an occupied VPN");

        VpnService.needsPrompt = true;
        signal(c, action);
        VpnService.needsPrompt = false;
        check(c.attempts == 0 && VpnService.calls == 1, "no implicit permission prompt");
        ConnectionPolicy.suspend(c);
        signal(c, action);
        check(c.attempts == 0 && VpnService.calls == 1 && ConnectionPolicy.automatic(c),
              "manual disconnect must pause auto-resume until the next connection");

        ConnectionPolicy.connected(c);
        signal(c, action);
        check(c.attempts == 1 && c.delivered.destination == ObserverVpn.class
              && ObserverVpn.RESUME.equals(c.delivered.getAction()), "must target resume, not new login");
        c.blocked = true;
        signal(c, action);
        c.blocked = false;
        signal(c, action);
        check(c.attempts == 2 && !ConnectionPolicy.canResume(c), "OS rejection must stop retries");
        ConnectionPolicy.connected(c);
        ConnectionPolicy.automatic(c, false);
        ConnectionPolicy.connected(c);
        signal(c, action);
        check(c.attempts == 2 && !ConnectionPolicy.canResume(c), "opt-out must persist");
        VpnService.calls = 0;
    }

    public static void main(String[] args) {
        exercise(Intent.ACTION_BOOT_COMPLETED);
        exercise(Intent.ACTION_MY_PACKAGE_REPLACED);
        System.out.println("PASS Android Full resume policy (boot, update)");
    }
}
