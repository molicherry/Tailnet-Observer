package android.content;

public final class Context {
    public static final int MODE_PRIVATE = 0;
    public final SharedPreferences preferences = new SharedPreferences();
    public int attempts;
    public Intent delivered;
    public boolean blocked;

    public SharedPreferences getSharedPreferences(String name, int mode) {
        if (!"local".equals(name) || mode != MODE_PRIVATE) throw new AssertionError("unexpected store");
        return preferences;
    }

    public void startForegroundService(Intent intent) {
        attempts++;
        if (blocked) throw new IllegalStateException("background service restricted by test OS");
        delivered = intent;
    }
}
