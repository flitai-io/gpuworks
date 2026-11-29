package portal

const portalHTML = `<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<title>云端 Agent · GPUWorks</title>
<style>
:root{color-scheme:dark;--bg:#0d1420;--panel:#151f2e;--line:#2b3b50;--text:#e6edf7;--muted:#a0b0c7;--accent:#87b7ff}
*{box-sizing:border-box;scrollbar-width:thin;scrollbar-color:#425571 transparent}
body{margin:0;background:var(--bg);color:var(--text);font:14px/1.55 system-ui,-apple-system,sans-serif}
header{height:64px;border-bottom:1px solid var(--line);background:#111b29;padding:0 26px;display:flex;align-items:center;justify-content:space-between;gap:20px}
header strong{font-size:17px;letter-spacing:.2px}#account{color:var(--muted);font-size:13px;overflow-wrap:anywhere}
main{max-width:1680px;height:calc(100dvh - 64px);margin:auto;padding:16px 24px 20px}
h1,h2{line-height:1.35;margin:0 0 14px}h1{font-size:23px}h2{font-size:15px}p{margin:8px 0 12px}
#notice{min-height:24px;max-height:48px;overflow:auto;margin:0 0 12px;font-size:13px;color:var(--muted)}
button,input,select,textarea{font:inherit;padding:9px 12px;border:1px solid var(--line);border-radius:9px;max-width:100%}
input,select,textarea{background:#101a28;color:var(--text)}
button{cursor:pointer;background:#356eaf;color:#fff;transition:background .15s;border-color:#497fbf}
button:hover:not(:disabled){background:#457fbd}button:disabled{opacity:.5;cursor:not-allowed}
button:focus-visible,a:focus-visible,input:focus-visible,select:focus-visible,textarea:focus-visible{outline:2px solid var(--accent);outline-offset:3px}
button[type=button],#logout{background:transparent;color:var(--muted);border-color:var(--line)}
section{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:18px;margin-bottom:14px;min-width:0}
.grid{height:calc(100% - 36px);min-height:520px;display:grid;grid-template-columns:210px minmax(0,1fr) 292px;gap:16px;align-items:start}
.grid>aside{min-width:0;min-height:0;max-height:100%;overflow:auto;padding-right:3px}
.grid>section{height:100%;min-height:0;margin:0;display:flex;flex-direction:column;overflow:hidden;padding:22px}
.muted{color:var(--muted);font-size:12px}#state{margin:0 0 12px}
#messages{flex:1;min-height:140px;overflow:auto;white-space:pre-wrap;padding:8px 4px 18px;border-top:1px solid var(--line)}
.message{padding:14px 16px;margin:10px 0;border:1px solid #2a3a50;border-radius:12px;background:#192538;overflow-wrap:anywhere}
.role{font-size:12px;font-weight:650;color:var(--accent);margin-bottom:6px}
#send{border-top:1px solid var(--line);padding-top:15px;flex-shrink:0}#send>label{font-weight:600;font-size:13px}
#send p{margin:6px 0 10px}textarea{display:block;width:100%;min-height:90px;max-height:24vh;resize:vertical;margin-bottom:10px}
#send button{font-size:13px;margin:0 4px 8px 0}#send a{display:inline-block;font-size:12px;margin:0 10px 5px 0}
.error,#notice.error{color:#ff9fa8}aside button{display:block;width:100%;margin:8px 0}aside select{width:100%;font-size:12px}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
#tasks{max-height:160px;overflow:auto}#tasks p{margin:0;padding:8px 0;border-bottom:1px solid var(--line);overflow-wrap:anywhere}
#files,#artifacts{max-height:225px;overflow:auto;font-size:12px;margin-bottom:12px;overflow-wrap:anywhere}
#files a,#artifacts a{padding:7px 0;border-bottom:1px solid #26364a;line-height:1.45}
#upload{display:block;width:100%;padding:7px;font-size:11px;margin-top:6px}
#auth{max-width:460px;margin:8vh auto;padding:30px}#auth h1{font-size:25px}#auth p{margin:16px 0 24px}
#auth input{display:block;width:100%;margin:6px 0 16px}#auth label{font-size:13px}#auth button{margin:8px 8px 0 0}
[hidden]{display:none!important}
@media(max-width:1150px){.grid{grid-template-columns:180px minmax(0,1fr) 250px;gap:12px}main{padding:14px}section{padding:14px}.grid>section{padding:16px}}
@media(max-width:850px){header{height:auto;min-height:64px;padding:16px;align-items:flex-start}main{height:auto;padding:14px}.grid{height:auto;min-height:0;grid-template-columns:1fr}.grid>section{height:76dvh;min-height:540px}.grid>aside{max-height:none;padding:0}.grid>aside:first-child section{margin-bottom:8px}#workspaces{display:flex;gap:8px;overflow:auto}#workspaces button{width:auto;min-width:105px}.grid>aside:first-child #logout{width:auto}#files,#artifacts{max-height:240px}#auth{margin:28px auto;padding:24px}#account{max-width:50%}}
.attachment-tools{display:flex;align-items:center;gap:8px;flex-wrap:wrap}.attachment-tools span{flex:1;min-width:160px}
#attachment-chips{display:flex;flex-wrap:wrap;gap:8px;max-height:170px;overflow:auto;margin:4px 0 8px}.attachment-chip{display:grid;grid-template-columns:minmax(100px,1fr) auto;gap:4px 8px;max-width:100%;min-width:190px;padding:8px 10px;border:1px solid var(--line);border-radius:10px;background:#101a28}.attachment-chip .name{overflow-wrap:anywhere;font-size:12px}.attachment-chip small,.attachment-chip progress{grid-column:1 / -1}.attachment-chip progress{width:100%;height:5px}.attachment-chip button{padding:2px 6px!important;margin:0!important;font-size:11px!important}.attachment-chip.ready{border-color:#356f58}.attachment-chip.error{border-color:#84434c}.attachment-chip .controls{display:flex;gap:4px}.attachment-row{padding:8px 0;border-bottom:1px solid var(--line);overflow-wrap:anywhere}.attachment-row button{width:auto;display:inline-block;margin:4px 0;padding:4px 8px;font-size:11px}#attachment-library{max-height:225px;overflow:auto;font-size:12px}#send.dragging{outline:2px dashed var(--accent);background:#19283d}#attachment-status{max-height:48px;overflow:auto}.task-detail{display:block;white-space:pre-wrap;font-size:11px;color:var(--muted)}
#send{max-height:55%;overflow:auto}.send-actions{position:sticky;bottom:0;background:var(--panel);padding-top:8px;border-top:1px solid var(--line);z-index:1}@media(max-width:850px){#messages{min-height:80px}#send textarea{min-height:70px}}
</style>
<header>
<strong>GPUWorks / 云端 Agent</strong>
<span id="account">独立工作空间</span>
</header>
<main>
<p id="notice" role="status" aria-live="polite">
</p>
<section id="auth">
<h1>把工作交给你的云端 Agent</h1>
<p class="muted">对话、文件与成果持久保存。浏览历史无需启动环境，发送任务后自动准备，空闲后保存并释放计算资源。</p>
<label>邮箱<input id="email" type="email" autocomplete="username">
</label>
<label>密码<input id="password" type="password" autocomplete="current-password" minlength="8">
</label>
<button id="login">登录</button>
</section>
<div id="app" class="grid" hidden>
<aside>
<section>
<h2>工作空间</h2>
<select id="models" aria-label="GPUWorks 模型">
</select>
<button id="create">新建工作空间</button>
<div id="workspaces">
</div>
</section>
<button id="logout">退出登录</button>
</aside>
<section>
<h1>统一工作台</h1>
<p id="agent-kind" class="muted">正在读取 Agent 类型…</p>
<p id="state" class="muted">选择工作空间，查看历史与任务成果</p>
<div id="messages" role="log" aria-label="对话历史">
</div>
<form id="send">
<label for="prompt">告诉 Agent 你要完成什么</label><p class="muted">支持前台任务，页面关闭后仍会继续完成；暂不支持独立常驻作业。</p>
<textarea id="prompt" rows="4" placeholder="描述目标，或添加文件后告诉 Agent 你想如何处理">
</textarea>
<div class="attachment-tools"><button type="button" id="add-file" disabled>添加文件</button><button type="button" id="add-image" disabled>添加图片</button><span id="upload-limit" class="muted">附件将加入本次任务，不会启动沙箱</span></div>
<input id="upload" type="file" multiple hidden aria-label="选择任务文件"><input id="upload-images" type="file" accept="image/*" multiple hidden aria-label="选择任务图片">
<p class="muted">图片按文件附加，不代表模型支持直接识图。</p>
<div id="attachment-chips" role="list" aria-label="本次任务附件"></div>
<p id="attachment-status" class="muted" role="status">可拖拽文件到输入区，或粘贴图片。图片与文档作为工具文件输入，具体处理能力取决于任务工具。</p>
<div class="send-actions"><button id="submit" disabled>发送任务</button> <button type="button" id="cancel">停止任务</button> <button type="button" id="reconcile">重新确认任务状态</button> <a id="export">导出对话</a> <a id="agent-export">导出 Agent 近期会话</a></div>
</form>
</section>
<aside>
<section>
<h2>任务进度</h2>
<p id="run-state" class="muted">尚未提交任务</p>
<div id="tasks" class="muted">暂无任务</div>
</section>
<section>
<h2>已上传附件</h2>
<p class="muted">只上传不会启动沙箱，点击“加入任务”后会随下一次发送提交。</p>
<div id="attachment-library"></div>
</section>
<section>
<h2>工作目录</h2>
<p class="muted">下载工作空间中的持久文件</p>
<button id="load-files" type="button">加载工作目录（必要时自动唤醒）</button>
<div id="files">
</div>

</section>
<section>
<h2>任务成果与归档</h2>
<p class="muted">校验后的成果可直接下载，无需唤醒工作空间。</p>
<div id="artifacts"></div>
</section>
<section>
<h2>高级功能</h2>
<p class="muted">原生高级页面需要管理员配置独立来源，当前未启用。统一对话、文件和任务工作台可照常使用。</p><button id="native-entry" disabled>Agent 高级页面 · 当前未启用</button>
</section>
</aside>
</div>
</main>
<script>
const $=id=>document.getElementById(id);
let current='',account='',submitting=false,source=null,reconnect=null,cursor='',statusTimer=null;
const composers=new Map();let uploadSlots=0;const uploadQueue=[];
let tasks=new Map(),drafts=new Map(),draftNodes=new Map(),seen=new Set(),projectedTasks=new Set(),subscriptionVersion=0,actions={can_submit:false};
function notice(text,error=false){$('notice').textContent=text;$('notice').className=error?'error':''}
async function api(path,method='GET',body,headers={}){
 const response=await fetch('/api/v1'+path,{method,headers:{...(body?{'Content-Type':'application/json'}:{}),...headers},body:body?JSON.stringify(body):undefined});
 const value=await response.json();
 if(!response.ok){const error=Error(value.error||'请求失败');error.status=response.status;throw error}
 return value;
}
function message(role,text){
 const element=document.createElement('div'),label=document.createElement('div'),content=document.createElement('div');
 element.className='message';label.className='role';label.textContent=role;content.textContent=text;
 element.append(label,content);$('messages').append(element);return content;
}
function cacheKey(){return 'cloud-agent-events:'+account+':'+current}
function saveProgress(){try{sessionStorage.setItem(cacheKey(),JSON.stringify({cursor,drafts:[...drafts]}))}catch{}}
function restoreProgress(){
 cursor='';drafts=new Map();seen=new Set();
 try{const saved=JSON.parse(sessionStorage.getItem(cacheKey())||'null');if(saved&&typeof saved.cursor==='string'){cursor=saved.cursor;for(const [id,text] of saved.drafts||[]){if(typeof id==='string'&&typeof text==='string')drafts.set(id,text.slice(-262144))}}}catch{}
}
function newRunKey(){if(typeof crypto.randomUUID==='function')return crypto.randomUUID();return Array.from(crypto.getRandomValues(new Uint8Array(32)),byte=>byte.toString(16).padStart(2,'0')).join('')}
function scopeOf(workspace=current,owner=account){return {workspace,owner,key:owner+':'+workspace}}
function composer(scope=scopeOf()){
 if(composers.has(scope.key))return composers.get(scope.key);
 const draft={scope,text:'',entries:[],library:[],limits:null,used:0,loading:null};
 try{const saved=JSON.parse(sessionStorage.getItem('cloud-agent-compose:'+scope.key)||'null');if(saved){draft.text=typeof saved.text==='string'?saved.text:'';for(const item of saved.entries||[])draft.entries.push({uid:item.uid||newRunKey(),id:item.id||'',name:item.name,size:item.size,scope,state:item.id?'checking':'error',error:item.id?'':'上传已中断，请重新选择文件',removed:false})}}catch{}
 composers.set(scope.key,draft);return draft;
}
function shown(scope){return current===scope.workspace&&account===scope.owner}
function saveComposer(scope){const draft=composer(scope);try{sessionStorage.setItem('cloud-agent-compose:'+scope.key,JSON.stringify({text:draft.text,entries:draft.entries.map(item=>({uid:item.uid,id:item.state==='ready'?item.id:'',name:item.name,size:item.size}))}))}catch{}}
function fileSize(bytes){return bytes>=1048576?(bytes/1048576).toFixed(1)+' MiB':bytes>=1024?(bytes/1024).toFixed(1)+' KiB':bytes+' B'}
function updateSubmit(){const draft=composer();$('submit').disabled=submitting||!actions.can_submit||draft.entries.some(item=>item.state!=='ready')||(!draft.text.trim()&&!draft.entries.length)}
function renderAttachments(scope=scopeOf()){
 if(!shown(scope))return;const draft=composer(scope);$('add-file').disabled=!current;$('add-image').disabled=!current;$('attachment-chips').replaceChildren();
 for(const entry of draft.entries){
  const chip=document.createElement('div'),name=document.createElement('span'),controls=document.createElement('span'),state=document.createElement('small');chip.className='attachment-chip '+entry.state;chip.dataset.attachmentId=entry.id||'';chip.dataset.uploadId=entry.uid;chip.dataset.state=entry.state;chip.setAttribute('role','listitem');name.className='name';name.textContent=entry.name+' · '+fileSize(entry.size);controls.className='controls';
  const remove=document.createElement('button');remove.type='button';remove.textContent='移除';remove.setAttribute('aria-label','移除附件 '+entry.name);remove.onclick=()=>removeAttachment(scope,entry.uid);controls.append(remove);
  if(entry.state==='error'&&entry.file&&!entry.invalid){const retry=document.createElement('button');retry.type='button';retry.textContent='重试';retry.onclick=()=>retryAttachment(entry);controls.append(retry)}
  const labels={checking:'正在检查附件…',queued:'等待上传…',uploading:'正在上传 '+(entry.percent===undefined?'':entry.percent+'%'),saving:'上传完成，正在保存…',ready:'已加入本次任务，发送时提交',error:entry.error||'上传失败，请重试或移除'};state.textContent=labels[entry.state]||'等待处理';chip.append(name,controls,state);
  if(['queued','uploading','saving'].includes(entry.state)){const progress=document.createElement('progress');progress.max=100;if(entry.percent!==undefined)progress.value=entry.percent;progress.setAttribute('aria-label',entry.name+'上传进度');chip.append(progress)}
  $('attachment-chips').append(chip);
 }
 $('upload-limit').textContent=draft.limits?'单文件最多 '+fileSize(draft.limits.max_file_bytes)+' · 每次最多 '+draft.limits.max_task_attachments+' 个':'正在读取上传限制…';
 $('attachment-status').textContent=draft.entries.some(item=>item.state==='error')?'有附件未就绪，请重试或移除后发送。':draft.entries.some(item=>item.state!=='ready')?'附件正在上传，完成后即可发送；切换工作空间不会把附件传到别处。':draft.entries.length?'已选择 '+draft.entries.length+' 个附件，将随当前任务发送。':'可拖拽文件到输入区，或粘贴图片；上传与浏览不会启动沙箱。';
 updateSubmit();renderLibrary(scope);
}
function renderLibrary(scope){if(!shown(scope))return;const draft=composer(scope);$('attachment-library').replaceChildren();for(const item of draft.library){const row=document.createElement('div'),name=document.createElement('a'),button=document.createElement('button');row.className='attachment-row';row.dataset.attachmentId=item.id;name.textContent=item.name+' · '+fileSize(item.size);name.href='/api/v1/workspaces/'+scope.workspace+'/attachments/'+encodeURIComponent(item.id);name.download=item.name;button.type='button';button.textContent='加入任务';button.disabled=item.state!=='ready'||draft.entries.some(entry=>entry.id===item.id);button.onclick=()=>selectAttachment(scope,item);row.append(name,document.createElement('br'),button);$('attachment-library').append(row)}if(!draft.library.length)$('attachment-library').textContent='上传后的文件会保存在这里，可重新加入后续任务。'}
async function loadAttachments(scope,force=false){
 const draft=composer(scope);if(draft.loading)return draft.loading;if(draft.limits&&!force)return;
 draft.loading=(async()=>{const data=await api('/workspaces/'+scope.workspace+'/attachments');if(!Array.isArray(data.items)||!data.limits||!Number.isFinite(data.limits.max_file_bytes)||data.limits.max_file_bytes<=0||!Number.isFinite(data.limits.max_task_attachments)||data.limits.max_task_attachments<=0)throw Error('附件服务尚未就绪');draft.limits=data.limits;draft.library=data.items;draft.used=data.used_workspace_bytes;for(const entry of draft.entries){if(entry.state==='checking'&&entry.id){const saved=draft.library.find(item=>item.id===entry.id&&item.workspace_id===scope.workspace&&item.state==='ready');if(saved){entry.state='ready';entry.name=saved.name;entry.size=saved.size}else{entry.state='error';entry.error='该附件暂不可用，请移除后重新选择'}}}renderAttachments(scope)})().finally(()=>{draft.loading=null});return draft.loading;
}
function selectAttachment(scope,item){const draft=composer(scope);if(draft.entries.some(entry=>entry.id===item.id))return;if(!draft.limits||draft.entries.length>=draft.limits.max_task_attachments){if(shown(scope))$('attachment-status').textContent='本次任务附件数量已达上限，请先移除不需要的附件。';return}draft.entries.push({uid:newRunKey(),id:item.id,name:item.name,size:item.size,state:'ready',scope,removed:false});saveComposer(scope);renderAttachments(scope)}
function removeAttachment(scope,uid){const draft=composer(scope),entry=draft.entries.find(item=>item.uid===uid);if(!entry)return;entry.removed=true;if(entry.xhr)entry.xhr.abort();draft.entries=draft.entries.filter(item=>item.uid!==uid);saveComposer(scope);renderAttachments(scope)}
async function addAttachments(files){
 const scope=scopeOf();if(!scope.workspace){$('attachment-status').textContent='正在读取工作空间，请稍后再次添加附件。';return}const draft=composer(scope),entries=Array.from(files).map(file=>({uid:newRunKey(),name:file.name,size:file.size,file,scope,state:'checking',removed:false}));draft.entries.push(...entries);renderAttachments(scope);
 try{await loadAttachments(scope);const over=draft.entries.length>draft.limits.max_task_attachments;for(const entry of entries){if(entry.removed)continue;if(over){entry.state='error';entry.invalid=true;entry.error='本次最多 '+draft.limits.max_task_attachments+' 个附件，请移除多余附件后重新选择'}else if(entry.size>draft.limits.max_file_bytes){entry.state='error';entry.invalid=true;entry.error='文件为 '+fileSize(entry.size)+'，超过单文件上限 '+fileSize(draft.limits.max_file_bytes)}else{entry.state='queued';uploadQueue.push(entry)}}pumpUploads()}catch{for(const entry of entries){entry.state='error';entry.error='附件服务暂不可用，请重试'}}saveComposer(scope);renderAttachments(scope);
}
async function retryAttachment(entry){if(entry.removed||!entry.file||entry.state!=='error')return;entry.state='checking';entry.error='';renderAttachments(entry.scope);try{await loadAttachments(entry.scope);const draft=composer(entry.scope);if(entry.size>draft.limits.max_file_bytes||draft.entries.length>draft.limits.max_task_attachments){entry.state='error';entry.invalid=true;entry.error='附件超过当前大小或数量限制，请移除后重新选择'}else{entry.state='queued';uploadQueue.push(entry);pumpUploads()}}catch{entry.state='error';entry.error='附件服务暂不可用，请重试'}renderAttachments(entry.scope)}
function pumpUploads(){while(uploadSlots<2&&uploadQueue.length){const entry=uploadQueue.shift();if(entry.removed)continue;uploadSlots++;performUpload(entry).finally(()=>{uploadSlots--;pumpUploads()})}}
function performUpload(entry){return new Promise(resolve=>{
 const scope=entry.scope,draft=composer(scope),xhr=new XMLHttpRequest();entry.xhr=xhr;entry.state='uploading';entry.percent=0;renderAttachments(scope);let settled=false;
 const finish=()=>{if(settled)return;settled=true;entry.xhr=null;if(!entry.removed)saveComposer(scope);renderAttachments(scope);resolve()};
 xhr.open('POST','/api/v1/workspaces/'+scope.workspace+'/attachments?name='+encodeURIComponent(entry.name));xhr.setRequestHeader('Content-Type','application/octet-stream');xhr.timeout=180000;
 xhr.upload.onprogress=event=>{if(entry.removed||settled)return;entry.percent=event.lengthComputable&&event.total>0?Math.min(99,Math.floor(event.loaded/event.total*100)):undefined;renderAttachments(scope)};
 xhr.upload.onload=()=>{if(entry.removed||settled)return;entry.state='saving';entry.percent=100;renderAttachments(scope)};
 xhr.onload=()=>{if(entry.removed){finish();return}let data;try{data=JSON.parse(xhr.responseText)}catch{}if(xhr.status===201&&data&&data.id&&data.workspace_id===scope.workspace&&data.state==='ready'){entry.id=data.id;entry.state='ready';entry.name=data.name;entry.size=data.size;entry.file=null;draft.library=[data,...draft.library.filter(item=>item.id!==data.id)];loadAttachments(scope,true).catch(()=>{});}else{entry.state='error';entry.error=xhr.status===413?'文件超过上传限制，请选择较小文件':xhr.status===401?'登录已过期，请重新登录后上传':xhr.status===409?'附件配额或状态暂不可用，请稍后重试':'上传未成功，附件尚未加入任务，请重试';}finish()};
 xhr.onerror=()=>{entry.state='error';entry.error='网络中断，附件尚未加入任务，请重试';finish()};xhr.ontimeout=()=>{entry.state='error';entry.error='上传超时，请检查网络后重试';finish()};xhr.onabort=()=>{if(!entry.removed){entry.state='error';entry.error='上传已取消，请重试'}finish()};
 try{xhr.send(entry.file)}catch{entry.state='error';entry.error='无法开始上传，请重试';finish()}
})}
function renderTasks(){
 const names={queued:'已排队',running:'执行中',completed:'已完成',failed:'未完成',unknown:'等待确认',cancelled:'已停止'};$('tasks').replaceChildren();
 for(const task of tasks.values()){const item=document.createElement('p'),label=document.createElement('span');item.dataset.taskId=task.id;item.dataset.state=task.state;label.textContent=names[task.state]||'正在处理';item.append(label);if(task.error){const button=document.createElement('button'),reason=document.createElement('span');button.type='button';button.textContent='查看详情';reason.className='task-detail';reason.textContent=task.error;reason.hidden=true;button.onclick=()=>{reason.hidden=!reason.hidden};item.append(button,reason)}$('tasks').append(item)}
 const latest=tasks.values().next().value;$('run-state').textContent=!latest?'任务会在发送后开始。':latest.state==='queued'?'任务已排队，获得资源后自动开始。':latest.state==='running'?'Agent 正在处理任务，可离开页面，结果会自动保存。':latest.state==='completed'?'任务已完成，请在右侧查看成果。':latest.state==='unknown'?'正在核对执行结果，历史与附件已保留，请勿重复提交。':'本次任务未完成，可展开详情查看原因。';
}
function scheduleStatus(){if(statusTimer)clearTimeout(statusTimer);if(!current||$('app').hidden)return;const active=[...tasks.values()].some(task=>['queued','running','unknown'].includes(task.state));statusTimer=setTimeout(async()=>{try{await detail(false)}catch{}finally{scheduleStatus()}},active?3000:30000)}
function renderMessages(messages){
 $('messages').replaceChildren();draftNodes=new Map();
 for(const item of messages)message(item.role,item.content);
 for(const [id,text] of drafts){const task=tasks.get(id);if(task&&['queued','running','unknown'].includes(task.state))draftNodes.set(id,message('assistant · 任务进行中',text));else drafts.delete(id)}
 $('messages').scrollTop=$('messages').scrollHeight;
}
async function detail(full=false,refreshArchives=false,version=subscriptionVersion){
 const workspace=current;
 const value=await api('/workspaces/'+workspace+(full?'':'?view=status'));
 if(current!==workspace||version!==subscriptionVersion)return;
 tasks=new Map(value.tasks.map(task=>[task.id,task]));actions=value.actions;renderTasks();updateSubmit();
 const agentName=({hermes:'Hermes Agent',openclaw:'OpenClaw'})[value.workspace?.agent_kind];$('agent-kind').textContent=agentName?'当前工作空间：'+agentName:'Agent 类型待确认';$('native-entry').textContent=(agentName||'Agent')+' 高级页面 · 当前未启用';$('agent-export').textContent='导出 '+(agentName||'Agent')+' 近期会话';
 const labels={running:'运行中',stopped:'已保存并释放计算资源',starting:'正在准备工作环境',configuring:'正在恢复工作环境',saving:'正在保存进度',unknown:'正在核对环境状态，历史与附件已保留'};
 $('state').textContent='工作环境：'+(labels[value.lease.state]||'按需启动，浏览历史不占用计算资源');
 const latest=tasks.values().next().value;if(latest&&latest.state==='queued'&&['starting','configuring'].includes(value.lease.state))$('run-state').textContent='正在恢复工作环境，任务已保存，无需重复发送。';
 if(full){renderMessages(value.messages);projectedTasks=new Set([...tasks.values()].filter(task=>['completed','failed','cancelled'].includes(task.state)).map(task=>task.id))}
 if(refreshArchives)await archives(version);
 if(current===workspace&&version===subscriptionVersion){saveProgress();scheduleStatus()}
}
async function archives(version=subscriptionVersion){
 const workspace=current;const manifests=await api('/workspaces/'+workspace+'/artifacts');if(workspace!==current||version!==subscriptionVersion)return;
 $('artifacts').replaceChildren();
 for(const manifest of manifests)for(const file of manifest.files){const a=document.createElement('a');a.textContent=file.name+' · '+file.size+' bytes';a.href='/api/v1/workspaces/'+workspace+'/artifacts/'+manifest.task_id+'/'+file.id;a.style.display='block';$('artifacts').append(a)}
}
async function files(version=subscriptionVersion){
 const workspace=current;const entries=await api('/workspaces/'+workspace+'/files');if(workspace!==current||version!==subscriptionVersion)return;
 $('files').replaceChildren();for(const file of entries){const a=document.createElement('a');const path=file.Path||file.path;a.textContent=file.Name||file.name||path;a.href='/api/v1/workspaces/'+workspace+'/file?path='+encodeURIComponent(path);a.style.display='block';$('files').append(a)}
}
function stopEvents(){subscriptionVersion++;if(source)source.close();source=null;if(reconnect)clearTimeout(reconnect);reconnect=null}
function markSeen(id){seen.add(id);if(seen.size>256)seen.delete(seen.values().next().value)}
async function applyEvent(event,workspace=current,version=subscriptionVersion){
 if(current!==workspace||version!==subscriptionVersion)return;
 if(!event||typeof event.id!=='string'||seen.has(event.id))return;
 if(projectedTasks.has(event.task_id)){markSeen(event.id);cursor=event.id;saveProgress();return}
 const data=event.data||{};
 if(event.type.startsWith('run.')){
  const previous=tasks.get(event.task_id)||{id:event.task_id};
  tasks.set(event.task_id,{...previous,state:data.state||previous.state,error:data.reason||''});renderTasks();
  const terminal=!['run.accepted','run.started'].includes(event.type);
  if(terminal&&event.type!=='run.unknown'){drafts.delete(event.task_id);draftNodes.delete(event.task_id)}
  await detail(terminal,true,version);
 }else if(event.type==='agent.message.delta'){
  const task=tasks.get(event.task_id);
  if(task&&['queued','running','unknown'].includes(task.state)&&typeof data.delta==='string'){
   const text=((drafts.get(event.task_id)||'')+data.delta).slice(-262144);drafts.set(event.task_id,text);
   let element=draftNodes.get(event.task_id);if(!element){element=message('assistant · 任务进行中','');draftNodes.set(event.task_id,element)}element.textContent=text;
  }
 }
 if(current!==workspace||version!==subscriptionVersion)return;
 markSeen(event.id);
 cursor=event.id;saveProgress();
}
async function startEvents(workspace){
 const version=subscriptionVersion;
 try{
  for(;;){
   const page=await api('/workspaces/'+workspace+'/events?after='+encodeURIComponent(cursor)+'&limit=100');if(current!==workspace||version!==subscriptionVersion)return;
   for(const event of page.events){if(current!==workspace||version!==subscriptionVersion)return;await applyEvent(event,workspace,version)}
   if(current!==workspace||version!==subscriptionVersion)return;cursor=page.cursor;saveProgress();if(!page.has_more)break;
  }
  if(current!==workspace||version!==subscriptionVersion)return;
  source=new EventSource('/api/v1/workspaces/'+workspace+'/events/stream?after='+encodeURIComponent(cursor));
  const subscription=source;let chain=Promise.resolve();
  source.addEventListener('run',event=>{chain=chain.then(async()=>{if(current===workspace&&source===subscription)await applyEvent(JSON.parse(event.data),workspace,version)}).catch(error=>{if(source!==subscription)return;notice(error.message,true);stopEvents();reconnect=setTimeout(()=>startEvents(workspace),1000)})});
  source.addEventListener('auth_required',()=>{if(source!==subscription)return;stopEvents();notice('登录已失效，请重新登录',true);$('auth').hidden=false;$('app').hidden=true});
  source.addEventListener('server_error',()=>{if(source!==subscription)return;stopEvents();notice('进度订阅暂不可用，已保留任务。正在重新连接…',true);reconnect=setTimeout(()=>startEvents(workspace),2000)});
  source.onerror=()=>{if(current!==workspace||source!==subscription)return;stopEvents();reconnect=setTimeout(()=>startEvents(workspace),1000)};
 }catch(error){if(current!==workspace||version!==subscriptionVersion)return;if(error.status===401){stopEvents();$('auth').hidden=false;$('app').hidden=true;notice('登录已失效，请重新登录',true)}else if(error.status===400&&cursor){cursor='';drafts.clear();saveProgress();reconnect=setTimeout(()=>startEvents(workspace),1000)}else{notice(error.message,true);reconnect=setTimeout(()=>startEvents(workspace),2000)}}
}
async function list(){
 const items=await api('/workspaces');$('workspaces').replaceChildren();
 for(const workspace of items){const button=document.createElement('button');button.textContent=workspace.id.slice(0,8);button.onclick=()=>open(workspace.id);$('workspaces').append(button)}return items;
}
async function open(id){
 if(current){const prior=scopeOf();composer(prior).text=$('prompt').value;saveComposer(prior)}
 stopEvents();const version=subscriptionVersion;current=id;restoreProgress();$('files').replaceChildren();const draft=composer();$('prompt').value=draft.text;renderAttachments();
 $('export').href='/api/v1/workspaces/'+id+'/export';$('agent-export').href='/api/v1/workspaces/'+id+'/agent-history';
 notice('历史已保留，正在读取任务状态…');
 await detail(true,true,version);if(current!==id||version!==subscriptionVersion)return;startEvents(id);
 notice('历史已就绪。添加附件或描述任务，发送后系统会按需准备工作环境。');
 loadAttachments(scopeOf()).catch(()=>{if(current===id)$('attachment-status').textContent='附件列表暂不可用，历史仍可查看，请稍后重试。'});
}
async function loadModels(owner){
 const catalog=await api('/models');if(account!==owner||$('app').hidden)return;$('models').replaceChildren();
 const choices=catalog.models.map(model=>{
  const nodes=[...new Set((model.placements||[]).map(p=>p.node_name||p.node_id).filter(Boolean))];
  const label=[model.label||model.model,...nodes,model.context_window?model.context_window+' tokens':''].filter(Boolean).join(' · ');
  return {model,label};
 });
 const counts=new Map();
 for(const {label} of choices)counts.set(label,(counts.get(label)||0)+1);
 for(const {model,label} of choices){
  const option=document.createElement('option');
  option.textContent=counts.get(label)>1?label+' · '+model.id:label;
  option.value=JSON.stringify({deployment_id:model.deployment_id,instance_id:model.id,instance_epoch:model.instance_epoch});
  option.disabled=!model.ready;$('models').append(option);
 }
}
async function init(){
 try{
  const me=await api('/me');account=me.id;$('account').textContent=me.email;$('auth').hidden=true;$('app').hidden=false;
  loadModels(account).catch(()=>{if(!$('app').hidden)notice('部署目录暂未就绪，已保存的历史和附件仍可查看。')});
  const items=await list(),preferred=me.default_agent?items.find(item=>item.agent_kind===me.default_agent):items[0];
  if(preferred)await open(preferred.id);else{try{const prepared=await api('/entry?prepare=1','POST',{});await list();await open(prepared.workspace.id)}catch(error){if(!items.length)throw error;await open(items[0].id);notice('默认 Agent 暂未就绪，已显示原工作空间历史；已有记录未迁移。')}}
 }catch(error){if(error.status===401){$('auth').hidden=false;$('app').hidden=true}else notice(error.message,true)}
}
$('login').onclick=async()=>{try{await api('/login','POST',{email:$('email').value,password:$('password').value});$('password').value='';await init()}catch(error){notice(error.message,true)}};
$('logout').onclick=async()=>{stopEvents();if(statusTimer)clearTimeout(statusTimer);uploadQueue.length=0;for(const draft of composers.values())for(const entry of draft.entries){entry.removed=true;if(entry.xhr)entry.xhr.abort()}composers.clear();await api('/logout','POST',{});for(let index=sessionStorage.length-1;index>=0;index--){const key=sessionStorage.key(index);if(key&&(key.startsWith('cloud-agent-events:')||key.startsWith('cloud-agent-pending:')||key.startsWith('cloud-agent-compose:')))sessionStorage.removeItem(key)}location.reload()};
$('create').onclick=async()=>{try{const selected=$('models').value;if(!selected){notice('请选择可用的模型副本。',true);return}const workspace=await api('/workspaces','POST',JSON.parse(selected));await list();await open(workspace.id)}catch(error){notice(error.message,true)}};
$('prompt').oninput=()=>{const scope=scopeOf();composer(scope).text=$('prompt').value;saveComposer(scope);updateSubmit()};
$('send').onsubmit=async event=>{
 event.preventDefault();if(!current||submitting)return;const scope=scopeOf(),draft=composer(scope);draft.text=$('prompt').value;
 if(draft.entries.some(entry=>entry.state!=='ready')){$('attachment-status').textContent='附件尚未就绪，请等待上传完成，或重试、移除失败附件后再发送。';return}
 const input=draft.text,entries=[...draft.entries],ids=entries.map(entry=>entry.id);if(!input.trim()&&!ids.length)return;
 const pendingKey='cloud-agent-pending:'+scope.key;let pending;try{pending=JSON.parse(sessionStorage.getItem(pendingKey)||'null')}catch{}
 if(!pending||pending.message!==input||JSON.stringify(pending.attachment_ids)!==JSON.stringify(ids))pending={key:newRunKey(),message:input,attachment_ids:ids};
 try{sessionStorage.setItem(pendingKey,JSON.stringify(pending))}catch{}submitting=true;updateSubmit();notice('正在保存任务和附件引用…');
 try{const accepted=await api('/workspaces/'+scope.workspace+'/runs','POST',{message:input,attachment_ids:ids},{'Idempotency-Key':pending.key});sessionStorage.removeItem(pendingKey);const sent=new Set(entries.map(entry=>entry.uid));draft.entries=draft.entries.filter(entry=>!sent.has(entry.uid));if(draft.text===input)draft.text='';saveComposer(scope);if(shown(scope)){$('prompt').value=draft.text;renderAttachments(scope);notice('任务已保存并排队，获得资源后会自动开始。');await detail(true)}}catch(error){if(shown(scope))notice('提交结果尚未确认，输入和附件已保留，可原样重试。',true)}finally{submitting=false;updateSubmit()}
};
$('add-file').onclick=()=>$('upload').click();$('add-image').onclick=()=>$('upload-images').click();
for(const id of ['upload','upload-images'])$(id).onchange=()=>{const files=Array.from($(id).files);$(id).value='';addAttachments(files)};
$('send').ondragover=event=>{if(Array.from(event.dataTransfer.types||[]).includes('Files')){event.preventDefault();$('send').classList.add('dragging')}};
$('send').ondragleave=event=>{if(!$('send').contains(event.relatedTarget))$('send').classList.remove('dragging')};
$('send').ondrop=event=>{event.preventDefault();$('send').classList.remove('dragging');addAttachments(event.dataTransfer.files)};
$('send').onpaste=event=>{if(event.clipboardData&&event.clipboardData.files.length){event.preventDefault();addAttachments(event.clipboardData.files)}};
$('load-files').onclick=()=>{notice('正在加载工作目录，这个操作可能需要准备运行环境…');files().then(()=>notice('工作目录已更新')).catch(()=>notice('工作目录暂不可用，已保存的历史、附件与成果仍可使用。'))};
$('cancel').onclick=async()=>{try{await api('/workspaces/'+current+'/cancel','POST',{});notice('已请求取消，等待持久任务状态确认');await detail()}catch(error){notice(error.message,true)}};
$('reconcile').onclick=async()=>{try{const result=await api('/workspaces/'+current+'/reconcile','POST',{});await detail(true,true);notice(result.unresolved?'仍有任务等待确认，资源租约保留':'已重新确认任务状态')}catch(error){notice(error.message,true)}};

init();
</script>

</html>`
