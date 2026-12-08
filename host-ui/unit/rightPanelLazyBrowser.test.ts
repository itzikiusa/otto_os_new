import { describe, it } from 'node:test';
import assert from 'node:assert/strict';
import { announceModule, lazyModule } from '../src/lib/lazyModule.ts';

describe('desktop-433: RightPanel peek-only browser badge handle', () => {
  it('stays 0 while cold, never invokes loader, and reads announced store tabs reactively', () => {
    const key = 'desktop-433-peek-only-browser';
    let loadCalls = 0;
    const handle = lazyModule<{ readonly tabs: readonly string[] }>(async () => {
      loadCalls += 1;
      throw new Error('must not load');
    }, key);

    assert.equal(handle.peek(), null);
    assert.equal(loadCalls, 0);

    const tabs: string[] = ['tab-1'];
    const fakeStore = { get tabs() { return tabs; } };
    announceModule(key, fakeStore);

    const observed = handle.peek();
    assert.equal(observed, fakeStore);
    assert.equal(observed?.tabs.length, 1);
    assert.equal(loadCalls, 0);

    tabs.push('tab-2', 'tab-3');
    assert.equal(observed?.tabs.length, 3);
  });
});
