import type { FirstPartyUiManifest, InstalledUiStylePlan } from './api/types/first-party-plugins.ts';

const cssPath = /^[A-Za-z0-9_-][A-Za-z0-9._-]*(?:\/[A-Za-z0-9_-][A-Za-z0-9._-]*)*\.css$/;

/** Return undefined for an absent plan or null for an invalid declaration. */
export function checkedStylePlan(manifest: FirstPartyUiManifest): InstalledUiStylePlan | undefined | null {
  const plan = manifest.stylePlan;
  if (plan === undefined) return;
  if (!plan || typeof plan !== 'object' || !Array.isArray(plan.levels) || !plan.levels.length
    || !plan.entries || typeof plan.entries !== 'object' || Array.isArray(plan.entries)
    || new Set(plan.levels).size !== plan.levels.length || !manifest.styles.length) return null;
  const modules = new Set([...Object.values(manifest.routes), ...Object.values(manifest.embeds)].map(({ file }) => file));
  if (plan.levels.some((path) => typeof path !== 'string' || !cssPath.test(path)
    || !Object.hasOwn(manifest.assets, path) || manifest.styles.includes(path))) return null;
  if (Object.entries(plan.entries).some(([file, level]) => !modules.has(file)
    || !Number.isInteger(level) || level < 0 || level > plan.levels.length)) return null;
  return plan;
}

export function stylesForEntry(manifest: FirstPartyUiManifest, file: string, plan: InstalledUiStylePlan) {
  const level = Object.hasOwn(plan.entries, file) ? plan.entries[file] : plan.levels.length + 1;
  const files = level === 0 ? [] : level <= plan.levels.length ? [plan.levels[level - 1]] : manifest.styles;
  return { level, files };
}
