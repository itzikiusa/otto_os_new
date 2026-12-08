
const __logs = [];
const __tests = [];
const __vars = __ctx.vars;
const __str = (x) => (typeof x === 'string' ? x : JSON.stringify(x));
const console = {
  log: (...a) => __logs.push(a.map(__str).join(' ')),
  error: (...a) => __logs.push('ERROR: ' + a.map(String).join(' ')),
  warn: (...a) => __logs.push('WARN: ' + a.map(String).join(' ')),
  info: (...a) => __logs.push(a.map(String).join(' ')),
};
const __v = {
  get: (k) => __vars[k],
  set: (k, v) => { __vars[k] = typeof v === 'string' ? v : JSON.stringify(v); },
  unset: (k) => { delete __vars[k]; },
  has: (k) => k in __vars,
  toObject: () => Object.assign({}, __vars),
};
function __expect(actual) {
  const assert = (cond, msg) => { if (!cond) throw new Error(msg); };
  const eq = (e) => assert(JSON.stringify(actual) === JSON.stringify(e),
    'expected ' + JSON.stringify(actual) + ' to equal ' + JSON.stringify(e));
  return {
    toBe: (e) => assert(actual === e, 'expected ' + JSON.stringify(actual) + ' to be ' + JSON.stringify(e)),
    toEqual: eq,
    eql: eq,
    toContain: (e) => assert(
      (typeof actual === 'string' && actual.includes(String(e))) || (Array.isArray(actual) && actual.includes(e)),
      'expected ' + JSON.stringify(actual) + ' to contain ' + JSON.stringify(e)),
    toBeTruthy: () => assert(!!actual, 'expected ' + JSON.stringify(actual) + ' to be truthy'),
    toBeFalsy: () => assert(!actual, 'expected ' + JSON.stringify(actual) + ' to be falsy'),
    above: (n) => assert(Number(actual) > n, 'expected ' + actual + ' to be above ' + n),
    below: (n) => assert(Number(actual) < n, 'expected ' + actual + ' to be below ' + n),
  };
}
