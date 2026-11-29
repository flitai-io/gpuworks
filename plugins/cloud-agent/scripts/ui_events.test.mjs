import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';

const file = new URL('../internal/portal/ui.go', import.meta.url);
const html = fs.readFileSync(file, 'utf8');
const match = html.match(/<script>([\s\S]*?)<\/script>/);
assert.equal(Boolean(match), true);
const script = match[1].replace(/\ninit\(\);\s*$/, '\n');
assert.equal(script === match[1], false);

class Element {
  constructor() { this.children=[]; this.textContent=''; this.value=''; this.hidden=false; this.disabled=false; this.replacements=0; this.scrollTop=0; this.scrollHeight=0; this.dataset={}; this.files=[]; this.style={}; this.attributes={}; this.clicks=0; this.classList={add(){},remove(){}}; }
  setAttribute(name,value) { this.attributes[name]=String(value); }
  getAttribute(name) { return this.attributes[name]??null; }
  addEventListener(type,callback) { this.listeners??={};this.listeners[type]=callback; }
  reportValidity() { return true; }
  contains() { return false; }
  click() { this.clicks++; return this.onclick?.(); }
  append(...items) { this.children.push(...items); }
  replaceChildren(...items) { this.children=[...items]; this.replacements++; }
}
function fixture(fetch, options={}) {
  const elements=new Map();
  const storage=new Map();
  const intervals=[]; const timeouts=[]; const requests=[]; const uploads=[]; const library=new Map();
  const limits=options.limits||{max_file_bytes:1024,max_task_attachments:16,max_workspace_bytes:8192};
  const subscriptions=[];
  let subscriptionResolved;
  const subscriptionReady=new Promise(resolve=>{subscriptionResolved=resolve;});
  let uuid=0;
  class Events {
    constructor(url) { this.url=url; this.listeners={}; subscriptions.push(this); subscriptionResolved(this); }
    addEventListener(type, callback) { this.listeners[type]=callback; }
    close() { this.closed=true; }
  }
  class Upload {
    constructor(){this.upload={};this.headers={};uploads.push(this);}
    open(method,url){this.method=method;this.url=url;}
    setRequestHeader(name,value){this.headers[name]=value;}
    send(body){this.body=body;this.sent=true;}
    abort(){this.aborted=true;this.onabort?.();}
    progress(loaded,total){this.upload.onprogress?.({loaded,total,lengthComputable:true});}
    respond(data,status=201){this.status=status;this.responseText=JSON.stringify(data);if(status===201){if(!library.has(data.workspace_id))library.set(data.workspace_id,[]);library.get(data.workspace_id).push(data);}this.upload.onload?.();this.onload?.();}
    fail(){this.onerror?.();}
  }
  const transport=async(path,config={})=>{requests.push({path,...config});if(path.endsWith('/attachments')){if(options.attachmentFetch)return options.attachmentFetch(path,config);const workspace=path.split('/')[4];return response({items:library.get(workspace)||[],limits,used_workspace_bytes:0});}return fetch(path,config);};
  const context=vm.createContext({
    document:{getElementById(id){if(!elements.has(id))elements.set(id,new Element());return elements.get(id);},createElement(){return new Element();},createElementNS(){return new Element();}},
    sessionStorage:{getItem:key=>storage.get(key)||null,setItem:(key,value)=>storage.set(key,value),removeItem:key=>storage.delete(key),key:index=>[...storage.keys()][index],get length(){return storage.size;}},
    window:{addEventListener(){}},parent:{},fetch:transport,XMLHttpRequest:Upload,EventSource:Events,crypto:{randomUUID:()=>`request-${++uuid}`},
    setInterval:(callback,delay)=>intervals.push({callback,delay}),
    setTimeout:(callback,delay)=>{timeouts.push({callback,delay});return timeouts.length;},clearTimeout(){},location:{reload(){}},console,
  });
  vm.runInContext(options.script||script,context);
  return {context,elements,storage,intervals,timeouts,requests,uploads,library,subscriptions,subscriptionReady,run:code=>vm.runInContext(code,context)};
}
function response(value,status=200) { return {ok:status<400,status,json:async()=>value}; }
const detail = {tasks:[{id:'task',state:'running'}],messages:[{role:'assistant',content:'persisted final'}],lease:{state:'stopped'},actions:{can_submit:false}};

test('opaque replay deduplicates incremental text and refresh restores its cursor',async()=>{
  const f=fixture(async()=>response(detail));
  await f.run(`current='workspace';account='owner';tasks=new Map([['task',{id:'task',state:'running'}]]);applyEvent({id:'opaque:first',task_id:'task',type:'agent.message.delta',data:{delta:'first'}})`);
  await f.run(`applyEvent({id:'opaque:first',task_id:'task',type:'agent.message.delta',data:{delta:'first'}})`);
  await f.run(`applyEvent({id:'opaque:next/no-integer',task_id:'task',type:'agent.message.delta',data:{delta:' second'}})`);
  assert.equal(f.run(`drafts.get('task')`),'first second');
  assert.equal(f.elements.get('messages').children.length,1);
  assert.equal(f.elements.get('messages').replacements,0);
  f.run(`cursor='';drafts.clear();restoreProgress()`);
  assert.equal(f.run('cursor'),'opaque:next/no-integer');
  assert.equal(f.run(`drafts.get('task')`),'first second');
  await f.run('detail(false)');
  assert.equal(f.elements.get('messages').replacements,0);
  assert.equal(f.intervals.length,0);
  assert.equal(f.timeouts.at(-1).delay,3000);
});

test('an unconfirmed submission retry reuses its durable idempotency key',async()=>{
  const requests=[];
  let submissions=0;
  const f=fixture(async(path,options)=>{
    if(path.endsWith('/runs')) {
      requests.push({path,key:options.headers['Idempotency-Key'],body:options.body});
      if(++submissions===1)throw Error('network disconnected');
      return response({task:{id:'queued-task',state:'queued'},created:true},202);
    }
    return response({...detail,tasks:[{id:'queued-task',state:'queued'}]});
  });
  f.run(`current='workspace';account='owner';actions={can_submit:true};$('prompt').value='same input'`);
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  assert.equal(requests.length,2);
  assert.equal(requests[0].key,requests[1].key);
  assert.equal(requests[0].body,requests[1].body);
  assert.equal(requests.every(request=>request.path.endsWith('/runs')),true);
  assert.equal(f.run(`$('prompt').value`),'');
});

test('history, subscriptions and attachment browsing never wake the sandbox',async()=>{
  const paths=[];
  let finishWake;
  const wake=new Promise(resolve=>{finishWake=resolve;});
  const f=fixture(async path=>{
    paths.push(path);
    if(path.endsWith('/wake'))return wake;
    if(path.includes('/events?'))return response({events:[],cursor:'opaque-tail',has_more:false});
    if(path.endsWith('/artifacts'))return response([]);
    if(path.endsWith('/files'))return response([]);
    return response(detail);
  });
  await f.run(`account='owner';open('workspace')`);
  assert.equal(f.elements.get('messages').children.length,1);
  assert.equal(paths.filter(path=>path.endsWith('/wake')).length,0);
  assert.equal(paths.some(path=>path.endsWith('/files')),false);
  await f.run(`startEvents('workspace')`);
  assert.equal(paths.filter(path=>path.endsWith('/wake')).length,0);
  assert.equal(f.subscriptions.at(-1).url.includes('after=opaque-tail'),true);
  finishWake(response({}));
});


test('a stopped subscription cannot commit its delayed detail or move the new cursor backward',async()=>{
  let release;
  const pendingResponse=new Promise(resolve=>{release=resolve;});
  const f=fixture(async()=>pendingResponse);
  f.run(`current='workspace';account='owner';tasks=new Map([['task',{id:'task',state:'running'}]])`);
  const old=f.run(`applyEvent({id:'old-terminal',task_id:'task',type:'run.completed',data:{state:'completed'}})`);
  f.run(`stopEvents();cursor='new-subscription-cursor';tasks=new Map([['task',{id:'task',state:'running'}]]);message('assistant','new projection')`);
  release(response({...detail,tasks:[{id:'task',state:'completed'}]}));
  await old;
  assert.equal(f.run('cursor'),'new-subscription-cursor');
  assert.equal(f.run(`tasks.get('task').state`),'running');
  assert.equal(f.elements.get('messages').replacements,0);
  assert.equal(f.elements.get('messages').children.length,1);
});


test('a slow model catalog cannot block the existing account history or subscription',async()=>{
  const f=fixture(async path=>{
    if(path.endsWith('/models'))return new Promise(()=>{});
    if(path.endsWith('/me'))return response({id:'owner',email:'owner@test'});
    if(path==='/api/v1/workspaces')return response([{id:'workspace'}]);
    if(path.endsWith('/artifacts'))return response([]);
    if(path.includes('/events?'))return response({events:[],cursor:'opaque-tail',has_more:false});
    if(path.endsWith('/wake'))return new Promise(()=>{});
    return response(detail);
  });
  await f.run('init()');
  await f.subscriptionReady;
  assert.equal(f.elements.get('app').hidden,false);
  assert.equal(f.elements.get('messages').children.length,1);
  assert.equal(f.subscriptions.length,1);
});

test('the two visible attachment actions open their distinct file pickers',()=>{
  const f=fixture(async()=>response(detail));
  f.run(`$('add-file').onclick();$('add-image').onclick()`);
  assert.equal(f.elements.get('upload').clicks,1);
  assert.equal(f.elements.get('upload-images').clicks,1);
});

test('choosing a file immediately shows context while upload limits are still loading',async()=>{
  let release;
  const f=fixture(async()=>response(detail),{attachmentFetch:()=>new Promise(resolve=>{release=resolve;})});
  f.context.files=[{name:'资料.bin',size:4}];
  f.run(`current='workspace';account='owner';actions={can_submit:true}`);
  const adding=f.run('addAttachments(files)');
  assert.equal(f.elements.get('attachment-chips').children.length,1);
  assert.equal(f.run(`composer().entries[0].state`),'checking');
  assert.equal(f.elements.get('submit').disabled,true);
  release(response({items:[],limits:{max_file_bytes:1024,max_task_attachments:16},used_workspace_bytes:0}));
  await adding;
  assert.equal(f.uploads.length,1);
});

test('same-name Chinese binary files keep separate IDs, real progress and task bindings',async()=>{
  const f=fixture(async(path)=>path.endsWith('/runs')?response({task:{id:'queued'},created:true},202):response({...detail,tasks:[],actions:{can_submit:true}}));
  const first={name:'原始数据.bin',size:4,bytes:new Uint8Array([0,255,1,128])};
  const second={name:'原始数据.bin',size:3,bytes:new Uint8Array([0,10,255])};
  f.context.files=[first,second];
  f.run(`current='workspace';account='owner';actions={can_submit:true};$('prompt').value='处理这些文件'`);
  await f.run('addAttachments(files)');
  assert.equal(f.uploads.length,2);
  assert.equal(f.uploads[0].body===first,true);
  assert.equal(f.uploads[1].body===second,true);
  assert.equal(f.uploads[0].body.bytes[1],255);
  assert.equal(f.uploads[0].url.includes(encodeURIComponent(first.name)),true);
  f.uploads[0].progress(1,4);
  assert.equal(f.run('composer().entries[0].percent'),25);
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  assert.equal(f.requests.filter(request=>request.path.endsWith('/runs')).length,0);
  f.uploads[0].respond({id:'file-one',workspace_id:'workspace',name:first.name,size:first.size,state:'ready'});
  assert.equal(f.elements.get('submit').disabled,true);
  f.uploads[1].respond({id:'file-two',workspace_id:'workspace',name:second.name,size:second.size,state:'ready'});
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  const posted=f.requests.find(request=>request.path.endsWith('/runs'));
  const input=JSON.parse(posted.body);
  assert.equal(input.attachment_ids.length,2);
  assert.equal(input.attachment_ids[0],'file-one');
  assert.equal(input.attachment_ids[1],'file-two');
  assert.equal(f.run('composer().entries.length'),0);
});

test('an upload finishing after a workspace switch stays attached to its captured workspace',async()=>{
  const f=fixture(async(path)=>path.endsWith('/runs')?response({task:{id:'task-two'},created:true},202):response({...detail,tasks:[],actions:{can_submit:true}}));
  f.context.files=[{name:'first.txt',size:4}];
  f.run(`current='first';account='owner';actions={can_submit:true}`);
  await f.run('addAttachments(files)');
  f.run(`current='second';$('prompt').value='second task';composer().text='second task';actions={can_submit:true};renderAttachments()`);
  f.uploads[0].respond({id:'first-file',workspace_id:'first',name:'first.txt',size:4,state:'ready'});
  assert.equal(f.uploads[0].url.startsWith('/api/v1/workspaces/first/attachments'),true);
  assert.equal(f.run(`composer(scopeOf('first','owner')).entries[0].id`),'first-file');
  assert.equal(f.run('composer().entries.length'),0);
  assert.equal(f.elements.get('attachment-chips').children.length,0);
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  const posted=f.requests.find(request=>request.path.endsWith('/runs'));
  assert.equal(posted.path.includes('/second/runs'),true);
  assert.equal(JSON.parse(posted.body).attachment_ids.length,0);
});

test('network failure can retry the original bytes; removing a chip does not delete its durable file',async()=>{
  const f=fixture(async()=>response(detail));
  const file={name:'image.png',size:3,bytes:new Uint8Array([0,255,0])};f.context.files=[file];
  f.run(`current='workspace';account='owner';actions={can_submit:true}`);
  await f.run('addAttachments(files)');
  f.uploads[0].fail();
  assert.equal(f.run('composer().entries[0].state'),'error');
  assert.equal(f.elements.get('submit').disabled,true);
  await f.run('retryAttachment(composer().entries[0])');
  assert.equal(f.uploads.length,2);
  assert.equal(f.uploads[1].body===file,true);
  f.uploads[1].respond({id:'retry-file',workspace_id:'workspace',name:file.name,size:file.size,state:'ready'});
  f.run('removeAttachment(scopeOf(),composer().entries[0].uid)');
  assert.equal(f.run('composer().entries.length'),0);
  assert.equal(f.library.get('workspace').length,1);
  assert.equal(f.requests.some(request=>request.method==='DELETE'),false);
});

test('oversized files show the backend limit and cannot be silently omitted from submission',async()=>{
  const f=fixture(async()=>response(detail),{limits:{max_file_bytes:8,max_task_attachments:4}});
  f.context.files=[{name:'too-large.bin',size:9}];
  f.run(`current='workspace';account='owner';actions={can_submit:true};$('prompt').value='must use file'`);
  await f.run('addAttachments(files)');
  assert.equal(f.uploads.length,0);
  assert.equal(f.run('composer().entries[0].error').includes('8 B'),true);
  assert.equal(f.elements.get('submit').disabled,true);
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  assert.equal(f.requests.some(request=>request.path.endsWith('/runs')),false);
});

test('capacity status is a friendly waiting state and raw errors are opt-in details',async()=>{
  const f=fixture(async()=>response({...detail,tasks:[{id:'task',state:'queued',error:'capacity occupied'}],lease:{state:'configuring'},actions:{can_submit:false}}));
  f.run(`current='workspace';account='owner'`);
  await f.run('detail(false)');
  assert.equal(f.elements.get('run-state').textContent.includes('正在恢复工作环境'),true);
  assert.equal(f.run(`$('notice').textContent.includes('capacity')`),false);
  const task=f.elements.get('tasks').children[0];
  assert.equal(task.children[0].textContent,'已排队');
  assert.equal(task.children[2].hidden,true);
  task.children[1].click();
  assert.equal(task.children[2].hidden,false);
  assert.equal(task.children[2].textContent,'capacity occupied');
});


test('agent identity comes from the workspace facts, retaining old OpenClaw workspaces',async()=>{
  let kind='hermes';
  const f=fixture(async()=>response({...detail,workspace:{agent_kind:kind}}));
  f.run(`current='workspace';account='owner'`);
  await f.run('detail(false)');
  assert.equal(f.elements.get('agent-kind').textContent,'当前工作空间：Hermes Agent');
  kind='openclaw';await f.run('detail(false)');
  assert.equal(f.elements.get('agent-kind').textContent,'当前工作空间：OpenClaw');
  kind=undefined;await f.run('detail(false)');
  assert.equal(f.elements.get('agent-kind').textContent,'Agent 类型待确认');
});


test('attachments alone can be submitted and a refreshed selection is revalidated without waking',async()=>{
  const f=fixture(async(path)=>path.endsWith('/runs')?response({task:{id:'file-only'},created:true},202):response({...detail,tasks:[],actions:{can_submit:true}}));
  f.context.files=[{name:'图片.png',size:3}];
  f.run(`current='workspace';account='owner';actions={can_submit:true}`);
  await f.run('addAttachments(files)');
  f.uploads[0].respond({id:'image-id',workspace_id:'workspace',name:'图片.png',size:3,state:'ready'});
  f.run('composers.clear();renderAttachments()');
  assert.equal(f.run('composer().entries[0].state'),'checking');
  await f.run('loadAttachments(scopeOf())');
  assert.equal(f.run('composer().entries[0].state'),'ready');
  assert.equal(f.elements.get('submit').disabled,false);
  await f.run(`$('send').onsubmit({preventDefault(){}})`);
  const posted=f.requests.find(request=>request.path.endsWith('/runs'));
  assert.equal(JSON.parse(posted.body).message,'');
  assert.equal(JSON.parse(posted.body).attachment_ids[0],'image-id');
  assert.equal(f.requests.some(request=>request.path.endsWith('/wake')),false);
});

test('accepting an old submission preserves a new draft and newly selected context',async()=>{
  let release;
  const f=fixture(async(path)=>path.endsWith('/runs')?new Promise(resolve=>{release=resolve;}):response({...detail,tasks:[],actions:{can_submit:true}}));
  f.context.files=[{name:'first.txt',size:2}];
  f.run(`current='workspace';account='owner';actions={can_submit:true};$('prompt').value='first request'`);
  await f.run('addAttachments(files)');
  f.uploads[0].respond({id:'first-id',workspace_id:'workspace',name:'first.txt',size:2,state:'ready'});
  const sending=f.run(`$('send').onsubmit({preventDefault(){}})`);
  f.run(`$('prompt').value='new draft';$('prompt').oninput();selectAttachment(scopeOf(),{id:'second-id',name:'second.txt',size:3,state:'ready'})`);
  release(response({task:{id:'accepted'},created:true},202));
  await sending;
  assert.equal(f.run('composer().text'),'new draft');
  assert.equal(f.elements.get('prompt').value,'new draft');
  assert.equal(f.run('composer().entries.length'),1);
  assert.equal(f.run('composer().entries[0].id'),'second-id');
});


test('admin saves the actual default agent and distinct templates without losing legacy configuration',async()=>{
  const admin=fs.readFileSync(new URL('../internal/portal/admin.html',import.meta.url),'utf8').match(/<script>([\s\S]*?)<\/script>/)[1];
  const f=fixture(async()=>response({}),{script:admin});
  let saved;
  let config={default_agent:'openclaw',hermes_template_id:'previous-hermes',hermes_compatibility_sha256:'1'.repeat(64),node_id:'node',node_name:'node name',broker_base_url:'http://broker.test',capacity_cpu:2,capacity_memory_mib:4096,idle_seconds:60,origin:'https://portal.test',secure_cookie:true,cube:{APIURL:'http://cube.test',APIKey:'',TemplateID:'existing-openclaw',ProxyScheme:'https',ProxyNodeIP:'127.0.0.1',ProxyPortHTTP:28980,SandboxDomain:'cube.test'}};
  f.context.mockRpc=async(path,method='GET',body)=>{
    if(path==='/config'&&method==='PUT'){saved=body;config=body;return {};}
    if(path==='/config')return {config,setup_required:false,limits:{min_cpu:2,min_memory_mib:2048,min_idle_seconds:60},defaults:{cube:{ProxyPortHTTP:80,SandboxDomain:'cube.test'}}};
    return {instances:[],users:[],models:[],runs:{queued:0,running:0,unknown:0,completed:0,failed:0},observed_at:1,idle_seconds:60};
  };
  f.run('rpc=mockRpc');await f.run('loadConfig()');
  assert.equal(f.elements.get('default-agent-label').textContent,'OpenClaw · CubeSandbox');
  await f.run(`$('default-agent').value='hermes';$('hermes-template-id').value='new-hermes';$('hermes-compatibility-sha256').value='2'.repeat(64);$('configure').onsubmit({preventDefault(){}})`);
  assert.equal(saved.default_agent,'hermes');
  assert.equal(saved.hermes_template_id,'new-hermes');
  assert.equal(saved.hermes_compatibility_sha256,'2'.repeat(64));
  assert.equal(saved.cube.TemplateID,'existing-openclaw');
  assert.equal(saved.cube.ProxyScheme,'https');
  assert.equal(saved.origin,'https://portal.test');
  assert.equal(saved.secure_cookie,true);
  assert.equal(f.elements.get('default-agent-label').textContent,'Hermes Agent · CubeSandbox');
});


test('an existing OpenClaw account prepares the backend default Hermes workspace without migrating old history',async()=>{
  let prepared=false;
  const f=fixture(async path=>{
    if(path.endsWith('/me'))return response({id:'owner',email:'owner@test',default_agent:'hermes'});
    if(path.endsWith('/models'))return new Promise(()=>{});
    if(path==='/api/v1/workspaces')return response(prepared?[{id:'new-hermes',agent_kind:'hermes'},{id:'old-openclaw',agent_kind:'openclaw'}]:[{id:'old-openclaw',agent_kind:'openclaw'}]);
    if(path.includes('/entry?prepare=1')){prepared=true;return response({workspace:{id:'new-hermes',agent_kind:'hermes'}});}
    if(path.endsWith('/artifacts'))return response([]);
    if(path.includes('/events?'))return response({events:[],cursor:'opaque-tail',has_more:false});
    return response({...detail,workspace:{agent_kind:'hermes'},messages:[],tasks:[]});
  });
  await f.run('init()');await f.subscriptionReady;
  assert.equal(f.run('current'),'new-hermes');
  assert.equal(f.elements.get('agent-kind').textContent,'当前工作空间：Hermes Agent');
  assert.equal(f.requests.some(request=>request.path.includes('/workspaces/old-openclaw/')),false);
  assert.equal(f.requests.some(request=>request.path.endsWith('/wake')),false);
  assert.equal(f.elements.get('workspaces').children.length,2);
});

test('an unavailable default agent falls back to identified old history without waking it',async()=>{
  const f=fixture(async path=>{
    if(path.endsWith('/me'))return response({id:'owner',email:'owner@test',default_agent:'hermes'});
    if(path.endsWith('/models'))return new Promise(()=>{});
    if(path==='/api/v1/workspaces')return response([{id:'old-openclaw',agent_kind:'openclaw'}]);
    if(path.includes('/entry?prepare=1'))return response({error:'template unavailable'},409);
    if(path.endsWith('/artifacts'))return response([]);
    if(path.includes('/events?'))return response({events:[],cursor:'opaque-tail',has_more:false});
    return response({...detail,workspace:{agent_kind:'openclaw'}});
  });
  await f.run('init()');await f.subscriptionReady;
  assert.equal(f.run('current'),'old-openclaw');
  assert.equal(f.elements.get('agent-kind').textContent,'当前工作空间：OpenClaw');
  assert.equal(f.elements.get('notice').textContent.includes('默认 Agent 暂未就绪'),true);
  assert.equal(f.requests.some(request=>request.path.endsWith('/wake')),false);
});

test('creating a workspace sends the selected replica and epoch', async () => {
  const models = [
    { deployment_id: 'same', id: '8k', instance_epoch: 'short', label: 'Qwen3', ready: true, placements: [{node_name:'east'}], context_window: 16384 },
    { deployment_id: 'same', id: '16k', instance_epoch: 'selected', label: 'Qwen3', ready: true, placements: [{node_name:'west'}], context_window: 32768 },
  ];
  const f = fixture(async (path, config) => {
    if (path.endsWith('/models')) return response({ models });
    if (path.endsWith('/workspaces')) return config.method === 'POST'
      ? response({ id: 'workspace' }, 201) : response([]);
    return response(detail);
  });
  await f.run("account='owner';loadModels(account)");
  const select = f.elements.get('models');
  const choice = (label) => select.children.find(option => option.textContent === label);
  assert.equal(choice('Qwen3 · east · 16384 tokens')?.disabled, false);
  const selected = choice('Qwen3 · west · 32768 tokens');
  assert.equal(selected?.disabled, false);
  select.value = selected.value;
  await f.elements.get('create').click();
  const request = f.requests.find((r) => r.method === 'POST' && r.path.endsWith('/workspaces'));
  assert.deepEqual(JSON.parse(request.body), { deployment_id: 'same', instance_id: '16k', instance_epoch: 'selected' });
});
