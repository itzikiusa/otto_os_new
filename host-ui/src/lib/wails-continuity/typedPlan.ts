import { parseK8sRoute } from '../k8s/viewState.ts';

// Stateless typed continuity planner. No application, storage, network or native imports.
// Source evidence and original24 tests live beside the private staged port.
export interface ScalarRecord { key: string; value: string; storage: 'localStorage' | 'sessionStorage'; group?: string }
export interface IndexedDBEnvelopeBinding { source_generation: string; snapshot_json: string; snapshot_sha256: string }
export interface ContinuityEnvelope { version?: 1 | 2; generation: string; records: ScalarRecord[]; indexed_db?: IndexedDBEnvelopeBinding }
export interface ContinuityAuthority {
  generation: string; windows: string[]; source_api_origin?: string; target_api_origin?: string;
  ids?: Record<string,string[]>; session_workspaces?: Record<string,string>; doc_workspaces?: Record<string,string>;
  doc_scopes?: Record<string,string>; request_workspaces?: Record<string,string>;
  user_connections?: Record<string,string[]>; user_clusters?: Record<string,string[]>; vault_paths?: Record<string,string[]>;
  selection_entities?: Record<string,{kind:string;workspace?:string}>;
}
export interface ContinuityConflict { key_sha256: string; reason: string }
export interface ContinuityPlan { generation: string; records: ScalarRecord[]; held: {record:unknown;reason:string}[]; conflicts: ContinuityConflict[]; indexed_db?: IndexedDBEnvelopeBinding }
export interface RedactedPlanSummary { ready:number; held:number; conflicts:number; plan_sha256:string }
// Dynamic JSON is checked field by field below. It is never executed or sanitized.
type JsonObject = Record<string, any>;
const POLICY: JsonObject = {"source_origins":["tauri://localhost","https://tauri.localhost","https://tauri.localhost:8443"],"excluded":["otto_token","otto_admin_token","otto_imp_token","otto_imp_start_ms","otto_onboarding_step","otto_base","otto_ui_write_allow","otto_ui_control_denied","otto_ui_last_crash","otto_ui_crash_reload_at"],"excluded_prefixes":["otto_mock","otto.debug.","otto.term.","otto_share:"],"exact":{"appearance_chrome":["otto_theme","otto_scheme","otto_direction","otto_accent","otto_ambient","otto_ambient_photo","otto_reduce_transparency","otto_zoom","otto_rail_expanded","otto_right_open","otto_right_tab","otto_right_width","otto_rail_width","otto_desktop_startup","otto_desktop_background"],"terminal":["otto_term_font","otto_term_font_family","otto_term_rtl_bidi","otto_term_copy_on_select","otto_term_option_as_meta","otto_term_screen_reader","otto_term_toolbar","otto_close_tab_pref","otto_term_option_meta_hint_shown"],"sidebar":["otto_sidebar_order","otto_sidebar_hidden","otto_sidebar_groups_collapsed","otto_sidebar_favorites","otto_sidebar_group_order"],"device_identity":["otto_client_id","otto_session_isolation"],"workspace_tabs":["otto_workspace","otto_nav_all_ws","otto_attention"],"split_layout":["otto_view_mode","otto_chat_panel_w"],"navigation":["otto_last_route","otto_side_pane"],"home_bar":["otto_home_views","otto_home_rotate","otto_bar_spaces","otto_bar_pref"],"git":["otto_git_auto_fetch","otto_git_open_tabs","otto_git_clone_dir","otto_diffnav_w","otto_git_graph_list_width","otto_git_graph_side_width"],"api_drafts":["otto_api_side","otto_api_side_width","otto_api_builder_h"],"database_drafts":["otto_db_open","otto_db_auto_vertical_cols","otto_db_auto_vertical_by_engine","otto_db_warm_on_click","otto_db_keep_alive","otto_db_row_limit","otto.db.resultBudgetMB","otto_connhub_filter","db.editorH","db.sideW","otto_db_export_dir","otto_db_export_format"],"conversation_drafts":["otto_conv_show_system"],"workbench_drafts":["otto.wb.preview","otto.wb.panel","otto.wb.newScope"],"vault_drafts":["otto_vault_last","otto_vault_view","otto_vault_tabs","otto_vault_graph_panel_width","otto_vault_left_w","otto_vault_left_open","otto_vault_right_open"],"browser":["otto_browser_live_engine","otto_browser_panel_version","otto_browser_agent_open","otto_browser_agent_h"],"kubernetes":["otto_k8s_autorefresh","otto_k8s_monitor_window","otto_k8s_monitor_cluster_window"],"files":["otto_sftp_local_dir","otto_right_folder","otto_palette_frecency","otto_files_show_hidden"],"agent_creation":["otto_new_session_prefs","otto_firstrun_dismissed"],"orchestrator":["otto_orch_optimize","otto_orch_fallback","otto_wf_ctx_open","otto_wf_ctx_width","otto_wf_ctx_tab","otto_wf_side_width","otto_wf_run_detail_h","otto_wf_dock_side","otto_wf_insp_side_w"],"swarm":["swarm.viewPct"]},"patterns":[["workspace_tabs","^otto_tabs_.+$"],["split_layout","^otto_(panes_|tile_order_|session_order_|tile_tracks_|tiled_pinned_).+$"],["git","^otto_(commit_composer:|pr_draft:|pr_tab_).+$"],["api_drafts","^otto_api_(tabs_v1:|storage_banner_dismissed:).+$"],["database_drafts","^otto_db_(tabs:|open:|view:|pipeline:).+$"],["conversation_drafts","^otto_(chat_draft:|session_view:|session_split_frac:).+$"],["workbench_drafts","^otto\\.wb\\.(unsaved\\.|tabs\\.|values\\.).+$"],["vault_drafts","^otto_vault_draft:.+$"],["vault_drafts","^otto_vault_tabs:.+$"],["browser","^otto_browser_agent_.+$"],["kubernetes","^otto_k8s_(ns:|known_ns:|ui:).+$"],["files","^otto\\.lastSelection\\..+$"],["files","^otto_folder_shortcuts:.+$"],["vault_drafts","^otto_vault_view:.+$"],["vault_drafts","^otto\\.vault\\.graph\\.filter\\.v1\\.[^:]+$"],["vault_drafts","^otto_vault_last:.+$"]],"window_exact":["otto_workspace","otto_view_mode","otto_last_route","otto_side_pane"],"window_patterns":["^otto_(tabs_|panes_|tile_order_|session_order_|tile_tracks_|tiled_pinned_).+$","^otto_(session_view:|session_split_frac:).+$"],"enums":{"otto_desktop_startup":["desktop","resume"],"otto_desktop_background":["system","static","off"],"otto_theme":["native","pro-dark","warm"],"otto_scheme":["auto","light","dark"],"otto_direction":["ltr","rtl"],"otto_term_font_family":["system","cousine","menlo"],"otto_session_isolation":["0","1"],"otto_db_export_format":["csv","csv_with_names","tsv","tsv_with_names","json","ndjson"],"otto_k8s_monitor_window":["1h","6h","24h","7d"],"otto_k8s_monitor_cluster_window":["1h","6h","24h","7d"]},"json_arrays":["otto_sidebar_order","otto_sidebar_hidden","otto_sidebar_groups_collapsed","otto_sidebar_favorites","otto_sidebar_group_order"],"json_array_patterns":["^otto_tabs_.+$","^otto_tile_order_.+$"]};

class Conflict extends Error {}
function need(condition:unknown,reason='schema_conflict'):asserts condition {if(!condition)throw new Conflict(reason);}
const text=(v:unknown):v is string=>typeof v==='string';
const number=(v:unknown):v is number=>typeof v==='number'&&Number.isFinite(v);
const integer=(v:unknown):v is number=>typeof v==='number'&&Number.isInteger(v);
const dictionary=(v:unknown):v is JsonObject=>v!==null&&typeof v==='object'&&!Array.isArray(v);
const strings=(v:unknown):v is string[]=>Array.isArray(v)&&v.every(text);
const member=(value:unknown,choices:readonly unknown[]):void=>need(choices.some(c=>typeof c===typeof value&&c===value));
const nullable=(v:unknown,check:(v:any)=>boolean):void=>need(v===null||check(v));
function object(v:any,required:string[]=[],optional:string[]=[]):JsonObject {
  need(dictionary(v)&&required.every(k=>Object.hasOwn(v,k))&&Object.keys(v).every(k=>required.includes(k)||optional.includes(k)));
  return v;
}
const clone=<T>(value:T):T=>structuredClone(value);
function full(pattern:string,value:string):boolean {const match=new RegExp(pattern).exec(value);return match!==null&&match[0]===value;}
function baseKey(key:unknown):{owner:string|null;base:string} {
  need(text(key)&&key.length>0&&!key.includes('\0'),'key_metadata');
  const value=key as string;const match=/^otto_win_([^:]+)::(.+)$/.exec(value);
  return match&&match[0]===value?{owner:match[1],base:match[2]}:{owner:null,base:value};
}
function classifyKey(key:string,windows:Set<string>):string {
  const {owner,base}=baseKey(key);
  if(POLICY.excluded.includes(base)||POLICY.excluded_prefixes.some((p:string)=>base.startsWith(p)))return 'excluded';
  if(owner!==null) {
    if(!windows.has(owner))return 'window_conflict';
    if(!POLICY.window_exact.includes(base)&&!POLICY.window_patterns.some((p:string)=>full(p,base)))return 'unknown_conflict';
  }
  for(const [group,keys] of Object.entries(POLICY.exact) as [string,string[]][])if(keys.includes(base))return group;
  for(const [group,pattern] of POLICY.patterns as [string,string][])if(full(pattern,base))return group;
  return 'unknown_conflict';
}
// JSON.parse alone overwrites duplicate fields. Detect them before producing
// any typed value; values remain the original scalar in the returned plan.
function parse(raw:string):any {
  try {
    const decoded=JSON.parse(raw);let at=0;
    const ws=()=>{while(/\s/.test(raw[at]??'')&&at<raw.length)at++;};
    const quoted=():string=>{const start=at++;while(at<raw.length){const c=raw[at++];if(c==='\\'){at++;continue;}if(c==='"')return JSON.parse(raw.slice(start,at));}throw new Error();};
    const scan=():void=>{
      ws();const c=raw[at];
      if(c==='{') {at++;ws();const keys=new Set<string>();if(raw[at]==='}'){at++;return;}
        for(;;){ws();const key=quoted();if(keys.has(key))throw new Error();keys.add(key);ws();at++;scan();ws();if(raw[at++]==='}')return;}
      }
      if(c==='['){at++;ws();if(raw[at]===']'){at++;return;}for(;;){scan();ws();if(raw[at++]===']')return;}}
      if(c==='"'){quoted();return;}
      while(at<raw.length&&!/[\s,}\]]/.test(raw[at]))at++;
    };
    scan();return decoded;
  } catch {throw new Conflict('schema_conflict');}
}

class Validator {
  a:ContinuityAuthority;
  constructor(authority:ContinuityAuthority){this.a=authority;}
  ref(kind:string,value:any,scope?:string):void {
    need(text(value)&&(this.a.ids?.[kind]??[]).includes(value),'reference_conflict');
    if(scope!==undefined) {
      const relation:Record<string,string>={sessions:'session_workspaces',workbench_docs:'doc_workspaces',api_requests:'request_workspaces'};
      const name=relation[kind];
      if(name) {
        const globalDoc=kind==='workbench_docs'&&this.a.doc_scopes?.[value]==='global';
        need(globalDoc||(this.a as any)[name]?.[value]===scope,'reference_conflict');
      }
    }
  }
  workspace(value:any):void {if(value!=='scratch'&&value!=='')this.ref('workspaces',value);}
  kube(tail:string):void {
    const parts=tail.split(':');need(parts.length===2);const [user,cluster]=parts;
    this.ref('users',user);this.ref('clusters',cluster);
    need((this.a.user_clusters?.[user]??[]).includes(cluster),'reference_conflict');
  }
  scoped(tail:string,kind:string,association:string):string {
    const parts=tail.split(':');let identity:string;
    if(parts[0]==='user') {
      need(parts.length===3);const user=parts[1];identity=parts[2];this.ref('users',user);this.ref(kind,identity);
      need(((this.a as any)[association]?.[user]??[]).includes(identity),'reference_conflict');
    } else if(parts.length===1){identity=parts[0];this.ref(kind,identity);}
    else {need(parts.length===2);this.workspace(parts[0]);identity=parts[1];this.ref(kind,identity);}
    return identity;
  }
  route(route:any,source:'advisory'|'last_route'|'side_pane'='advisory'):void {
    need(text(route));
    if(source==='last_route'){need(route.startsWith('#/'));route=route.slice(2);}
    else {if(route.startsWith('#/'))route=route.slice(2);if(route.startsWith('/'))route=route.slice(1);}
    const parts=route.split('/');need(!['s','room','room-host','game-room','snip','bar','tray'].includes(parts[0]));
    const persisted=source!=='advisory';
    let routeModule=parts[0];
    if(persisted) {
      try {routeModule=decodeURIComponent(routeModule);} catch { /* Keep other route families on their existing path. */ }
    }
    if(persisted&&routeModule==='kubernetes') {
      // Match Router segment boundaries, but preserve the original stored route.
      const decoded=parts.map(part=>decodeURIComponent(part));
      const selected=parseK8sRoute(decoded);
      if(decoded[1]==='monitor') {
        need(decoded.length<=4&&decoded.every(Boolean));
        if(selected.view==='fleet') member(selected.tab,['overview','table','events','requests']);
        else if(selected.view==='monitor') member(selected.tab,['workloads','events','insights','settings']);
      }
      if(selected.view==='monitor'||selected.view==='resources') {
        need(!selected.clusterId.includes('/'));
        this.ref('clusters',selected.clusterId);
      }
      return;
    }
    const kinds:Record<string,string>={agents:'sessions',history:'sessions',git:'repos',workbench:'workbench_docs',connections:'connections',kubernetes:'clusters'};
    if(kinds[parts[0]]&&parts.length>1&&parts[1])this.ref(kinds[parts[0]],parts[1]);
  }
  layout(value:any,workspace:string):void {
    need(dictionary(value));
    if(value.v!==2) {
      object(value,[],['panes','axis']);need(strings(value.panes??[]));member(value.axis??'col',['row','col']);
      for(const id of value.panes??[])this.ref('sessions',id,workspace);return;
    }
    object(value,['v','tree','focused']);const keys=new Set<string>(),leaves:string[]=[];
    const node=(n:any,depth=0):void=>{
      need(depth<=30&&dictionary(n)&&text(n.key)&&!keys.has(n.key));keys.add(n.key);
      if(n.kind==='leaf'){object(n,['kind','key','session']);this.ref('sessions',n.session,workspace);leaves.push(n.key);}
      else {object(n,['kind','key','axis','frac','a','b']);member(n.kind,['split']);member(n.axis,['row','col']);need(number(n.frac)&&n.frac>=.1&&n.frac<=.9);node(n.a,depth+1);node(n.b,depth+1);}
    };
    if(value.tree!==null)node(value.tree);
    need(leaves.length<=15&&(value.focused===null||leaves.includes(value.focused)));
  }
  api(value:any,workspace:string):void {
    object(value,['tabs','active']);need(Array.isArray(value.tabs)&&integer(value.active));need(value.active>=0&&value.active<Math.max(1,value.tabs.length));
    const seen=new Set<string>();
    for(const d of value.tabs) {
      object(d,['requestId','name','kind','method','url','headers','query','body_mode','body','auth'],['tabId','proto','grpc_method','settings','ssh_connection_id','pre_request_script','post_response_script','graphql_variables','docs','collectionHint','historyReplay']);
      for(const key of ['name','method','url','body'])need(text(d[key]));
      for(const key of ['tabId','proto','grpc_method','pre_request_script','post_response_script','graphql_variables','docs'])if(Object.hasOwn(d,key))need(text(d[key]));
      if(Object.hasOwn(d,'tabId')){need(!seen.has(d.tabId));seen.add(d.tabId);}
      member(d.kind,['http','sse','websocket','grpc']);member(d.body_mode,['none','json','raw','form','multipart','graphql']);
      for(const field of ['headers','query']){
        need(Array.isArray(d[field]));for(const pair of d[field]){object(pair,['key','value'],['enabled']);need(text(pair.key)&&text(pair.value));if(Object.hasOwn(pair,'enabled'))need(typeof pair.enabled==='boolean');}
      }
      if(d.requestId!==null)this.ref('api_requests',d.requestId,workspace);
      for(const [field,kind] of [['ssh_connection_id','connections'],['collectionHint','api_collections']])if(d[field]!=null)this.ref(kind,d[field]);
      const auth=d.auth;need(dictionary(auth));
      const fields:Record<string,string[]>={none:[],bearer:['token'],basic:['username','password'],api_key:['key','value','in'],oauth2:['grant','token_url','client_id','client_secret','scope','username','password','refresh_token','access_token','token_type']};
      need(Object.hasOwn(fields,auth.type));object(auth,['type',...fields[auth.type]],auth.type==='oauth2'?['authorization_url']:[]);
      for(const val of Object.values(auth)){
        if(dictionary(val)){object(val,['$secret']);this.ref('secret_refs',val.$secret);}else need(text(val));
      }
      if(auth.type==='api_key')member(auth.in,['header','query']);
      if(auth.type==='oauth2')member(auth.grant,['client_credentials','password','refresh_token','authorization_code']);
      if(Object.hasOwn(d,'settings')){const s=object(d.settings,['timeout_ms','follow_redirects','verify_ssl']);nullable(s.timeout_ms,x=>number(x)&&x>=0);need(typeof s.follow_redirects==='boolean'&&typeof s.verify_ssl==='boolean');}
      if(Object.hasOwn(d,'historyReplay')){const h=object(d.historyReplay,['reason'],['body','requestId']);need(text(h.reason));if(Object.hasOwn(h,'body'))need(text(h.body));if(Object.hasOwn(h,'requestId'))this.ref('api_requests',h.requestId,workspace);}
    }
  }
  database(base:string,value:any):void {
    const split=base.slice('otto_db_'.length).indexOf(':');need(split>=0);
    const rest=base.slice('otto_db_'.length),kind=rest.slice(0,split),tail=rest.slice(split+1);
    if(kind==='open'){
      if(tail.startsWith('user:'))this.ref('users',tail.slice(5));else this.workspace(tail);
      this.openConnections(value,tail.startsWith('user:')?tail.slice(5):undefined);return;
    }
    const conn=this.scoped(tail,'connections','user_connections');
    if(kind==='view'){object(value,['main','side'],['view']);member(value.main,['query','builder','structure','diagram','dashboards']);member(value.side,['schema','saved','history']);if(Object.hasOwn(value,'view'))member(value.view,['grid','vertical','json']);}
    else if(kind==='pipeline'){
      object(value,['collection','stages']);need(text(value.collection)&&Array.isArray(value.stages));
      for(const stage of value.stages){object(stage,['op','body']);need(text(stage.body));member(stage.op,['$match','$project','$sort','$limit','$skip','$group','$unwind','$lookup','$addFields','$count','raw']);}
    } else if(kind==='tabs'){
      object(value,['tabs','activeTab','activeDb']);need(Array.isArray(value.tabs)&&integer(value.activeTab));need(value.activeTab>=0&&value.activeTab<Math.max(1,value.tabs.length));nullable(value.activeDb,text);
      const local=new Set<string>();let pending=false;
      for(const tab of value.tabs){
        object(tab,['uid','name','statement','vars'],['savedQueryId','pending','timeout_ms','mask','viewMode','pinned','agent']);
        need(text(tab.uid)&&!local.has(tab.uid)&&text(tab.name)&&text(tab.statement));local.add(tab.uid);need(dictionary(tab.vars));
        for(const variable of Object.values(tab.vars)){
          if(text(variable))continue;object(variable,['value','type','escape']);const v=variable as JsonObject;need(text(v.value)&&typeof v.escape==='boolean');member(v.type,['string','number','raw']);
        }
        if(tab.savedQueryId!=null)this.ref('saved_queries',tab.savedQueryId);
        for(const name of ['mask','pinned'])if(Object.hasOwn(tab,name))need(typeof tab[name]==='boolean');
        if(Object.hasOwn(tab,'viewMode'))member(tab.viewMode,['grid','vertical','json']);if(tab.timeout_ms!=null)need(number(tab.timeout_ms)&&tab.timeout_ms>=0);
        if(tab.agent!=null){const a=object(tab.agent,['session_id','label']);this.ref('sessions',a.session_id);need(text(a.label));}
        if(tab.pending!=null){const marker=object(tab.pending,['queryId','connId'],['startedAt','sql','node']);need(text(marker.queryId)&&marker.connId===conn);if(Object.hasOwn(marker,'sql'))need(text(marker.sql));if(Object.hasOwn(marker,'startedAt'))need(number(marker.startedAt));if(Object.hasOwn(marker,'node'))nullable(marker.node,text);pending=true;}
      }
      need(!pending,'runtime_rebind_required');
    } else throw new Conflict('unknown_conflict');
  }
  openConnections(value:any,user?:string):void {
    object(value,['open','selected']);need(strings(value.open));
    for(const conn of value.open){this.ref('connections',conn);if(user!==undefined)need((this.a.user_connections?.[user]??[]).includes(conn),'reference_conflict');}
    need(value.selected===null||value.open.includes(value.selected));
  }
  workbench(base:string,v:any):void {
    const suffix=base.slice('otto.wb.'.length);
    if(suffix==='panel')member(v,['none','placeholders','history']);
    else if(suffix==='newScope')member(v,['global','workspace']);
    else if(suffix==='preview'){need(dictionary(v));for(const [id,flag] of Object.entries(v)){this.ref('workbench_docs',id);need(typeof flag==='boolean');}}
    else {
      const at=suffix.indexOf('.');need(at>=0);const family=suffix.slice(0,at),id=suffix.slice(at+1);
      if(family==='tabs'){this.workspace(id);object(v,['tabs','active']);need(strings(v.tabs));for(const doc of v.tabs)this.ref('workbench_docs',doc,id);need(v.active===null||v.tabs.includes(v.active));}
      else if(family==='unsaved'){this.ref('workbench_docs',id);object(v,['content','at']);need(text(v.content)&&number(v.at));}
      else if(family==='values'){this.ref('workbench_docs',id);need(dictionary(v)&&Object.values(v).every(text));}
      else throw new Conflict('unknown_conflict');
    }
  }
  vault(base:string,v:any):void {
    if(base==='otto_vault_last'){this.ref('vaults',v);return;}
    if(base.startsWith('otto_vault_draft:')){
      const rest=base.slice('otto_vault_draft:'.length),at=rest.indexOf(':');need(at>=0);const vid=rest.slice(0,at),path=rest.slice(at+1);this.ref('vaults',vid);need((this.a.vault_paths?.[vid]??[]).includes(path),'reference_conflict');
      if(v===null)return;object(v,['content'],['hash']);need(text(v.content));if(Object.hasOwn(v,'hash'))need(text(v.hash));
    } else if(base.startsWith('otto_vault_tabs:')){
      const vid=base.slice('otto_vault_tabs:'.length);this.ref('vaults',vid);object(v,['tabs','active','mode','graphLocal','historyPath','historySince']);need(Array.isArray(v.tabs));
      for(const tab of v.tabs){object(tab,['kind','path']);member(tab.kind,['note','file']);need((this.a.vault_paths?.[vid]??[]).includes(tab.path),'reference_conflict');}
      need(integer(v.active)&&v.active>=-1&&v.active<Math.max(0,v.tabs.length)&&typeof v.graphLocal==='boolean');member(v.mode,['note','graph','empty','docs-agents','file','trash','history']);need(text(v.historyPath)&&text(v.historySince));
    } else if(base.startsWith('otto_vault_view:')){this.ref('vaults',base.slice('otto_vault_view:'.length));member(v,['edit','read','split']);}
    else throw new Conflict('schema_unqualified');
  }
  k8sUI(value:any):void {
    object(value,['filters','drawerTab','scroll','monitor']);need(dictionary(value.filters)&&Object.values(value.filters).every(text));need(dictionary(value.scroll)&&Object.values(value.scroll).every(x=>number(x)&&x>=0));member(value.drawerTab,['overview','manifest','describe','events','logs','terminal','metrics','pods','http']);
    const m=object(value.monitor,['ns','filter','sortKey','sortDir','expanded','classFilter','scrollTop']);for(const field of ['ns','filter','sortKey','classFilter'])need(text(m[field]));member(m.sortDir,[-1,1]);nullable(m.expanded,text);need(number(m.scrollTop)&&m.scrollTop>=0);
  }
  barSpaces(value:any):void {
    object(value,['active','spaces']);need(integer(value.active)&&value.active>=0&&value.active<4&&Array.isArray(value.spaces)&&value.spaces.length===4);
    for(const sp of value.spaces){object(sp,['name','workspaceId','provider','model','thread']);need(text(sp.name)&&text(sp.provider)&&text(sp.model)&&Array.isArray(sp.thread));if(sp.workspaceId!==null)this.workspace(sp.workspaceId);
      for(const turn of sp.thread){object(turn,['id','q','a','tone','at'],['detail','route','source']);for(const field of ['id','q','a'])need(text(turn[field]));need(number(turn.at));member(turn.tone,['pending','ok','info','warn','error']);for(const field of ['detail','route','source'])if(Object.hasOwn(turn,field))need(text(turn[field]));if(turn.route)this.route(turn.route);need(turn.tone!=='pending','runtime_rebind_required');}
    }
  }
  homeConfig(kind:string,config:any):void {
    const fields:Record<string,string[]>={sessions:[],'mission-control':['limit'],'db-dashboard':['dashboardId'],k8s:['window'],insights:[],usage:['days'],classrooms:['view','room']};
    need(Object.hasOwn(fields,kind));object(config,[],fields[kind]);if(config.dashboardId)this.ref('db_dashboards',config.dashboardId);
    if(Object.hasOwn(config,'limit'))need(number(config.limit)&&config.limit>=5);if(Object.hasOwn(config,'days'))member(config.days,[1,7,30]);if(Object.hasOwn(config,'window'))member(config.window,['1h','6h','24h','7d']);if(Object.hasOwn(config,'view'))member(config.view,['3d','list']);if(config.room!=null)this.workspace(config.room);
  }
  validate(base:string,raw:string):void {
    const enums:Record<string,string[]>={...POLICY.enums,otto_ambient:['none','subtle','wallpaper'],otto_close_tab_pref:['','archive','delete'],otto_view_mode:['tabs','tiled','mission'],otto_browser_live_engine:['native','remote'],otto_browser_panel_version:['v1','v2'],otto_api_side:['collections','automations','history'],otto_bar_pref:['auto','pinned','docked','hidden'],otto_connhub_filter:['all','ssh','mysql','postgres','redis','mongodb','clickhouse','kafka','custom'],otto_wf_ctx_tab:['files','agents']};
    if(['db.editorH','db.sideW','swarm.viewPct'].includes(base)){need(raw.trim()!==''&&Number.isFinite(Number(raw)));return;}
    if(base==='otto_db_export_dir')return;
    if(base.startsWith('otto_vault_last:')){this.workspace(base.slice('otto_vault_last:'.length));this.ref('vaults',raw);return;}
    if(base.startsWith('otto.vault.graph.filter.v1.')){
      this.ref('vaults',base.slice('otto.vault.graph.filter.v1.'.length));
      const v=object(parse(raw),[],['services','types','tags','anchors','hops','rollup','colorBy']);
      for(const k of ['services','types','tags','anchors'])if(Object.hasOwn(v,k))need(strings(v[k]));
      if(Object.hasOwn(v,'hops'))need(number(v.hops));
      if(Object.hasOwn(v,'rollup'))member(v.rollup,['none','service','type']);
      if(Object.hasOwn(v,'colorBy'))member(v.colorBy,['service','type']);
      return;
    }
    if(Object.hasOwn(enums,base)){member(raw,enums[base]);return;}
    const flags=['otto_reduce_transparency','otto_rail_expanded','otto_right_open','otto_term_rtl_bidi','otto_term_copy_on_select','otto_term_option_as_meta','otto_term_screen_reader','otto_term_toolbar','otto_term_option_meta_hint_shown','otto_nav_all_ws','otto_home_rotate','otto_db_warm_on_click','otto_db_keep_alive','otto_conv_show_system','otto_browser_agent_open','otto_k8s_autorefresh','otto_files_show_hidden','otto_firstrun_dismissed','otto_orch_optimize','otto_orch_fallback','otto_wf_ctx_open','otto_wf_dock_side','otto_vault_left_open','otto_vault_right_open'];
    if(flags.includes(base)||base.startsWith('otto_pr_draft:')||base.startsWith('otto_api_storage_banner_dismissed:')){
      member(raw,['0','1']);if(base.startsWith('otto_pr_draft:'))this.ref('repos',base.slice('otto_pr_draft:'.length));if(base.startsWith('otto_api_storage_banner_dismissed:'))this.workspace(base.slice('otto_api_storage_banner_dismissed:'.length));return;
    }
    const nums=['otto_zoom','otto_term_font','otto_right_width','otto_rail_width','otto_chat_panel_w','otto_diffnav_w','otto_git_graph_list_width','otto_git_graph_side_width','otto_api_side_width','otto_api_builder_h','otto_db_auto_vertical_cols','otto_db_row_limit','otto.db.resultBudgetMB','otto_vault_graph_panel_width','otto_vault_left_w','otto_browser_agent_h','otto_wf_ctx_width','otto_wf_side_width','otto_wf_run_detail_h','otto_wf_insp_side_w'];
    if(nums.includes(base)||base.startsWith('otto_session_split_frac:')){
      need(raw.trim()!==''&&!/^[-+]?0[xob]/i.test(raw.trim()));const n=Number(raw);need(Number.isFinite(n)&&n>=0);
      if(base.startsWith('otto_session_split_frac:')){this.ref('sessions',base.slice('otto_session_split_frac:'.length));need(n>0&&n<1);}return;
    }
    if(base==='otto_client_id'){need(raw.length>0);return;}
    if(base==='otto_workspace'){this.workspace(raw);return;}
    if(base==='otto_last_route'){this.route(raw,'last_route');return;}
    if(base.startsWith('otto_chat_draft:')){this.ref('sessions',base.slice('otto_chat_draft:'.length));return;}
    if(base.startsWith('otto_session_view:')){this.ref('sessions',base.slice('otto_session_view:'.length));member(raw,['chat','terminal','split']);return;}
    if(base.startsWith('otto_browser_agent_')){const ws=base.slice('otto_browser_agent_'.length);this.workspace(ws);this.ref('sessions',raw,ws);return;}
    if(base.startsWith('otto_pr_tab_')){const tail=base.slice('otto_pr_tab_'.length),at=tail.lastIndexOf('_');need(at>=0&&/^\d+$/.test(tail.slice(at+1)));this.ref('repos',tail.slice(0,at));member(raw,['summary','files','commits','review']);return;}
    if(['otto_git_clone_dir','otto_sftp_local_dir','otto_accent'].includes(base))return;
    if(base==='otto_right_tab'){need(['git','files','notes','activity','outputs','info','browser','api','canvas'].includes(raw)||raw.startsWith('page:'));return;}
    if(base.startsWith('otto_k8s_ns:')){this.kube(base.slice('otto_k8s_ns:'.length));return;}
    if(base.startsWith('otto_vault_view:')||base==='otto_vault_last'){this.vault(base,raw);return;}
    if(base.startsWith('otto.lastSelection.')){
      // The source helper remembers an opaque per-device selection and checks
      // the currently authorized list on use. A stale value is valid memory,
      // not a copied relational membership or remote/file existence claim.
      const producers:Record<string,string>={"workflows":"workflows","swarm":"swarms","product":"product_stories","assistant":"assistant_threads","loops":"goal_loops","scheduled-tasks":"scheduled_tasks","mission-control":"work_items","proof":"proof_packs","canvas":"canvas_scenes","brokers":"broker_clusters","aws.sqs":"aws_sqs","aws.logs":"aws_logs","skills-lab":"skills","context-library.skills":"context_skills","context-library.souls":"context_souls","context-library.context":"context_files","history":"history_entries","insights":"insight_reports","run-with-otto":"run_with_otto"};
      const page=base.slice('otto.lastSelection.'.length),binding=this.a.selection_entities?.[page];
      need(Object.hasOwn(producers,page)&&dictionary(binding)&&binding.kind===producers[page],'reference_schema_unqualified');
      if(binding!.workspace!==undefined)this.workspace(binding!.workspace);
      return;
    }
    const v=parse(raw);
    if(POLICY.json_arrays.includes(base)){need(strings(v));return;}
    if(base.startsWith('otto_tabs_')){const ws=base.slice('otto_tabs_'.length);this.workspace(ws);need(strings(v));for(const sid of v)this.ref('sessions',sid,ws);}
    else if(base.startsWith('otto_panes_')){const ws=base.slice('otto_panes_'.length);this.workspace(ws);this.layout(v,ws);}
    else if(base.startsWith('otto_tile_order_')||base.startsWith('otto_tiled_pinned_')){const prefix=base.startsWith('otto_tile_order_')?'otto_tile_order_':'otto_tiled_pinned_',ws=base.slice(prefix.length);this.workspace(ws);need(strings(v));for(const sid of v)this.ref('sessions',sid,ws);}
    else if(base.startsWith('otto_session_order_')){const ws=base.slice('otto_session_order_'.length);this.workspace(ws);object(v,['mode','order']);member(v.mode,['recent','manual','tokens']);need(strings(v.order));for(const sid of v.order)this.ref('sessions',sid,ws);}
    else if(base.startsWith('otto_tile_tracks_')){this.workspace(base.slice('otto_tile_tracks_'.length));need(dictionary(v));for(const [shape,rawTracks] of Object.entries(v)){need(full('[1-9][0-9]*x[1-9][0-9]*',shape));const tracks=object(rawTracks,['rows','cols']);need(Array.isArray(tracks.rows)&&Array.isArray(tracks.cols));need(tracks.rows.every((x:any)=>number(x)&&x>0));need(tracks.cols.every((row:any)=>Array.isArray(row)&&row.every(x=>number(x)&&x>0)));}}
    else if(base.startsWith('otto_api_tabs_v1:')){const ws=base.slice('otto_api_tabs_v1:'.length);this.workspace(ws);this.api(v,ws);}
    else if(['otto_db_tabs:','otto_db_open:','otto_db_view:','otto_db_pipeline:'].some(p=>base.startsWith(p)))this.database(base,v);
    else if(base==='otto_db_open')this.openConnections(v);
    else if(base.startsWith('otto.wb.'))this.workbench(base,v);
    else if(base.startsWith('otto_vault_draft:')||base.startsWith('otto_vault_tabs:'))this.vault(base,v);
    else if(base==='otto_new_session_prefs'){object(v,[],['provider','browser']);if(Object.hasOwn(v,'provider'))need(text(v.provider));if(Object.hasOwn(v,'browser'))need(typeof v.browser==='boolean');}
    else if(base==='otto_side_pane'){object(v,['route','share','placement']);nullable(v.route,text);if(v.route!==null)this.route(v.route,'side_pane');need(number(v.share)&&v.share>0&&v.share<1);member(v.placement,['leading','trailing']);}
    else if(base==='otto_ambient_photo'){object(v,['light','dark']);need(text(v.light)&&text(v.dark));}
    else if(base==='otto_git_open_tabs'){object(v,['openRepoIds','activeRepoId','sub']);need(strings(v.openRepoIds)&&dictionary(v.sub));for(const id of v.openRepoIds)this.ref('repos',id);need(v.activeRepoId===null||v.openRepoIds.includes(v.activeRepoId));for(const [id,tab] of Object.entries(v.sub)){this.ref('repos',id);member(tab,['graph','prs','review','changes','history','focus']);}}
    else if(base==='otto_git_auto_fetch'){object(v,['enabled','intervalSec']);need(typeof v.enabled==='boolean'&&number(v.intervalSec)&&v.intervalSec>=30);}
    else if(base.startsWith('otto_commit_composer:')){this.ref('repos',base.slice('otto_commit_composer:'.length));object(v,['subject','body','draftedAt'],['pending']);need(text(v.subject)&&text(v.body));nullable(v.draftedAt,number);if(v.pending!=null)throw new Conflict('runtime_rebind_required');}
    else if(base.startsWith('otto_folder_shortcuts:')){object(v,['favorites','recents']);need(strings(v.favorites)&&strings(v.recents));}
    else if(base.startsWith('otto_k8s_known_ns:')){this.kube(base.slice('otto_k8s_known_ns:'.length));need(strings(v));}
    else if(base.startsWith('otto_k8s_ui:')){this.kube(base.slice('otto_k8s_ui:'.length));this.k8sUI(v);}
    else if(base==='otto_bar_spaces')this.barSpaces(v);
    else if(base==='otto_db_auto_vertical_by_engine'){object(v,[],['mongodb','mysql','postgres','clickhouse','redis']);need(Object.values(v).every(x=>number(x)&&x>=0&&x<=500));}
    else if(base==='otto_attention'){object(v,['raised','seen','notice']);for(const times of Object.values(v)){need(dictionary(times));for(const [sid,at] of Object.entries(times as JsonObject)){this.ref('sessions',sid);need(number(at));}}}
    else if(base==='otto_right_folder'){need(dictionary(v));for(const [ws,path] of Object.entries(v)){this.workspace(ws);need(text(path));}}
    else if(base==='otto_palette_frecency'){need(dictionary(v));for(const rawEntry of Object.values(v)){const entry=object(rawEntry,['count','lastUsed']);need(number(entry.count)&&entry.count>=0&&number(entry.lastUsed));}}
    else if(base==='otto_home_views'){
      need(Array.isArray(v)&&v.length<=4);
      for(const view of v){object(view,['id','name','boxes']);need(text(view.id)&&text(view.name)&&Array.isArray(view.boxes)&&view.boxes.length<=8);
        for(const box of view.boxes){object(box,['id','kind','w','h','config']);need(text(box.id)&&text(box.kind)&&number(box.w)&&box.w>=3&&box.w<=12&&number(box.h)&&box.h>=2&&box.h<=12&&dictionary(box.config));this.homeConfig(box.kind,box.config);}}
    } else throw new Conflict('schema_unqualified');
  }
}

function utf8(value:string):Uint8Array {
  if(typeof value!=='string')throw new Error('scalar_type');
  // TextEncoder replaces lone UTF16 code units; migration must never do that.
  for(let i=0;i<value.length;i++){
    const unit=value.charCodeAt(i);
    if(unit>=0xd800&&unit<=0xdbff){const next=value.charCodeAt(++i);if(!(next>=0xdc00&&next<=0xdfff))throw new Error('unrepresentable_scalar');}
    else if(unit>=0xdc00&&unit<=0xdfff)throw new Error('unrepresentable_scalar');
  }
  return new TextEncoder().encode(value);
}
async function sha256(bytes:Uint8Array):Promise<string> {
  const digest=await globalThis.crypto.subtle.digest('SHA-256',bytes as Uint8Array<ArrayBuffer>);
  return [...new Uint8Array(digest)].map(n=>n.toString(16).padStart(2,'0')).join('');
}
function pythonKeyOrder(a:string,b:string):number {
  const aa=Array.from(a),bb=Array.from(b);for(let i=0;i<Math.min(aa.length,bb.length);i++){const diff=aa[i].codePointAt(0)!-bb[i].codePointAt(0)!;if(diff)return diff;}return aa.length-bb.length;
}
function canonical(value:any):string {
  if(Array.isArray(value))return '['+value.map(canonical).join(',')+']';
  if(dictionary(value))return '{'+Object.keys(value).sort(pythonKeyOrder).map(k=>canonical(k)+':'+canonical(value[k])).join(',')+'}';
  const json=JSON.stringify(value);if(json===undefined)throw new Error('plan_metadata');
  return json.replace(/[\u007f-\uffff]/g,c=>'\\u'+c.charCodeAt(0).toString(16).padStart(4,'0'));
}

export async function planContinuity(envelope:ContinuityEnvelope,authority:ContinuityAuthority):Promise<ContinuityPlan> {
  if(!dictionary(envelope)||!dictionary(authority)||typeof envelope.generation!=='string'||!full('[0-9a-f]{64}',envelope.generation)||envelope.generation!==authority.generation)throw new Error('generation_conflict');
  need(Array.isArray(envelope.records));const validator=new Validator(authority);
  const result:ContinuityPlan={generation:envelope.generation,records:[],held:[],conflicts:[]};
  if(Object.hasOwn(envelope,'indexed_db')) {
    const selected=envelope.indexed_db;
    need(envelope.version===2&&dictionary(selected)&&Object.keys(selected).length===3&&Object.keys(selected).every(k=>['source_generation','snapshot_json','snapshot_sha256'].includes(k)),'indexed_db_binding_conflict');
    need(selected.source_generation===envelope.generation&&typeof selected.snapshot_json==='string'&&full('[0-9a-f]{64}',selected.snapshot_sha256),'indexed_db_generation_conflict');
    need(await sha256(utf8('otto-continuity-indexeddb-v1\0'+selected.snapshot_json))===selected.snapshot_sha256,'indexed_db_digest_conflict');
    // The pre-App product codec performs the complete editor/ring validation
    // before writes; this pure planner binds its exact selected wire bytes.
    const snapshot=JSON.parse(selected.snapshot_json);
    need(dictionary(snapshot)&&snapshot.version===1&&Object.keys(snapshot).length===3&&Object.hasOwn(snapshot,'editor')&&Object.hasOwn(snapshot,'clip'),'indexed_db_schema_conflict');
    result.indexed_db=clone(selected);
  } else need(envelope.version===undefined||envelope.version===1,'indexed_db_snapshot_required');
  const seen=new Set<string>(),destinations=new Set<string>();
  for(const original of envelope.records){
    const key=dictionary(original)?original.key:undefined;
    // Production selected envelopes carry string keys; invalid metadata gets
    // only a non-sensitive generic key digest, never exception payloads.
    const digest=await sha256(utf8(key===undefined?'None':String(key)));
    try {
      need(dictionary(original)&&Object.keys(original).every(k=>['key','value','storage','group'].includes(k))&&text(key)&&text(original.value));
      need(!seen.has(key),'duplicate_key');seen.add(key);const {owner,base}=baseKey(key);
      let group=classifyKey(key,new Set(authority.windows??[]));
      if(base.startsWith('otto_vault_view:')&&owner===null)group='vault_drafts';
      if(owner!==null&&(base.startsWith('otto_session_view:')||base.startsWith('otto_session_split_frac:'))&&(authority.windows??[]).includes(owner))group='conversation_drafts';
      need(group!=='excluded','excluded_key');need(!['window_conflict','unknown_conflict'].includes(group),group);need((Object.hasOwn(original,'group')?original.group:group)===group,'group_mismatch');
      const expected=base.startsWith('otto_commit_composer:')?'sessionStorage':'localStorage';need(original.storage===expected,'storage_conflict');let target=key;
      if(base.startsWith('otto_folder_shortcuts:')){const prefix='otto_folder_shortcuts:'+(authority.source_api_origin??'')+':';need(base.startsWith(prefix),'origin_conflict');const user=base.slice(prefix.length);validator.ref('users',user);target='otto_folder_shortcuts:'+(authority.target_api_origin??'')+':'+user;need(owner===null,'window_conflict');}
      validator.validate(base,original.value);need(!destinations.has(target),'destination_conflict');destinations.add(target);
      const item=clone(original);item.group=group;item.key=target;result.records.push(item);
    } catch(error) {
      const reason=error instanceof Conflict?error.message:'schema_conflict';result.conflicts.push({key_sha256:digest,reason});result.held.push({record:clone(original),reason});
    }
  }
  const pair=new Set<string>(result.records.map(r=>r.key).filter(k=>k==='otto_client_id'||k==='otto_session_isolation'));
  if(pair.size===1&&pair.has('otto_session_isolation')){for(const record of [...result.records])if(pair.has(record.key)){result.records.splice(result.records.indexOf(record),1);result.held.push({record,reason:'incomplete_device_identity_pair'});result.conflicts.push({key_sha256:await sha256(utf8(record.key)),reason:'incomplete_device_identity_pair'});}}
  return result;
}

export function assertCompletePlan(plan:ContinuityPlan):void {
  if(!dictionary(plan)||!Array.isArray(plan.records)||!Array.isArray(plan.held)||!Array.isArray(plan.conflicts)||plan.held.length!==0||plan.conflicts.length!==0)throw new Error('typed_plan_incomplete');
}

export async function redactedPlanSummary(plan:ContinuityPlan):Promise<RedactedPlanSummary> {
  return {ready:plan.records.length,held:plan.held.length,conflicts:plan.conflicts.length,plan_sha256:await sha256(utf8(canonical(plan)))};
}

/** Go-shared wire digest. Original record order, exact UTF8 lengths/bytes;
 * no JSON encoding, property sorting or field coercion participates. */
export async function digestRecords(records:readonly Pick<ScalarRecord,'storage'|'key'|'value'>[]):Promise<string> {
  const chunks:Uint8Array[]=[utf8('otto-continuity-records-v1\0')];
  for(const record of records)for(const field of ['storage','key','value'] as const){const bytes=utf8(record[field]);chunks.push(utf8(String(bytes.length)+':'),bytes);}
  const bytes=new Uint8Array(chunks.reduce((n,c)=>n+c.length,0));let at=0;for(const chunk of chunks){bytes.set(chunk,at);at+=chunk.length;}
  return sha256(bytes);
}

// Version 1 is the unchanged scalar digest. Version 2 adds one exact IDB
// snapshot digest from the same capture; fixed 64-hex fields are unambiguous.
export async function digestContinuityPlan(records:readonly Pick<ScalarRecord,'storage'|'key'|'value'>[],generation:string,indexedDBDigest?:string):Promise<string> {
  const scalar=await digestRecords(records);
  if(indexedDBDigest===undefined)return scalar;
  need(full('[0-9a-f]{64}',generation)&&full('[0-9a-f]{64}',indexedDBDigest),'indexed_db_digest_conflict');
  return sha256(utf8('otto-continuity-plan-v2\0'+scalar+indexedDBDigest+generation));
}
