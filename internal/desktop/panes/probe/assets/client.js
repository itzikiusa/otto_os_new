window.addEventListener('DOMContentLoaded', async()=>{
 const f=window.paneFixture={ready:false,phase:0,checks:[],sentinel:'original-pane-document',stateEvents:[],messages:[]};
 const check=(name,ok)=>f.checks.push({name,ok:!!ok});
 const wait=async(fn)=>{for(let i=0;i<1000;i++){if(fn())return;await new Promise(r=>setTimeout(r,10))}throw Error('pane fixture condition timed out')};
 try{
  await wait(()=>window.__OTTO_NATIVE__);const channel=window.__OTTO_NATIVE__;await channel.ready();const context=await channel.context();
  const invoke=(name,args)=>channel.invoke(name,args);
  channel.listen('otto://pane-state',state=>f.stateEvents.push(state));
  if(context.owner){
   check('child-native-owned-context',context.label==='otto-pane-main'&&context.owner==='main');
   check('source-pane-initialization-metadata',window.__OTTO_NATIVE_PANE__.host==='main'&&window.__OTTO_WIN__==='main');
   check('local-assets-credential-origin',location.origin==='wails://wails'&&location.search==='?embed=1');
   channel.listen('otto://pane-to-guest',async message=>{f.messages.push(message);await invoke('pane_to_host',{message:{ns:'otto-side',type:'route',route:'home'}})});
   await invoke('pane_to_host',{message:{ns:'otto-side',type:'ready',route:'home'}});f.ready=true;return;
  }
  check('host-initial-pane-state-null',await invoke('pane_state')===null);
  channel.listen('otto://pane-to-host',message=>f.messages.push(message));
  const bounds={x:300,y:90,width:500,height:430};const state=await invoke('pane_open',{route:'home',bounds});
  check('open-real-attached-pane',state.host==='main'&&state.child==='otto-pane-main'&&state.mode==='attached'&&state.visible);
  await wait(()=>f.messages.some(m=>m.type==='ready'));
  await invoke('pane_to_guest',{message:{ns:'otto-side',type:'navigate',route:'home'}});
  await wait(()=>f.messages.some(m=>m.type==='route'));check('host-guest-native-relay-roundtrip',true);
  await invoke('pane_layout',{bounds,visible:false});check('source-hidden-attached-state',!(await invoke('pane_state')).visible);
  await invoke('pane_layout',{bounds,visible:true});f.phase=1;await wait(()=>f.nativeAdvance===1);
  let detached=await invoke('pane_detach',{pane:'side'});check('detach-side-state',detached.mode==='side'&&detached.visible);f.phase=2;await wait(()=>f.nativeAdvance===2);
  await invoke('pane_focus',{pane:'side'});
  const monitors=await invoke('pane_monitors');check('real-pane-monitor-enumeration',monitors.length>=1&&monitors.some(m=>m.current));
  let top=await invoke('pane_window_action',{action:'toggle-top'});check('native-pane-always-on-top',top.alwaysOnTop);f.phase=7;await wait(()=>f.nativeAdvance===7);
  await invoke('pane_window_action',{action:'toggle-top'});
  await invoke('pane_window_action',{action:'maximize'});f.phase=8;await wait(()=>f.nativeAdvance===8);
  await invoke('pane_window_action',{action:'maximize'});
  await invoke('pane_window_action',{action:'toggle-fullscreen'});f.phase=9;await wait(()=>f.nativeAdvance===9);
  await invoke('pane_window_action',{action:'toggle-fullscreen'});f.phase=10;await wait(()=>f.nativeAdvance===10);
  await invoke('pane_window_action',{action:'move-display',monitor:monitors.find(m=>m.current).id});
  check('pane-return-side-state',(await invoke('pane_return')).mode==='attached');f.phase=3;await wait(()=>f.nativeAdvance===3);
  check('detach-primary-state',(await invoke('pane_detach',{pane:'primary'})).mode==='primary');
  await invoke('pane_focus',{pane:'primary'});f.phase=4;await wait(()=>f.nativeAdvance===4);
  check('pane-return-primary-state',(await invoke('pane_return')).mode==='attached');f.phase=5;await wait(()=>f.nativeAdvance===5);
  await invoke('pane_close');await wait(()=>f.stateEvents.some(s=>s===null));check('host-null-state-after-pane-close',await invoke('pane_state')===null);
  f.phase=6;await wait(()=>f.nativeAdvance===6);
  await invoke('pane_open',{route:'home',bounds});f.phase=13;await wait(()=>f.nativeAdvance===13);
  await invoke('pane_detach',{pane:'side'});f.phase=14;f.ready=true;
 }catch(error){f.error=String(error);f.phase=99;f.ready=true}
});
