import assert from 'node:assert/strict';
import { test } from 'node:test';
import { buildPlugin } from './build.mjs';

const snapshot = buildPlugin();

test('Skills Lab packages the existing route and its lazy views', async () => {
  const { manifest, files } = await snapshot;
  assert.equal(manifest.plugin, 'skills-lab');
  assert.deepEqual(manifest.routes, {
    'skills-eval': {
      file: 'skills-eval.mjs',
      export: 'default',
      source: 'modules/skills-lab/SkillsLabPage.svelte',
    },
  });
  assert.deepEqual(manifest.embeds, {});
  for (const path of [
    'modules/skills-lab/SkillsBrowser.svelte',
    'modules/skills-lab/SkillReviewPanel.svelte',
    'modules/skills-eval/SkillsEvalPage.svelte',
    'modules/skills-eval/GoldenTasksView.svelte',
    'modules/skills-eval/MatrixView.svelte',
    'modules/skills-eval/EvalDefaultsSheet.svelte',
  ]) {
    assert.ok(manifest.source.inputs[path], `${path} is part of the snapshot`);
  }
  assert.ok(files.has('skills-eval.mjs'));
  assert.ok(manifest.styles.length > 0);
});

test('Skills Lab shares route, auth, workspace and tab state with Otto', async () => {
  const { manifest } = await snapshot;
  for (const path of [
    'router.svelte.ts',
    'stores/auth.svelte.ts',
    'stores/workspace.svelte.ts',
    'stores/skillsLabState.svelte.ts',
    'api/skillLab.ts',
    'api/skillReview.ts',
    'api/skillsEval.ts',
  ]) {
    const id = `@otto/host/lib/${path}`;
    assert.ok(manifest.hostModules.includes(id), `${id} is resolved by Otto`);
    assert.ok(manifest.source.hostInputs[id], `${id} has a source hash`);
  }
});

test('Review and Evaluator remain lazy routes within the page', async () => {
  const { files } = await snapshot;
  const route = files.get('skills-eval.mjs');
  for (const surface of ['SkillReviewPanel', 'SkillsEvalPage']) {
    const chunk = [...files.keys()].find((name) => name.startsWith(`chunks/${surface}-`));
    assert.ok(chunk, `${surface} has its own compiled chunk`);
    assert.ok(route.includes(`import("./${chunk}")`), `${surface} loads only when selected`);
  }
});
