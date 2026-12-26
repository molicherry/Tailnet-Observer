package org.tailnetobserver.full;

import android.graphics.Canvas;
import android.graphics.Paint;
import android.view.View;
import org.json.JSONArray;
import org.json.JSONObject;

// The x axis is real sample time, never the sample index. Gaps and path
// changes terminate the line. Missing readings are not drawn as zero.
final class MetricStrip extends View {
    private final Paint paint=new Paint(Paint.ANTI_ALIAS_FLAG);
    private final String key;
    private final JSONArray points;
    private final long end;
    private final Ui ui;
    private final double max;

    MetricStrip(Ui ui, JSONArray points, String key, long end, double max, String hint) {
        super(ui.owner);
        this.ui=ui; this.points=points; this.key=key; this.end=end;
        this.max=Math.max(1,max);
        setContentDescription(hint);
        paint.setStrokeCap(Paint.Cap.ROUND);
    }
    @Override protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        float pad=ui.dp(4), bottom=getHeight()-pad, span=getWidth()-2*pad;
        paint.setColor(ui.line); paint.setStrokeWidth(ui.dp(1));
        for(int i=0;i<=3;i++){
            float x=pad+span*i/3f;
            canvas.drawLine(x,pad,x,bottom,paint);
        }
        canvas.drawLine(pad,bottom,getWidth()-pad,bottom,paint);
        float prevX=0,prevY=0;
        long prevT=0;
        String prevPath="";
        for(int i=0;i<points.length();i++){
            JSONObject p=points.optJSONObject(i);
            if(p==null || p.isNull(key)){ prevT=0;continue; }
            long t=p.optLong("At");
            double value=p.optDouble(key);
            if(t<=end-900000L||t>end||!Double.isFinite(value)||value<0){prevT=0;continue;}
            String path=p.optString("Path");
            float x=pad+span*(1-(end-t)/900000f),y=bottom-(bottom-pad)*(float)(value/max);
            paint.setColor("Loss".equals(key) && value>0 ? ui.warn : ui.teal);
            paint.setStrokeWidth(ui.dp(2));
            if(prevT>0 && t>prevT && t-prevT<60000 && ("Loss".equals(key)||path.equals(prevPath))){
                canvas.drawLine(prevX,prevY,x,y,paint);
            }
            canvas.drawCircle(x,y,ui.dp(2.5f),paint);
            prevX=x;prevY=y;prevT=t;prevPath=path;
        }
    }
}
