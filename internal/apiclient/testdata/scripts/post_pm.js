
const __resp = __ctx.resp;
const pm = {
  environment: __v, variables: __v, globals: __v, expect: __expect,
  response: {
    code: __resp.code,
    status: __resp.status,
    responseTime: __resp.response_time,
    headers: __resp.headers,
    text: () => __resp.body_text,
    json: () => JSON.parse(__resp.body_text),
  },
  test: (name, fn) => {
    try { fn(); __tests.push({ name: name, passed: true }); }
    catch (e) { __tests.push({ name: name, passed: false, error: e instanceof Error ? e.message : String(e) }); }
  },
};
