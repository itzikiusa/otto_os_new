// The start composer's pure half (RuntimeStartComposer.svelte): what one
// launch carries to its host (Threads' new-thread stage, an embed's draft
// state), which agents it offers, which it starts on, and the plain words for
// an access mode. Import-free (types only), unit-tested in
// unit/threadsStartComposer.test.ts.
import type { Snippet } from 'svelte';
import type { RuntimeAccessMode } from '../../lib/api/types';
import type { EffortLevel, InteractionMode } from '../../lib/providerModels';
import type { ComposerFile } from '../../lib/stores/runtimeDrafts.svelte';
import type { ComposerSlashCommand } from '../../lib/slashActions';

export interface StartComposerProps {
  /** The folder the thread works in ('' = none yet): `@` completion and the file picker. */
  cwd: string;
  /** The folder a full-access confirm names when `cwd` is empty. */
  pickerStart?: string;
  /** The unsent text survives a reload under this key. */
  draftKey: string;
  /** A narrow column (an embed): denser, chips shrink to icons. */
  compact?: boolean;
  /** The Threads stage: the access chip hides for a calm default (a page
   *  that starts its own kind of agent, e.g. a PR dock, always shows it). */
  hideCalmAccess?: boolean;
  /** Only agents that run a structured thread and are installed (embeds). */
  runtimeOnly?: boolean;
  /** Ask several agents at once (Threads). */
  allowCouncil?: boolean;
  /** The agent it starts on (else the person's default). */
  defaultProvider?: string;
  /** Remember the last agent · model · effort under this scope (Threads:
   *  per workspace; an embed: per host kind). Access is never remembered. */
  rememberScope?: string;
  /** Enables subscription accounts on the manual Threads stage only. */
  accountWorkspaceId?: string;
  /** The access chip's mode (Threads: the person's pick, else the saved
   *  default); null hides the chip. Shown for a structured agent only. */
  accessMode?: RuntimeAccessMode | null;
  onaccess?: (mode: RuntimeAccessMode) => void;
  placeholder?: string;
  inputLabel?: string;
  /** The host's error under the box (a folder that can't be used…). */
  error?: string;
  onlaunch: (req: StartLaunch) => Promise<boolean>;
  /** Escape in an empty box; true = the host handled it. */
  onescape?: () => boolean;
  below?: Snippet<[StartMeta]>;
  /** Text to open with, replacing the box ("Continue with this answer"); `onprefilled` takes it. */
  prefill?: string | null;
  onprefilled?: () => void;
  /** Notify the host when the prompt text changes (e.g. worktree branch preview). */
  onpromptchange?: (text: string) => void;
  /** Optional resolved workspace/folder/worktree target badge shown inside the composer. */
  targetLabel?: string;
  targetTitle?: string;
  ontargetclick?: (anchor: HTMLElement) => void;
  /** Flow preset shortcuts: first in the `/` popup (shadowing same-name built-ins), sent as typed. */
  flowSlash?: readonly ComposerSlashCommand[];
  /** A flow preset is picked: send launches it — a text prompt only, the
   *  preset picks every role's agent, and Ask several doesn't apply. */
  flowActive?: boolean;
}

/** True when the text starts with a flow preset's shortcut (`/review the auth module`). */
export function isFlowCommand(text: string, flowSlash: readonly ComposerSlashCommand[]): boolean {
  const head = text.split(/\s/)[0].toLowerCase();
  return flowSlash.some((c) => `/${c.name}` === head);
}

/** The `/` popup's items for a typed prefix: flow shortcuts first, a built-in of the same name dropped. */
export function stageSlashItems(prefix: string, flowSlash: readonly ComposerSlashCommand[], builtins: readonly ComposerSlashCommand[]): ComposerSlashCommand[] {
  const names = new Set(flowSlash.map((f) => f.name));
  return [...flowSlash, ...builtins.filter((c) => !names.has(c.name))].filter((c) => c.name.toLowerCase().includes(prefix));
}

/** One "start" from the composer. The host does the starting. */
export interface StartLaunch {
  provider: string;
  /** The selected subscription profile for this manual start. */
  accountId?: string;
  /** The provider runs a structured runtime thread (else a terminal session). */
  runtime: boolean;
  /** Ask several agents (Threads only). */
  council: boolean;
  /** ⌘↵: a council's seats start in the background instead of opening in panes. */
  background: boolean;
  model: string | null;
  /** Null when the provider takes no effort. */
  effort: EffortLevel | null;
  interactionMode: InteractionMode;
  /** The opening turn in the agent's plan mode. */
  plan: boolean;
  /** False: ⌘↵ with an empty box — an empty thread. */
  withPrompt: boolean;
  /** The first message: the text plus its `@` context ('' without a prompt). */
  message: string;
  /** What a placeholder title is made from. */
  titleSeed: string;
  attachments: ComposerFile[];
  /** The access chip's mode (null where the composer shows none). */
  accessMode: RuntimeAccessMode | null;
  /** The message came from the host (a suggestion, a menu ask): it is whole,
   *  context included — a host transform of typed text must not run on it. */
  raw: boolean;
}

/** What the composer's `below` snippet gets (Threads' meta row). */
export interface StartMeta {
  modeSupported: boolean;
  /** The access chip is on the composer (a structured agent, not a council). */
  accessShown: boolean;
  planSupported: boolean;
  interactionMode: InteractionMode;
  setMode: (m: InteractionMode) => void;
  openModeMenu: (anchor?: HTMLElement) => void;
}

/** The agents the composer offers: every harness in Threads; only those that
 *  run a structured thread AND are installed in an embed (an embed never
 *  falls back to one that can't start). */
export function startHarnesses(
  ordered: readonly string[],
  runtimeOnly: boolean,
  isRuntime: (p: string) => boolean,
  ready: (p: string) => boolean,
): string[] {
  return runtimeOnly ? ordered.filter((p) => isRuntime(p) && ready(p)) : [...ordered];
}

/** The agent a fresh composer starts on: the preferred one when offered and
 *  ready, else the first ready, else the first offered ('' when none). */
export function initialProvider(harnesses: readonly string[], preferred: string, ready: (p: string) => boolean): string {
  if (harnesses.includes(preferred) && ready(preferred)) return preferred;
  return harnesses.find(ready) ?? harnesses[0] ?? '';
}

/** The same words the access chip uses (RuntimeAccessChip.svelte), as a
 *  sentence for a footer: what the agent may do without asking. */
export const ACCESS_HINT: Readonly<Record<RuntimeAccessMode, string>> = {
  'approval-required': 'Supervised: it asks before running commands or changing files.',
  'auto-accept-edits': 'Auto-accept edits: it changes files without asking, and asks before other actions.',
  'full-access': 'Full access: it runs commands and changes files without asking.',
};

/** How permissive a mode is (a pick above the host's default may be confirmed). */
export const ACCESS_RANK: Readonly<Record<RuntimeAccessMode, number>> = {
  'approval-required': 0,
  'auto-accept-edits': 1,
  'full-access': 2,
};
