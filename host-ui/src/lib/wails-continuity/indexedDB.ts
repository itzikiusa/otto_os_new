// Only the two actual first-party schemas are transported. The browser engine
// decodes structured clone; no SQLite/structured-clone bytes are parsed here.
export interface EditorRow16 {key16:number[];text16:number[];scrollTop:number;at:number}
export interface ClipRow16 {text16:number[];source16:number[];at:number;pinned:boolean}
export interface IndexedDBHistoriesV1 {
 version:1;
 editor:null|{version:number;rows:EditorRow16[]};
 clip:null|{version:1;entries:null|ClipRow16[]};
}
interface Row {key:string;value:unknown}
const EDITOR='otto-editor-history',CLIP='otto-clip-history';
function fail():never{throw new Error('indexeddb_continuity_invalid');}
const object=(v:unknown):v is Record<string,unknown>=>v!==null&&typeof v==='object'&&!Array.isArray(v);
function fields(v:unknown,keys:string[]):asserts v is Record<string,unknown>{if(!object(v)||Object.keys(v).length!==keys.length||keys.some(k=>!Object.hasOwn(v,k)))fail();}
function dense(v:unknown):unknown[]{if(!Array.isArray(v))fail();for(let i=0;i<v.length;i++)if(!Object.hasOwn(v,i))fail();return v;}
function finite(v:unknown):number{if(typeof v!=='number'||!Number.isFinite(v))fail();return v;}
function version(v:unknown):number{if(typeof v!=='number'||!Number.isSafeInteger(v)||v<1)fail();return v;}
function units(s:string):number[]{return Array.from({length:s.length},(_,i)=>s.charCodeAt(i));}
function string16(v:unknown):string{
 if(!Array.isArray(v))fail();for(let i=0;i<v.length;i++){const x=v[i];if(!Object.hasOwn(v,i)||typeof x!=='number'||!Number.isInteger(x)||x<0||x>65535)fail();}
 let out='';for(let i=0;i<v.length;i+=8192)out+=String.fromCharCode(...v.slice(i,i+8192)as number[]);return out;
}
function editorValue(v:unknown):{text:string;scrollTop:number;at:number}{
 fields(v,['text','scrollTop','at']);if(typeof v.text!=='string')fail();let json:unknown;
 try{json=JSON.parse(v.text);}catch{fail();}if(!object(json)||typeof json.doc!=='string')fail();
 return{text:v.text,scrollTop:finite(v.scrollTop),at:finite(v.at)};
}
function clipValue(v:unknown):{text:string;source:string;at:number;pinned:boolean}{
 fields(v,['text','source','at','pinned']);if(typeof v.text!=='string'||typeof v.source!=='string'||typeof v.pinned!=='boolean')fail();
 return{text:v.text,source:v.source,at:finite(v.at),pinned:v.pinned};
}
/** Returns a new normalized wire object. UTF16 arrays preserve unpaired
 * surrogates through native JSON; text is parsed ONLY because its source writer
 * explicitly JSON.stringify()s CodeMirror state before storing this field. */
export function validateIndexedDBHistories(raw:unknown):IndexedDBHistoriesV1{
 fields(raw,['version','editor','clip']);if(raw.version!==1)fail();
 const result:IndexedDBHistoriesV1={version:1,editor:null,clip:null};
 if(raw.editor!==null){fields(raw.editor,['version','rows']);const v=version(raw.editor.version);dense(raw.editor.rows);const seen=new Set<string>();
  const rows=dense(raw.editor.rows).map((r:unknown)=>{fields(r,['key16','text16','scrollTop','at']);const key=string16(r.key16);if(seen.has(key))fail();seen.add(key);
   const value=editorValue({text:string16(r.text16),scrollTop:r.scrollTop,at:r.at});return{key16:units(key),text16:units(value.text),scrollTop:value.scrollTop,at:value.at};});
  rows.sort((a,b)=>{const x=string16(a.key16),y=string16(b.key16);return x<y?-1:x>y?1:0;});result.editor={version:v,rows};
 }
 if(raw.clip!==null){fields(raw.clip,['version','entries']);if(raw.clip.version!==1||raw.clip.entries!==null&&!Array.isArray(raw.clip.entries))fail();
  const entries=raw.clip.entries===null?null:dense(raw.clip.entries).map(r=>{fields(r,['text16','source16','at','pinned']);const v=clipValue({text:string16(r.text16),source:string16(r.source16),at:r.at,pinned:r.pinned});return{text16:units(v.text),source16:units(v.source),at:v.at,pinned:v.pinned};});result.clip={version:1,entries};
 }return result;
}
/** Native counterpart hashes UTF8 of exactly this canonical ASCII JSON (all
 * transported strings are numeric UTF16 arrays), with the versioned prefix. */
export async function digestIndexedDBHistories(raw:unknown):Promise<string>{
 const bytes=new TextEncoder().encode('otto-continuity-indexeddb-v1\0'+JSON.stringify(validateIndexedDBHistories(raw)));
 return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',bytes)),x=>x.toString(16).padStart(2,'0')).join('');
}
async function inventory(factory:IDBFactory):Promise<Map<string,number>>{
 if(typeof factory?.databases!=='function')throw Error('indexeddb_inventory_unavailable');const out=new Map<string,number>();
 for(const d of await factory.databases())if(d.name===EDITOR||d.name===CLIP){if(out.has(d.name))fail();out.set(d.name,version(d.version));}return out;
}
function open(factory:IDBFactory,name:string,store:string,v:number,create:boolean):Promise<IDBDatabase>{
 return new Promise((resolve,reject)=>{let settled=false;const req=factory.open(name,v);
  const refuse=()=>{if(!settled){settled=true;reject(Error('indexeddb_open_failed'));}};
  req.onblocked=refuse;req.onerror=refuse;
  // Existing versions are never upgraded or repaired by the importer.
  req.onupgradeneeded=(event)=>{if(!create||settled||event.oldVersion!==0){req.transaction?.abort();return;}req.result.createObjectStore(store);};
  req.onsuccess=()=>{const db=req.result;if(settled){db.close();return;}
   try{if(db.version!==v||db.objectStoreNames.length!==1||!db.objectStoreNames.contains(store))fail();const tx=db.transaction(store,'readonly'),os=tx.objectStore(store);if(os.keyPath!==null||os.autoIncrement||os.indexNames.length!==0)fail();}
   catch{db.close();refuse();return;}settled=true;db.onversionchange=()=>db.close();resolve(db);
  };
 });
}
function read(db:IDBDatabase,store:string):Promise<Row[]>{return new Promise((resolve,reject)=>{
 const rows:Row[]=[];const tx=db.transaction(store,'readonly');const req=tx.objectStore(store).openCursor();
 req.onsuccess=()=>{const c=req.result;if(c){if(typeof c.key!=='string'){tx.abort();return;}rows.push({key:c.key,value:c.value});c.continue();}};
 tx.oncomplete=()=>resolve(rows);tx.onerror=tx.onabort=()=>reject(Error('indexeddb_read_failed'));
});}
function encode(editor:null|{version:number;rows:Row[]},clip:null|{rows:Row[]}):IndexedDBHistoriesV1{
 const e=editor===null?null:{version:editor.version,rows:editor.rows.map(r=>{const v=editorValue(r.value);return{key16:units(r.key),text16:units(v.text),scrollTop:v.scrollTop,at:v.at};})};
 let c:IndexedDBHistoriesV1['clip']=null;
 if(clip!==null){if(clip.rows.length>1||clip.rows.length===1&&clip.rows[0].key!=='entries')fail();const value=clip.rows.length?clip.rows[0].value:null;if(clip.rows.length&&!Array.isArray(value))fail();c={version:1,entries:value===null?null:(value as unknown[]).map(r=>{const v=clipValue(r);return{text16:units(v.text),source16:units(v.source),at:v.at,pinned:v.pinned};})};}
 return validateIndexedDBHistories({version:1,editor:e,clip:c});
}
/** Readonly exporter: does not import editor-history/clipHistory modules,
 * hydrate/prune, run live parkers, enable clipboard recording or create absent DBs.
 * The source owner must separately freeze/flush live writers for a coherent cut. */
export async function captureIndexedDBHistories(factory:IDBFactory=globalThis.indexedDB):Promise<IndexedDBHistoriesV1>{
 const names=await inventory(factory);let editor:null|{version:number;rows:Row[]}=null,clip:null|{rows:Row[]}=null;
 for(const[name,store]of [[EDITOR,'docs'],[CLIP,'ring']]){const v=names.get(name);if(v===undefined)continue;if(name===CLIP&&v!==1)fail();const db=await open(factory,name,store,v,false);
  try{const rows=await read(db,store);if(name===EDITOR)editor={version:v,rows};else clip={rows};}finally{db.close();}
 }return encode(editor,clip);
}
function descriptors(p:IndexedDBHistoriesV1):{name:string;store:string;version:number;rows:Row[]}[]{
 const result=[];
 if(p.editor!==null)result.push({name:EDITOR,store:'docs',version:p.editor.version,rows:p.editor.rows.map(r=>({key:string16(r.key16),value:{text:string16(r.text16),scrollTop:r.scrollTop,at:r.at}}))});
 if(p.clip!==null)result.push({name:CLIP,store:'ring',version:1,rows:p.clip.entries===null?[]:[{key:'entries',value:p.clip.entries.map(r=>({text:string16(r.text16),source:string16(r.source16),at:r.at,pinned:r.pinned}))}]});
 return result;
}
function sameValue(name:string,a:unknown,b:unknown):boolean{
 // Validate schema and compare the precise native-safe representation. Property
 // insertion order of structured-clone objects is not part of either schema.
 try{if(name===EDITOR)return JSON.stringify(editorValue(a))===JSON.stringify(editorValue(b));
  if(!Array.isArray(a)||!Array.isArray(b))return false;return JSON.stringify(a.map(clipValue))===JSON.stringify(b.map(clipValue));}catch{return false;}
}
function subset(name:string,actual:Row[],expected:Row[]):void{const map=new Map(expected.map(r=>[r.key,r.value]));for(const r of actual)if(!map.has(r.key)||!sameValue(name,r.value,map.get(r.key)))throw Error('indexeddb_destination_conflict');}
function addMissing(db:IDBDatabase,store:string,name:string,expected:Row[]):Promise<void>{return new Promise((resolve,reject)=>{
 const tx=db.transaction(store,'readwrite'),os=tx.objectStore(store),actual:Row[]=[];const req=os.openCursor();
 req.onsuccess=()=>{const c=req.result;if(c){if(typeof c.key!=='string'){tx.abort();return;}actual.push({key:c.key,value:c.value});c.continue();return;}
  try{subset(name,actual,expected);const keys=new Set(actual.map(r=>r.key));for(const row of expected)if(!keys.has(row.key))os.add(row.value,row.key);}catch{tx.abort();}
 };
 tx.oncomplete=()=>resolve();tx.onerror=tx.onabort=()=>reject(Error('indexeddb_import_transaction_failed'));
});}
/** PRE-APP ONLY, under the host's generation/store lease. Validate both targets
 * before writing either; recheck in each write transaction; add missing exact
 * records only. No overwrites/deletes/rollback across independent DBs. On failure
 * KEEP the profile blocked and retained partial inserts; exact replay can finish.
 * Host must set retainOnFailure before calling and bind digest before DATA_READY. */
export async function importIndexedDBHistories(raw:unknown,assertHeld:()=>Promise<void>,factory:IDBFactory=globalThis.indexedDB):Promise<void>{
 const p=validateIndexedDBHistories(raw),targets=descriptors(p);await assertHeld();const names=await inventory(factory);
 if(p.editor===null&&names.has(EDITOR)||p.clip===null&&names.has(CLIP))throw Error('indexeddb_absent_source_conflict');
 for(const d of targets){await assertHeld();const v=names.get(d.name);if(v===undefined)continue;if(v!==d.version)fail();const db=await open(factory,d.name,d.store,d.version,false);try{subset(d.name,await read(db,d.store),d.rows);}finally{db.close();}}
 for(const d of targets){await assertHeld();const now=await inventory(factory),v=now.get(d.name);if(v!==undefined&&v!==d.version)fail();const db=await open(factory,d.name,d.store,d.version,v===undefined);
  try{await assertHeld();await addMissing(db,d.store,d.name,d.rows);await assertHeld();}finally{db.close();}
 }await verifyIndexedDBHistories(p,assertHeld,factory);
}
/** Exact readback of selected databases. Source absence does not authorize
 * deleting or blessing pre-existing target data; such a target is a conflict. */
export async function verifyIndexedDBHistories(raw:unknown,assertHeld:()=>Promise<void>,factory:IDBFactory=globalThis.indexedDB):Promise<void>{
 const p=validateIndexedDBHistories(raw);await assertHeld();const actual=await captureIndexedDBHistories(factory);await assertHeld();
 if(JSON.stringify(actual)!==JSON.stringify(p))throw Error('indexeddb_exact_readback_failed');
}
