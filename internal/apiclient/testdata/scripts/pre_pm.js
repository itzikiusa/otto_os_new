
const __req = __ctx.req;
const __headers = {
  add: (h) => __req.headers.push({ key: h.key, value: h.value, enabled: true }),
  upsert: (h) => {
    const i = __req.headers.findIndex((x) => x.key.toLowerCase() === h.key.toLowerCase());
    if (i >= 0) __req.headers[i] = Object.assign({}, __req.headers[i], { value: h.value });
    else __req.headers.push({ key: h.key, value: h.value, enabled: true });
  },
  remove: (k) => { __req.headers = __req.headers.filter((x) => x.key.toLowerCase() !== k.toLowerCase()); },
  get: (k) => { const f = __req.headers.find((x) => x.key.toLowerCase() === k.toLowerCase()); return f ? f.value : undefined; },
};
const pm = {
  environment: __v, variables: __v, globals: __v, expect: __expect,
  request: {
    get method() { return __req.method; }, set method(m) { __req.method = m; },
    get url() { return __req.url; }, set url(u) { __req.url = u; },
    get body() { return __req.body; }, set body(b) { __req.body = b; },
    headers: __headers,
    addHeader: __headers.add,
  },
};
