window.adapterBridgeAtFirstScript = typeof window.__OTTO_NATIVE__?.invoke === 'function';
window.addEventListener('DOMContentLoaded', async () => {
  window.adapterFixture = {ready:false, registry:false, unavailable:false, menuCount:0, sentinel:'original-document'};
  try {
    for (let attempts = 0; !window.__OTTO_NATIVE__ && attempts < 100; attempts++) await new Promise(resolve => setTimeout(resolve,10));
    const channel = window.__OTTO_NATIVE__;
    await channel.ready();
    try {
      const context = await channel.context();
      window.adapterFixture.context = context.label === (location.protocol === 'wails:' ? 'main' : 'w2') && context.owner === null && Object.isFrozen(context);
    } catch { window.adapterFixture.context = false; }
    channel.listen('otto://menu', value => { window.adapterFixture.menuCount++; window.adapterFixture.menu = value; });
    const value = await channel.invoke('windows_registry', {caller:'room-1',origin:'https://forged.example',generation:999});
    window.adapterFixture.registry = JSON.stringify(value) === '["main","w2"]';
    try { await channel.invoke('daemon_status'); }
    catch(error) { window.adapterFixture.unavailable = error === 'native command is not implemented or its service is unavailable'; }
    try { await channel.invoke('pane_state'); } catch { /* fixture observes real caller and always rejects */ }
    // A true local subframe sees WebKit's handler object but cannot select its
    // parent's native identity or settle any parent pending request.
    const iframe = document.createElement('iframe');
    iframe.srcdoc = '<script>window.webkit.messageHandlers.otto.postMessage({kind:"request",token:"forged",id:"subframe",command:"windows_registry",args:{}})<\/script>';
    document.body.append(iframe);
    window.adapterFixture.ready = true;
  } catch(error) { window.adapterFixture.error = String(error); }
});
