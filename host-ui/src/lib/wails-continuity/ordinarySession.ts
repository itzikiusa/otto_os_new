import {planContinuity,type ContinuityAuthority,type ContinuityEnvelope,type ContinuityPlan,type ScalarRecord} from './typedPlan.ts';

type ObjectValue=Record<string,unknown>;
const object=(v:unknown):v is ObjectValue=>v!==null&&typeof v==='object'&&!Array.isArray(v);
const digest=/^[a-f0-9]{64}$/;
async function sha(value:string):Promise<string>{
 const bytes=await crypto.subtle.digest('SHA-256',new TextEncoder().encode(value));
 return Array.from(new Uint8Array(bytes),v=>v.toString(16).padStart(2,'0')).join('');
}

// The generic planner's authentication exclusion stays unchanged. Only private
// metadata returned by the actual Go Begin after read-only full-copy validation
// can select the one global sign-in record. This is not an HTTP credential or
// a replacement for the unchanged normal /auth/me authentication.
export async function planSelectedOrdinarySession(envelope:ContinuityEnvelope,authority:ContinuityAuthority,begun:ObjectValue):Promise<ContinuityPlan>{
 if(begun.ordinary_session===undefined)return planContinuity(envelope,authority);
 const proof=begun.ordinary_session;
 const selected=(authority as unknown as ObjectValue).ordinary_session;
 if(!object(proof)||!object(selected)||!Array.isArray(envelope.records)||proof.version!==1||selected.version!==1||proof.generation!==envelope.generation||proof.generation!==begun.generation||proof.envelope_sha256!==begun.envelope_sha256||proof.lease!==begun.lease||proof.target_store_id!==begun.target_store_id||typeof proof.user_id!=='string'||proof.user_id===''||proof.user_id!==selected.user_id||typeof proof.source_origin!=='string'||proof.source_origin!==selected.source_origin||!['tauri://localhost','https://tauri.localhost','https://tauri.localhost:8443'].includes(proof.source_origin)||proof.target_api_origin!==authority.target_api_origin||!authority.ids?.users?.includes(proof.user_id)||!Number.isSafeInteger(proof.record_index)||typeof proof.token_sha256!=='string'||!digest.test(proof.token_sha256))throw new Error('ordinary_session_binding_conflict');
 const index=proof.record_index as number;
 if(index<0||index>=envelope.records.length)throw new Error('ordinary_session_record_conflict');
 const record=envelope.records[index];
 if(!object(record)||Object.keys(record).some(k=>!['key','storage','value','group'].includes(k))||record.key!=='otto_token'||record.storage!=='localStorage'||typeof record.value!=='string'||record.value===''||record.value.length>256||(record.group!==undefined&&record.group!=='ordinary_session')||envelope.records.filter(r=>object(r)&&r.key==='otto_token').length!==1||await sha(record.value)!==proof.token_sha256)throw new Error('ordinary_session_record_conflict');
 const without=envelope.records.filter((_,i)=>i!==index);
 const plan=await planContinuity({...envelope,records:without},authority);
 // Do not conceal another excluded/admin/delegated key or incomplete plan.
 // Generic conflicts are retained and the caller's original assertion blocks.
 if(plan.conflicts.length!==0||plan.held.length!==0)return plan;
 if(plan.records.length!==envelope.records.length-1)throw new Error('ordinary_session_record_order_conflict');
 // Restore ORIGINAL scalar index. Both the Go record digest and the v2 IDB
 // composition bind that exact order; never append a newly admitted token.
 plan.records.splice(index,0,{...record,group:'ordinary_session'} as ScalarRecord);
 return plan;
}
