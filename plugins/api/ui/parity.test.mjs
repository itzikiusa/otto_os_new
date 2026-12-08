import assert from 'node:assert/strict';
import { test } from 'node:test';
import { composeDisplayUrl, syncUrlToParams } from './src/modules/api/urlParams.ts';
import { looksBinary } from './src/modules/api/responseKind.ts';

test('API request URLs retain variables, repeated query keys, and the disabled rows', () => {
  const disabled = { key: 'disabled', value: 'keep', enabled: false };
  const url = '{{origin}}/search?q={{term}}&q=blue%20box#results';
  const { baseUrl, query } = syncUrlToParams(url, [disabled]);
  assert.equal(baseUrl, '{{origin}}/search#results');
  assert.deepEqual(query, [
    disabled, { key: 'q', value: '{{term}}', enabled: true }, { key: 'q', value: 'blue box', enabled: true },
  ]);
  assert.equal(composeDisplayUrl(baseUrl, query), url);
});

test('the response inspector keeps text previews and distinguishes binary bodies', () => {
  assert.equal(looksBinary('application/json', '{"body":"�"}'), false);
  assert.equal(looksBinary('application/zip', 'PK\u0003\u0004'), true);
});
