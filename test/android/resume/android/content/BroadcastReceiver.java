package android.content;

// JVM-only surface for invoking the production receiver. Not part of the APK.
public abstract class BroadcastReceiver {
    public abstract void onReceive(Context context, Intent intent);
}
