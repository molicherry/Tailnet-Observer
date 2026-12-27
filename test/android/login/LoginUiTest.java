package org.tailnetobserver.full;

// Runs on a desktop JDK. No Activity, browser or auth link is involved.
public final class LoginUiTest {
    private static void check(boolean ok) {
        if (!ok) throw new AssertionError("Unexpected login instruction");
    }

    public static void main(String[] args) {
        check(LoginUi.from("preparing") == LoginUi.PREPARING);
        check(LoginUi.from("preparing").button.isEmpty());
        check(LoginUi.from("unknown").button.isEmpty());
        check(LoginUi.from("request") == LoginUi.REQUEST);
        check(LoginUi.REQUEST.button.equals("获取登录页"));
        check(LoginUi.from("ready") == LoginUi.READY);
        check(LoginUi.from("keyPending") == LoginUi.KEY_PENDING);
        check(LoginUi.from("keyUnconfirmed") == LoginUi.KEY_UNKNOWN);
        check(LoginUi.KEY_PENDING.button.isEmpty() && LoginUi.KEY_UNKNOWN.button.isEmpty());
        String sample = "tskey-" + "auth-" + "x".repeat(16) + "-" + "y".repeat(32);
        check(LoginUi.takeKey(new StringBuilder(sample)).length == sample.length());
        for (String bad : new String[]{"", "tskey-" + "api-" + "x".repeat(60),
                sample + "\n", sample + " ", sample + "x".repeat(256), sample + "错"}) {
            check(LoginUi.takeKey(bad) == null);
        }
        check(LoginUi.READY.button.equals("打开 Tailscale 登录页"));
        check(LoginUi.from("waiting") == LoginUi.WAITING);
        check(LoginUi.from("delayed") == LoginUi.DELAYED);
        for (LoginUi stage : new LoginUi[] {LoginUi.WAITING, LoginUi.DELAYED}) {
            check(stage.step.equals("核对中"));
            check(stage.button.equals("重新打开登录页"));
            check(stage.description.contains("无需"));
        }
        for (LoginUi stage : LoginUi.values()) {
            check(!stage.title.contains("已连接"));
            check(!stage.title.contains("已批准"));
            check(!stage.description.contains("https"));
        }
        System.out.println("Login UI phases passed");
    }
}
