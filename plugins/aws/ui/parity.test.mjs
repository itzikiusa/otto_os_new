import assert from 'node:assert/strict';
import { test } from 'node:test';
import { athenaIsRead } from './src/modules/aws/athena-sql.ts';
import { buildAthenaCompletions } from './src/modules/aws/athenaResults.ts';

test('Athena asks for confirmation on unknown or write statements, even under EXPLAIN', () => {
  assert.equal(athenaIsRead('-- report\nEXPLAIN (FORMAT JSON) SELECT 1'), true);
  assert.equal(athenaIsRead('EXPLAIN ANALYZE INSERT INTO history SELECT 1'), false);
  assert.equal(athenaIsRead('/* no statement */'), false);
});

test('Athena completions qualify tables from a different database', () => {
  const result = buildAthenaCompletions({
    databases: ['analytics', 'reports'],
    tables: { analytics: [{ name: 'events', columns: [] }], reports: [{ name: 'daily', columns: [] }] },
  }, 'reports');
  assert.equal(result.find(({ label }) => label === 'events').apply, 'analytics.events');
  assert.equal(result.find(({ label }) => label === 'daily').apply, undefined);
});
