package org.tailnetobserver.full;

import android.content.ContentResolver;
import android.content.Context;
import android.database.Cursor;
import android.net.Uri;
import android.os.CancellationSignal;
import android.os.Handler;
import android.os.Looper;
import android.os.ParcelFileDescriptor;
import android.provider.DocumentsContract;
import android.provider.DocumentsContract.Document;
import android.system.Os;
import android.system.OsConstants;
import android.system.StructStat;

import org.json.JSONArray;
import org.json.JSONObject;
import java.nio.charset.StandardCharsets;
import java.util.UUID;

// A foreground system picker grants one local document tree. No persistable
// permission, broad storage access or filesystem-path conversion is used.
// Only the local external storage provider has the ID semantics used here.
final class ShareTree {
    private static final String PROVIDER = "com.android.externalstorage.documents";
    private static final Handler timer = new Handler(Looper.getMainLooper());
    private static final String[] COLUMNS = {
        Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE,
        Document.COLUMN_SIZE, Document.COLUMN_LAST_MODIFIED, Document.COLUMN_FLAGS
    };
    private static volatile ShareTree active;
    private final ContentResolver resolver;
    private final Uri tree, root;
    private final String id, key;
    private final boolean writable;

    static boolean allowed(Uri tree) {
        if (tree==null || !"content".equals(tree.getScheme()) || !PROVIDER.equals(tree.getAuthority()) ||
                !DocumentsContract.isTreeUri(tree)) return false;
        try {
            String id=DocumentsContract.getTreeDocumentId(tree);
            int colon=id.indexOf(':');
            if(colon<=0 || colon==id.length()-1 || id.lastIndexOf(':')!=colon) return false;
            String[] dirs=id.substring(colon+1).split("/",-1);
            if("Android".equalsIgnoreCase(dirs[0]) || (dirs.length==1 && "Download".equalsIgnoreCase(dirs[0]))) return false;
            for(String part:dirs) if(!safe(part))return false;
            return true;
        }catch(RuntimeException e){return false;}
    }
    private ShareTree(Context c,Uri chosen,boolean write){
        resolver=c.getApplicationContext().getContentResolver();
        tree=chosen;
        id=DocumentsContract.getTreeDocumentId(chosen);
        root=DocumentsContract.buildDocumentUriUsingTree(tree,id);
        key=UUID.randomUUID().toString().replace("-","");
        writable=write;
    }
    static synchronized String select(Context c,Uri chosen,boolean write) {
        if(active!=null || !allowed(chosen))return "";
        active=new ShareTree(c,chosen,write);
        return active.key;
    }
    static synchronized void clear(){active=null;}
    static synchronized void clear(String grant){if(active!=null&&active.key.equals(grant))active=null;}
    private static boolean safe(String s){
        if(s==null || s.isEmpty() || s.startsWith(".") || s.endsWith(".") ||
                !s.trim().equals(s) || s.getBytes(StandardCharsets.UTF_8).length>240) return false;
        for(int i=0;i<s.length();i++){
            char c=s.charAt(i);
            if(Character.isISOControl(c)||Character.getType(c)==Character.FORMAT||"/\\:*?\"<>|%".indexOf(c)>=0)return false;
        }
        return true;
    }
    private String checked(String path){
        if(path.isEmpty())return id;
        if(path.length()>1024)throw new SecurityException();
        String[] parts=path.split("/",-1);
        if(parts.length>12)throw new SecurityException();
        for(String part:parts)if(!safe(part))throw new SecurityException();
        return id+"/"+path;
    }
    private static String base(String doc){return doc.substring(doc.lastIndexOf('/')+1);}
    private Uri uri(String doc){return DocumentsContract.buildDocumentUriUsingTree(tree,doc);}
    private void check(boolean write){
        if(active!=this || Bridge.service==null || (write&&!writable))throw new SecurityException();
    }
    private void requireChild(Uri child,String expected)throws Exception {
        if(child==null||!PROVIDER.equals(child.getAuthority())||
                !expected.equals(DocumentsContract.getDocumentId(child))||
                !expected.startsWith(id+"/")||!DocumentsContract.isChildDocument(resolver,root,child))
            throw new SecurityException();
    }
    // A direct query for a missing document can throw FileNotFoundException.
    // Resolve by exact provider ID under its known parent instead. Never
    // interpret an inaccessible, incomplete or filtered listing as absence.
    private Cursor children(String parent,CancellationSignal cancel)throws Exception {
        if(!id.equals(parent))requireChild(uri(parent),parent);
        Uri result=DocumentsContract.buildChildDocumentsUriUsingTree(tree,parent);
        Cursor rows=resolver.query(result,COLUMNS,null,null,null,cancel);
        if(rows==null)throw new SecurityException();
        try{
            if(rows.getExtras().getBoolean(DocumentsContract.EXTRA_LOADING) ||
                    rows.getExtras().containsKey(DocumentsContract.EXTRA_ERROR))throw new SecurityException();
            return rows;
        }catch(RuntimeException e){rows.close();throw e;}
    }
    private JSONArray entries(String doc,boolean list,CancellationSignal cancel)throws Exception {
        check(false);
        boolean exact=!list && !id.equals(doc);
        String parent=exact?doc.substring(0,doc.lastIndexOf('/')):doc;
        JSONArray out=new JSONArray();
        try(Cursor c=(list||exact)?children(parent,cancel):resolver.query(root,COLUMNS,null,null,null,cancel)) {
            if(c==null)throw new SecurityException();
            int count=0;
            while(c.moveToNext()){
                if(++count>512)throw new SecurityException();
                String found=c.getString(0),name=c.getString(1);
                if(exact&&!doc.equals(found)){
                    if(base(doc).equalsIgnoreCase(name))throw new SecurityException();
                    continue;
                }
                if(!safe(name) || (c.getInt(5)&Document.FLAG_VIRTUAL_DOCUMENT)!=0){
                    if(!list)throw new SecurityException();
                    continue;
                }
                if(!(list?doc+"/"+name:doc).equals(found))throw new SecurityException();
                if(!found.equals(id) && !base(found).equals(name))throw new SecurityException();
                boolean folder=Document.MIME_TYPE_DIR.equals(c.getString(2));
                if(!folder && (c.isNull(3)||c.getLong(3)<0)){
                    if(!list)throw new SecurityException();
                    continue;
                }
                if(!list&&out.length()!=0)throw new SecurityException();
                out.put(new JSONObject().put("Label",name).put("Bytes",folder?0:c.getLong(3))
                        .put("Modified",Math.max(0,c.getLong(4))).put("Folder",folder));
            }
        }
        cancel.throwIfCanceled();
        check(false);
        return out;
    }
    private Uri create(String doc,boolean dir)throws Exception{
        check(true);
        String parent=doc.substring(0,doc.lastIndexOf('/'));
        if(!id.equals(parent))requireChild(uri(parent),parent);
        Uri created=DocumentsContract.createDocument(resolver,uri(parent),dir?Document.MIME_TYPE_DIR:"application/octet-stream",base(doc));
        requireChild(created,doc);
        return created;
    }
    private JSONArray query(JSONObject request,CancellationSignal cancel)throws Exception{
        String op=request.getString("Op"),doc=checked(request.getString("Path"));
        check(false);
        if("validate".equals(op)){
            JSONArray rootEntry=entries(id,false,cancel);
            if(rootEntry.length()!=1||!rootEntry.getJSONObject(0).getBoolean("Folder"))throw new SecurityException();
            return new JSONArray();
        }
        if("stat".equals(op))return entries(doc,false,cancel);
        if("list".equals(op))return entries(doc,true,cancel);
        if(doc.equals(id))throw new SecurityException();
        check(true);
        Uri source=uri(doc);
        if("mkdir".equals(op)){
            if(entries(doc,false,cancel).length()!=0)throw new SecurityException();
            create(doc,true);
        }else if("remove".equals(op)){
            requireChild(source,doc);
            JSONArray info=entries(doc,false,cancel);
            if(info.length()!=1)throw new SecurityException();
            if(info.getJSONObject(0).getBoolean("Folder")){
                // Even one hidden, virtual or otherwise unrepresentable child
                // makes the directory nonempty. Do not use the visible list.
                try(Cursor all=children(doc,cancel)){
                    if(all.moveToFirst())throw new SecurityException();
                }
            }
            cancel.throwIfCanceled();
            check(true);
            if(!DocumentsContract.deleteDocument(resolver,source))throw new SecurityException();
        }else if("rename".equals(op)){
            String to=checked(request.getString("To"));
            if(id.equals(to)||!doc.substring(0,doc.lastIndexOf('/')).equals(to.substring(0,to.lastIndexOf('/')))||
                    entries(to,false,cancel).length()!=0)throw new SecurityException();
            requireChild(source,doc);
            check(true);
            requireChild(DocumentsContract.renameDocument(resolver,source,base(to)),to);
        }else throw new SecurityException();
        return new JSONArray();
    }
    private int open(JSONObject request,CancellationSignal cancel)throws Exception{
        String op=request.getString("Op");
        boolean write="write".equals(op);
        if(!write&&!"read".equals(op))return -1;
        check(write);
        String doc=checked(request.getString("Path"));
        if(id.equals(doc))return -1;
        JSONArray info=entries(doc,false,cancel);
        if(info.length()>0&&info.getJSONObject(0).getBoolean("Folder"))return -1;
        Uri item=write && info.length()==0?create(doc,false):uri(doc);
        requireChild(item,doc);
        try(ParcelFileDescriptor f=resolver.openFileDescriptor(item,write?"rw":"r",cancel)){
            if(f==null)return -1;
            StructStat st=Os.fstat(f.getFileDescriptor());
            if(!OsConstants.S_ISREG(st.st_mode)||st.st_nlink!=1)return -1;
            check(write);
            if(write)Os.ftruncate(f.getFileDescriptor(),0);
            return f.detachFd();
        }
    }
    private static ShareTree lookup(JSONObject r)throws Exception{
        ShareTree a=active;
        if(a==null||!a.key.equals(r.getString("Grant")))throw new SecurityException();
        return a;
    }
    static byte[] metadata(byte[] data){
        CancellationSignal cancel=new CancellationSignal();
        Runnable timeout=cancel::cancel;
        timer.postDelayed(timeout,5000);
        try{
            JSONObject request=new JSONObject(new String(data,StandardCharsets.UTF_8));
            return lookup(request).query(request,cancel).toString().getBytes(StandardCharsets.UTF_8);
        }catch(Exception denied){return null;}
        finally{timer.removeCallbacks(timeout);}
    }
    static int file(byte[] data){
        CancellationSignal cancel=new CancellationSignal();
        Runnable timeout=cancel::cancel;
        timer.postDelayed(timeout,5000);
        try{
            JSONObject request=new JSONObject(new String(data,StandardCharsets.UTF_8));
            return lookup(request).open(request,cancel);
        }catch(Exception denied){return -1;}
        finally{timer.removeCallbacks(timeout);}
    }
}
