package org.tailnetobserver.full;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.database.Cursor;
import android.net.Uri;
import android.os.CancellationSignal;
import android.os.Handler;
import android.os.Looper;
import android.provider.OpenableColumns;
import android.widget.EditText;
import android.widget.LinearLayout;
import org.json.JSONArray;
import org.json.JSONObject;

import static org.tailnetobserver.full.MainActivity.bytes;
import static org.tailnetobserver.full.Ui.INK;
import static org.tailnetobserver.full.Ui.LIME;

// File names and account labels stay on this foreground screen. Only a
// user-picked descriptor or an in-memory directory grant crosses the bridge.
final class ToolsPage {
    private static final int SEND=201,SAVE=202,SHARE=203;
    private final MainActivity owner;
    private final Ui ui;
    private Selection selection;
    private static final class Selection {
        final int operation;
        final String session,key,name;
        Selection(int op,String token,String id,String label){operation=op;session=token;key=id;name=label;}
        boolean current(){return !session.isEmpty() && session.equals(ObserverVpn.view().optString("Session"));}
    }
    ToolsPage(MainActivity owner,Ui ui){this.owner=owner;this.ui=ui;}
    private static JSONArray array(JSONObject obj,String key) {
        JSONArray v=obj.optJSONArray(key);
        return v==null?new JSONArray():v;
    }
    void render(LinearLayout body,JSONObject view) {
        owner.title("个人工具","在当前 Tailnet 中传输文件、管理共享和账号。");
        boolean connected="connected".equals(view.optString("State"));
        if(!connected && !"login".equals(view.optString("State"))){
            owner.empty("folder","请先连接","工具只使用本机连接。切换账号后需重新选择共享与采集目标。");
            ui.add(body,ui.button("前往概览",INK,LIME,v->owner.route(0)),16);return;
        }
        JSONObject tools=view.optJSONObject("Tools");
        String session=view.optString("Session");
        if(tools==null || !session.equals(tools.optString("Session"))){
            owner.empty("shield","正在核对可用工具","不会自动发送文件或启动共享。");
            ui.add(body,ui.button("重新检查",ui.tinted,ui.teal,v->ObserverVpn.wake()),12);return;
        }
        JSONObject transfer=view.optJSONObject("Transfer");
        String current=transfer==null?"":transfer.optString("State");
        boolean busy="send".equals(current)||"save".equals(current);
        if(connected){
            LinearLayout drop=ui.panel(body,16);
            ui.line(drop,"Taildrop",17,ui.text,true,0);
            ui.line(drop,"只向同一账号下已核实的在线设备发送单个文件。",12,ui.hint,false,7);
            if(!current.isEmpty())transferInfo(drop,transfer,current,busy);
            if(!busy) {
                JSONArray targets=array(tools,"Targets");
                if(targets.length()>0)ui.add(drop,ui.button("发送文件",INK,LIME,v->pickTarget(session,targets)),14);
                else ui.line(drop,tools.optBoolean("DropAvailable")?"暂无可用的同账号设备":"当前账号或策略未开放发送",13,ui.hint,false,14);
                JSONArray waiting=array(tools,"Waiting");
                ui.rule(drop,16);
                ui.line(drop,"待接收",14,ui.text,true,14);
                if(waiting.length()==0)ui.line(drop,tools.optBoolean("InboxAvailable")?"没有待保存的文件":"收件箱暂时不可用",13,ui.hint,false,7);
                for(int i=0;i<waiting.length();i++){
                    JSONObject file=waiting.optJSONObject(i);
                    String name=file.optString("Name");
                    Selection choice=new Selection(SAVE,session,file.optString("Key"),name);
                    owner.item(drop,"folder",name,bytes(file.optLong("Size"))+"  ·  另存为",v->
                            choose(choice,new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                                    .setType("application/octet-stream").putExtra(Intent.EXTRA_TITLE,name)));
                }
            }
            drive(body,tools,session,view.optJSONObject("Network"));
        }
        accounts(body,tools,connected,busy);
    }
    private void transferInfo(LinearLayout parent,JSONObject transfer,String status,boolean busy){
        String hint;
        switch(status){
            case "send":hint="正在发送";break;
            case "save":hint="正在保存";break;
            case "sent":hint="已发送，等待对端保存";break;
            case "saved":hint="已保存到所选位置";break;
            case "savedPending":hint="已保存，待收项尚未清理。请先核对本机文件";break;
            case "canceled":hint="传输已取消，请检查目标文件是否完整";break;
            default:hint="传输未完成，原待收项保留。请检查权限与可用空间";
        }
        ui.line(parent,hint,14,ui.text,true,12);
        if(busy){
            owner.value(parent,"本机进度",bytes(transfer.optLong("Bytes"))+" / "+bytes(transfer.optLong("Size")),6);
            String cancel=owner.request("cancelTransfer","","",false);
            ui.add(parent,ui.button("取消传输",ui.tinted,ui.teal,v -> owner.command("control",cancel)),12);
        }
    }
    private void accounts(LinearLayout body,JSONObject tools,boolean connected,boolean busy){
        LinearLayout card=ui.panel(body,14);
        ui.line(card,"账号",16,ui.text,true,0);
        String account=tools.optString("Account");
        if(!account.isEmpty())ui.line(card,account,14,ui.teal,true,9);
        if(!tools.optBoolean("ProfilesKnown")){ui.line(card,"无法核实本机账号",13,ui.hint,false,8);return;}
        if(busy){ui.line(card,"请先结束文件传输。",13,ui.hint,false,8);return;}
        JSONArray profiles=array(tools,"Profiles");
        for(int i=0;i<profiles.length();i++){
            JSONObject profile=profiles.optJSONObject(i);
            String name=profile.optString("Name");
            String payload=owner.request("switch",profile.optString("Key"),"",false);
            owner.item(card,"account",name,"切换到此账号",v->owner.change("切换到 "+name+"？",
                    "先停止当前的采集、测量和共享，VPN 会暂时断开。新账号需要单独配置采集。",
                    "切换账号",payload));
        }
        if(connected) {
            String payload=owner.request("addAccount","","",false);
            owner.item(card,"account","添加账号","保留当前登录，切换到新的登录流程",v ->
                    owner.confirm("添加账号？","VPN 会暂时断开，当前采集、测量和共享将停止。随后从概览打开官方登录页。",
                        "继续",() -> { owner.command("control",payload);owner.route(0); }));
        }else if(profiles.length()==0)ui.line(card,"还没有已保存的账号。请从概览登录。",13,ui.hint,false,8);
    }
    private void pickTarget(String session,JSONArray list){
        String[] names=new String[list.length()];
        for(int i=0;i<names.length;i++)names[i]=list.optJSONObject(i).optString("Name");
        new AlertDialog.Builder(owner).setTitle("发送到").setItems(names,(d,i)->{
            Selection sel=new Selection(SEND,session,list.optJSONObject(i).optString("Key"),names[i]);
            choose(sel,new Intent(Intent.ACTION_OPEN_DOCUMENT).setType("*/*").addCategory(Intent.CATEGORY_OPENABLE)
                    .putExtra(Intent.EXTRA_LOCAL_ONLY,true));
        }).setNegativeButton("取消",null).show();
    }
    private void drive(LinearLayout body,JSONObject tools,String session,JSONObject network){
        LinearLayout card=ui.panel(body,14);
        ui.line(card,"Taildrive",17,ui.text,true,0);
        if(!tools.optBoolean("DriveAvailable")){
            ui.line(card,"当前网络未开放目录共享或核心尚未就绪。请查看 Tailnet 的共享授权。",13,ui.hint,false,9);return;
        }
        boolean shield=network==null||network.optBoolean("Shield");
        JSONArray shares=array(tools,"Shares");
        boolean running=false;
        for(int i=0;i<shares.length();i++)running|=shares.optJSONObject(i).optBoolean("Active");
        ui.line(card,shield?"已阻止传入连接，无法开始共享。":
                "每次连接可开放一个本机目录。默认只读，对端仍需网络授权。断开后保留名称，重新开放需再次选目录。",13,ui.hint,false,8);
        for(int i=0;i<shares.length();i++){
            JSONObject share=shares.optJSONObject(i);
            String name=share.optString("Name");
            boolean active=share.optBoolean("Active");
            ui.rule(card,12);
            owner.value(card,name,active?(share.optBoolean("Writable")?"共享中 · 读写":"共享中 · 只读"):"已停止",12);
            if(active){
                String stop=owner.request("stopShare","","",false);
                ui.add(card,ui.button("停止共享",ui.tinted,ui.teal,v->owner.command("control",stop)),10);
            }else if(!running&&!shield){
                ui.add(card,ui.button("选择目录并启动",ui.tinted,ui.teal,v->folder(session,name)),10);
            }
            if(!running || active){
                String remove=owner.request("removeShare","",name,false);
                ui.add(card,ui.button("移除登记",ui.card,ui.bad,v->owner.change("移除 "+name+"？","停止共享并移除登记。保留本地目录及其中的文件。","移除",remove)),6);
            }
        }
        if(!running && !shield){
            ui.add(card,ui.button("新建共享",ui.tinted,ui.teal,v->{
                EditText input=owner.field("例如 documents","");
                LinearLayout box=ui.box(false);ui.pad(box,21,8);ui.add(box,input,6);
                new AlertDialog.Builder(owner).setTitle("共享名称").setView(box)
                        .setMessage("使用小写英文、数字和下划线，最多 48 个字符。")
                        .setPositiveButton("选择本机目录",(d,i)->{
                            String name=input.getText().toString().trim();
                            if(!name.matches("[a-z0-9_]{1,48}")){owner.notice("请检查共享名");return;}
                            for(int k=0;k<shares.length();k++)if(name.equals(shares.optJSONObject(k).optString("Name"))){
                                owner.notice("已有同名登记，请从已有项目启动");return;
                            }
                            folder(session,name);
                        }).setNegativeButton("取消",null).show();
            }),14);
        }
    }
    private void folder(String session,String name){
        choose(new Selection(SHARE,session,"",name),new Intent(Intent.ACTION_OPEN_DOCUMENT_TREE)
                .putExtra(Intent.EXTRA_LOCAL_ONLY,true).addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION|
                        Intent.FLAG_GRANT_WRITE_URI_PERMISSION|Intent.FLAG_GRANT_PREFIX_URI_PERMISSION));
    }
    private void choose(Selection sel,Intent intent) {
        if(!sel.current()){owner.notice("连接已变化，请重新选择");return;}
        try { selection=sel;owner.startActivityForResult(intent,sel.operation); }
        catch(RuntimeException e){selection=null;owner.notice("无法打开系统文件选择器");}
    }
    boolean result(int op,int status,Intent data){
        if(op!=SEND && op!=SAVE && op!=SHARE)return false;
        Selection sel=selection; selection=null;
        if(status!=Activity.RESULT_OK)return true;
        Uri uri=data==null?null:data.getData();
        if(sel==null || sel.operation!=op || !sel.current() || uri==null || !"content".equals(uri.getScheme())){
            owner.notice("文件选择或当前账号已改变，请重新选择");return true;
        }
        if(op==SAVE)transfer(sel,uri,sel.name);
        else if(op==SEND)loadName(sel,uri);
        else {
            if(!ShareTree.allowed(uri)){owner.notice("请选择本机存储中的普通子目录");return true;}
            boolean write=(data.getFlags()&Intent.FLAG_GRANT_WRITE_URI_PERMISSION)!=0;
            int[] index={0};
            String[] modes=write?new String[]{"只读","读写（允许修改和删除）"}:new String[]{"只读"};
            new AlertDialog.Builder(owner).setTitle("开放 "+sel.name+" 的目录？")
                    .setSingleChoiceItems(modes,0,(d,i)->index[0]=i)
                    .setPositiveButton("继续",(d,i)->{
                        if(index[0]==1)owner.confirm("允许对端更改文件？","具有网络写权限的对端可能修改或删除目录中的文件。","允许读写",()->publish(sel,uri,true));
                        else publish(sel,uri,false);
                    }).setNegativeButton("取消",null).show();
        }
        return true;
    }
    private void publish(Selection sel,Uri uri,boolean write){
        if(!sel.current())return;
        String grant=ShareTree.select(owner,uri,write);
        if(grant.isEmpty()){owner.notice("请先停止当前共享，再选择本机目录");return;}
        String request=owner.request("share",grant,sel.name,write);
        ObserverVpn.command("control",request,result->{
            if(!"ok".equals(result))ShareTree.clear(grant);
            if(!owner.isDestroyed())owner.notice("ok".equals(result)?"共享已启动":"无法启动，请检查目录与网络授权");
        });
    }
    private void transfer(Selection sel,Uri uri,String name){
        if(!sel.current()){owner.notice("连接已变化，文件未传输");return;}
        boolean save=sel.operation==SAVE;
        String request=owner.request(save?"save":"send",sel.key,name,false);
        ObserverVpn.document(uri,request,save,result->{
            if(!owner.isDestroyed()&&!"ok".equals(result))owner.notice("文件或目标已变化。请选择可读的普通文件或新的保存位置。");
        });
    }
    private void loadName(Selection sel,Uri uri){
        Handler main=new Handler(Looper.getMainLooper());
        CancellationSignal signal=new CancellationSignal();
        Runnable timeout=signal::cancel;
        main.postDelayed(timeout,8000);
        new Thread(()->{
            try(Cursor c=owner.getContentResolver().query(uri,new String[]{OpenableColumns.DISPLAY_NAME,OpenableColumns.SIZE},null,null,null,signal)){
                if(c==null||!c.moveToFirst()||c.isNull(0))throw new IllegalArgumentException();
                String filename=c.getString(0), size=c.isNull(1)?"": " · "+bytes(c.getLong(1));
                if(filename.length()>240||filename.matches("(?s).*\\p{C}.*"))throw new IllegalArgumentException();
                main.post(()->{
                    if(!owner.isDestroyed() && !owner.isFinishing() && sel.current())
                        owner.confirm("发送到 "+sel.name+"？",filename+size,"发送",()->transfer(sel,uri,filename));
                });
            }catch(Exception failure){main.post(()->{if(!owner.isDestroyed())owner.notice("无法核对所选文件");});}
            finally{main.removeCallbacks(timeout);}
        },"Observer document").start();
    }
}
