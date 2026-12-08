(() => {
  if (window.__OTTO_NATIVE__ && !window.__OTTO_NATIVE__._isClosed()) return;
  let closed = false;
  let documentToken = null;
  let nativeContext = null;
  let nextID = 0;
  let resolveReady, rejectReady;
  const readyPromise = new Promise((resolve,reject) => { resolveReady = resolve; rejectReady = reject; });
  const readyTimer = setTimeout(() => rejectReady(new Error('Native bridge was not authorized')), 10000);
  const pending = new Map();
  const listeners = new Map();
  const send = message => window.webkit.messageHandlers.otto.postMessage(message);
  const api = Object.freeze({
    ready: () => readyPromise,
    context: async () => { await readyPromise; return nativeContext; },
    invoke: async (command, args = {}) => {
      await readyPromise;
      if (closed) throw new Error('Native bridge was closed');
      const id = String(++nextID);
      return new Promise((resolve, reject) => {
        // Framework bindings are explicitly owned until real completion, cancellation, or document close.
        const timer = command === 'framework_runtime_call' ? null : setTimeout(() => { pending.delete(id); reject(new Error('Native command timed out')); }, 30000);
        pending.set(id, { resolve, reject, timer });
        try { send({kind:'request', token:documentToken, id, command, args}); }
        catch (error) { clearTimeout(timer); pending.delete(id); reject(error); }
      });
    },
    listen: (name, callback) => {
      if (!listeners.has(name)) listeners.set(name, new Set());
      listeners.get(name).add(callback);
      return () => { const set = listeners.get(name); if (set) { set.delete(callback); if (!set.size) listeners.delete(name); } };
    },
    _isClosed: () => closed,
    _ready: (token, context) => {
      if (closed || documentToken !== null) return;
      if (!context || typeof context.label !== 'string' || !(context.owner === null || typeof context.owner === 'string')) { clearTimeout(readyTimer); rejectReady(new Error('Native context is unavailable')); return; }
      nativeContext = Object.freeze({label:context.label, owner:context.owner, ...(typeof context.apiOrigin === "string" ? {apiOrigin:context.apiOrigin} : {})});
      clearTimeout(readyTimer); documentToken = token; resolveReady();
    },
    _denied: reason => { clearTimeout(readyTimer); rejectReady(new Error(reason)); },
    _closed: () => {
      if (closed) return;
      closed = true; clearTimeout(readyTimer); rejectReady(new Error('Native bridge was closed'));
      for (const request of pending.values()) { clearTimeout(request.timer); request.reject(new Error('Native bridge was closed')); }
      pending.clear(); listeners.clear();
    },
    _response: (token, response) => {
      if (token !== documentToken) return;
      const request = pending.get(response.id);
      if (!request) return;
      clearTimeout(request.timer); pending.delete(response.id);
      if (Object.prototype.hasOwnProperty.call(response,'error')) request.reject(response.error);
      else request.resolve(response.result);
    },
    _event: (token, name, payload) => {
      if (token !== documentToken) return;
      for (const callback of [...(listeners.get(name) || [])]) { try { callback(payload); } catch(error) { console.error(error); } }
    }
  });
  Object.defineProperty(window, '__OTTO_NATIVE__', {value:api, configurable:true, writable:false});
  window.addEventListener('pagehide', () => {
    api._closed();
  }, {once:true});
  send({kind:'bootstrap'});
})();
