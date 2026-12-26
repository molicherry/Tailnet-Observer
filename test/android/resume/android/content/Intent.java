package android.content;

public final class Intent {
    public static final String ACTION_BOOT_COMPLETED = "android.intent.action.BOOT_COMPLETED";
    public static final String ACTION_MY_PACKAGE_REPLACED = "android.intent.action.MY_PACKAGE_REPLACED";
    public final Class<?> destination;
    private String action;

    public Intent(String action) { this.action = action; destination = null; }
    public Intent(Context context, Class<?> destination) { this.destination = destination; }
    public Intent setAction(String action) { this.action = action; return this; }
    public String getAction() { return action; }
}
