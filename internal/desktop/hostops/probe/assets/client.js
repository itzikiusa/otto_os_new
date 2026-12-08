window.addEventListener('DOMContentLoaded', async () => {
  window.hostopsFixture = {ready:false, replacement:location.search.includes("replacement=1"), requests:0, decisions:0, allow:false, holdDecision:false, releaseDecision:null};
  try {
    for(let i=0;!window.__OTTO_NATIVE__ && i<200;i++) await new Promise(resolve=>setTimeout(resolve,10));
    const channel=window.__OTTO_NATIVE__;
    await channel.ready();
    channel.listen('otto://window-close-requested', async value => {
      window.hostopsFixture.requests++;
      try {
        // The native fixture deliberately holds acceptance to observe AppKit
        // while the async handler is still pending, independent of timing.
        if (window.hostopsFixture.holdDecision) await new Promise(resolve => { window.hostopsFixture.releaseDecision=resolve; });
        await channel.invoke('window_close_decide',{requestId:value.requestId,allow:window.hostopsFixture.allow});
        window.hostopsFixture.decisions++;
      } catch(error) { window.hostopsFixture.error=String(error); }
    });
    try { await channel.invoke('pane_state'); } catch { /* records actual native caller, always unavailable */ }
    window.hostopsFixture.ready=true;
  } catch(error) { window.hostopsFixture.error=String(error); }
});
