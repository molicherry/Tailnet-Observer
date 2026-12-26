package org.tailnetobserver.full;

import android.app.Activity;
import android.content.Context;
import android.content.res.ColorStateList;
import android.content.res.Configuration;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.Path;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;

final class Ui {
    static final int MATCH = ViewGroup.LayoutParams.MATCH_PARENT, AUTO = ViewGroup.LayoutParams.WRAP_CONTENT;
    static final int INK = 0xff103a37, LIME = 0xffaeed77, WHITE = 0xffffffff, PALE = 0xffc6e4dc;
    final int bg, card, text, hint, line, tinted, teal, warn, bad;
    final boolean dark;
    final Activity owner;
    Ui(Activity a) {
        owner = a;
        dark = (a.getResources().getConfiguration().uiMode & Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES;
        bg = dark ? 0xff0f1c1e : 0xfff3f6f5;
        card = dark ? 0xff192a2d : WHITE;
        text = dark ? 0xffeff8f6 : 0xff102f31;
        hint = dark ? 0xffa5bdbd : 0xff546d70;
        line = dark ? 0xff2b4144 : 0xffdee8e6;
        tinted = dark ? 0xff23413c : 0xffe4f4ee;
        teal = dark ? 0xff86e5c5 : 0xff006456;
        warn = dark ? 0xffffcc83 : 0xff8c4800;
        bad = dark ? 0xffffafa3 : 0xffa43523;
        a.getWindow().setStatusBarColor(bg);
        a.getWindow().setNavigationBarColor(card);
        a.getWindow().getDecorView().setSystemUiVisibility(dark ? 0 :
                View.SYSTEM_UI_FLAG_LIGHT_STATUS_BAR | View.SYSTEM_UI_FLAG_LIGHT_NAVIGATION_BAR);
    }
    int dp(float n) { return Math.round(owner.getResources().getDisplayMetrics().density * n); }
    LinearLayout box(boolean horizontal) {
        LinearLayout b = new LinearLayout(owner);
        b.setOrientation(horizontal ? LinearLayout.HORIZONTAL : LinearLayout.VERTICAL);
        if (horizontal) b.setGravity(Gravity.CENTER_VERTICAL);
        b.setBaselineAligned(false);
        return b;
    }
    LinearLayout.LayoutParams size(int w, int h) {
        return new LinearLayout.LayoutParams(w <= 0 ? w : dp(w), h <= 0 ? h : dp(h));
    }
    void add(LinearLayout parent, View child, int top) {
        LinearLayout.LayoutParams lp = size(MATCH, AUTO);
        lp.topMargin = dp(top);
        parent.addView(child, lp);
    }
    void flex(LinearLayout parent, View child, int start) {
        LinearLayout.LayoutParams lp = size(0, AUTO);
        lp.weight = 1;
        lp.setMarginStart(dp(start));
        parent.addView(child, lp);
    }
    void pad(View v, int x, int y) { v.setPadding(dp(x),dp(y),dp(x),dp(y)); }
    GradientDrawable shape(int color, int radius, int border) {
        GradientDrawable d = new GradientDrawable();
        d.setColor(color);
        d.setCornerRadius(dp(radius));
        if (border != 0) d.setStroke(Math.max(1,dp(.65f)),border);
        return d;
    }
    void touch(View v, int color, int radius, View.OnClickListener click) {
        v.setFocusable(true);
        v.setBackground(new RippleDrawable(ColorStateList.valueOf(0x3075b8ab),
                shape(color, radius, 0), shape(WHITE, radius, 0)));
        v.setOnClickListener(click);
    }
    LinearLayout panel(LinearLayout parent, int top) {
        LinearLayout box = box(false);
        pad(box, 17, 16);
        box.setBackground(shape(card, 18, line));
        add(parent, box, top);
        return box;
    }
    TextView label(String s, int sp, int color, boolean bold) {
        TextView t = new TextView(owner);
        t.setText(s);
        t.setTextColor(color);
        t.setTextSize(sp);
        t.setIncludeFontPadding(false);
        t.setLineSpacing(dp(3), 1f);
        t.setTypeface(Typeface.create(bold ? "sans-serif-medium" : "sans-serif", Typeface.NORMAL));
        if (bold && s.codePoints().anyMatch(c -> c > 255)) t.getPaint().setFakeBoldText(true);
        return t;
    }
    TextView line(LinearLayout parent, String s, int sp, int color, boolean bold, int top) {
        TextView t = label(s, sp, color, bold);
        add(parent,t,top);
        return t;
    }
    TextView pill(String s, int fg, int fill) {
        TextView t = label(s,12,fg,true);
        t.setGravity(Gravity.CENTER);
        t.setBackground(shape(fill, 20, 0));
        pad(t,10,5);
        return t;
    }
    TextView button(String title, int fill, int fg, View.OnClickListener click) {
        TextView t = label(title, 15, fg, true);
        t.setGravity(Gravity.CENTER);
        pad(t,12,12);
        t.setMinHeight(dp(48));
        touch(t,fill,14,click);
        t.setAccessibilityDelegate(new View.AccessibilityDelegate() {
            @Override public void onInitializeAccessibilityNodeInfo(View v, android.view.accessibility.AccessibilityNodeInfo info) {
                super.onInitializeAccessibilityNodeInfo(v, info);
                info.setClassName("android.widget.Button");
            }
        });
        return t;
    }
    void rule(LinearLayout parent, int margin) {
        View v = new View(owner);
        v.setBackgroundColor(line);
        LinearLayout.LayoutParams lp = size(MATCH,0);
        lp.height = Math.max(1,dp(.6f));
        lp.topMargin = dp(margin);
        parent.addView(v,lp);
    }
    void icon(LinearLayout parent, String key, int color, int span) {
        parent.addView(new Glyph(owner,key,color),size(span,span));
    }
    static class Glyph extends View {
        final Paint p = new Paint(Paint.ANTI_ALIAS_FLAG);
        final String key;
        Glyph(Context ctx, String key, int color) {
            super(ctx);
            this.key = key;
            p.setColor(color);
            p.setStrokeWidth(1.85f);
            p.setStrokeCap(Paint.Cap.ROUND);
            p.setStrokeJoin(Paint.Join.ROUND);
            p.setStyle(Paint.Style.STROKE);
            setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);
        }
        void stroke(Canvas c,float... pts) {
            Path path = new Path();
            path.moveTo(pts[0],pts[1]);
            for (int i = 2; i < pts.length; i += 2) path.lineTo(pts[i],pts[i+1]);
            c.drawPath(path,p);
        }
        void round(Canvas c,float l,float t,float r,float b,float v) {
            c.drawRoundRect(new RectF(l,t,r,b),v,v,p);
        }
        @Override protected void onDraw(Canvas c) {
            c.scale(getWidth()/24f, getHeight()/24f);
            switch (key) {
                case "home":
                    round(c,3,3,10,11,1.8f); round(c,14,3,21,8,1.8f);
                    round(c,3,15,10,21,1.8f); round(c,14,12,21,21,1.8f); break;
                case "devices":
                    round(c,2,4,17,16,2); stroke(c,6,20,12,20); stroke(c,9,16,9,20);
                    p.setStyle(Paint.Style.FILL_AND_STROKE);
                    int col = p.getColor();
                    p.setColor(Color.TRANSPARENT); c.drawRect(14,9,21,20,p); p.setColor(col);
                    p.setStyle(Paint.Style.STROKE);
                    round(c,14,9,22,21,1.7f); stroke(c,17.6f,18.5f,18.4f,18.5f); break;
                case "activity": stroke(c,2,12,6,12,9,4,14,20,17,12,22,12); break;
                case "folder": stroke(c,2,6,2,18,3,19,21,19,22,18,22,8,21,7,12,7,10,4,3,4,2,6);
                    stroke(c,3,10,21,10); break;
                case "account": c.drawCircle(12,7,4,p);c.drawArc(new RectF(4,14,20,27),180,180,false,p);break;
                case "settings":
                    for(int i=0;i<3;i++){
                        int x = i == 1 ? 16 : 8, y=5+i*7;
                        stroke(c,3,y,x-2,y); c.drawCircle(x,y,2,p); stroke(c,x+2,y,21,y);
                    }
                    break;
                case "shield":
                    Path s = new Path();
                    s.moveTo(12,2);s.lineTo(20,5);s.lineTo(20,11);s.quadTo(20,17,12,22);
                    s.quadTo(4,17,4,11);s.lineTo(4,5);s.close();c.drawPath(s,p);
                    stroke(c,8.5f,11,11,13.5f,15.5f,9);break;
                case "globe":
                    c.drawCircle(12,12,9,p);c.drawOval(new RectF(8,3,16,21),p);
                    stroke(c,3,12,21,12); break;
                case "server":
                    round(c,3,3,21,10,2); round(c,3,14,21,21,2);
                    stroke(c,7,6.5f,8,6.5f);stroke(c,7,17.5f,8,17.5f);break;
                case "phone": round(c,6,2,18,22,2.5f); stroke(c,11,18.5f,13,18.5f); break;
                case "copy": round(c,8,8,21,21,2); stroke(c,5,15,3,15,3,3,15,3,15,5); break;
                case "back": stroke(c,15,6,9,12,15,18);break;
                case "next": stroke(c,9,6,15,12,9,18);break;
                default: c.drawCircle(12,12,9,p); stroke(c,12,11,12,16); stroke(c,12,7.5f,12,7.6f);
            }
        }
    }
}
