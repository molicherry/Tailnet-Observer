package android.net;

import android.content.Context;
import android.content.Intent;

public class VpnService {
    public static int calls;
    public static boolean needsPrompt;

    public static Intent prepare(Context context) {
        calls++;
        return needsPrompt ? new Intent("needs-consent") : null;
    }
}
