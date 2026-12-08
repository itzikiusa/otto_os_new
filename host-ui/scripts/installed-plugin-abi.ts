import { createHash } from 'node:crypto';
import { readFileSync, realpathSync, writeFileSync } from 'node:fs';
import { dirname, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import type { Plugin } from 'vite';
import ts from 'typescript';
import type { FirstPartyUiManifest, InstalledUiAbi, InstalledUiHostAbi } from '../src/lib/api/types/first-party-plugins.ts';
import { designSdk, matchesDesignSdk } from '../src/lib/installedPluginDesign.ts';
import { API_UI_EMBED, CONNECTORS_UI_EMBEDS, GIT_UI_EMBED_SOURCES, hasDependentPageEmbeds, hasInstalledPluginRoutes, HOME_UI_EMBED, INSTALLED_PLUGIN_UI_ROUTES, matchesConnectorsUiEmbed, matchesGitUiEmbed, requiresInstalledThreads, THREADS_UI_EMBEDS, VAULT_UI_EMBED, type ConnectorsUiEmbedKey, type GitUiEmbedKey, type InstalledPluginUiSlug } from '../src/lib/installedPluginUiRoutes.ts';

const HOST_PREFIX = '@otto/host/';
const VAULT_STORE_SOURCE = 'modules/vault/vault.svelte.ts';
const SHARED_FEATURE_MODULES = new Set([
  'modules/agents/JiraIssuePicker.svelte',
  'modules/canvas/d2.ts',
  'modules/database/handoff.svelte.ts',
  'modules/settings/SectionIntro.svelte',
  'modules/settings/SettingToggle.svelte',
  'modules/settings/SettingsGroup.svelte',
  'modules/settings/sections.ts',
  VAULT_STORE_SOURCE,
]);
const AGENTS_NATIVE_ENTRIES = {
  agents: { source: 'modules/agents/AgentsPage.svelte', importers: ['shell/pages.svelte.ts'] },
  s: { source: 'modules/share/SharePage.svelte', importers: ['App.svelte', 'shell/overlays.svelte.ts'] },
} as const;
const AGENTS_EMBED_LOADERS = {
  agentConversation: {
    source: 'modules/agents/conversation/ConversationView.svelte',
    importers: ['shell/installShell.svelte.ts'],
  },
  handover: { source: 'modules/agents/Handover.svelte', importers: ['shell/overlays.svelte.ts'] },
  attachIssue: {
    source: 'modules/agents/AttachIssue.svelte',
    importers: ['shell/overlays.svelte.ts', 'modules/panels/InfoPanel.svelte'],
  },
  attachProductStory: { source: 'modules/agents/AttachProductStory.svelte', importers: ['shell/overlays.svelte.ts'] },
  newSession: { source: 'modules/agents/NewSession.svelte', importers: ['shell/overlays.svelte.ts'] },
  shareSession: { source: 'modules/agents/ShareModal.svelte', importers: ['shell/overlays.svelte.ts'] },
} as const;
const AGENT_CONVERSATION_SOURCE = 'modules/agents/conversation/ConversationView.svelte';
const AGENT_CONVERSATION_BARREL = 'modules/agents/conversation/index.ts';
const AGENT_SESSION_SOURCE = 'modules/agents/SessionView.svelte';
const INSTALLED_AGENT_CONVERSATION_ID = '\0virtual:otto-installed-agent-conversation';
const INSTALLED_AGENT_SESSION_ID = '\0virtual:otto-installed-agent-session';
const KUBERNETES_SHARED_SOURCES = [
  'modules/kubernetes/k8s-util.ts',
  'modules/kubernetes/monitor/monitor-util.ts',
] as const;
const ROOMS_NATIVE_ENTRIES = {
  rooms: { source: 'shell/RoomsRoute.svelte', importer: 'shell/pages.svelte.ts' },
  room: { source: 'modules/rooms/RoomGuest.svelte', importer: 'App.svelte' },
  'room-host': { source: 'modules/rooms/RoomHost.svelte', importer: 'App.svelte' },
} as const;
const ROOMS_SHARED_SOURCES = [
  'modules/rooms/StartRoomModal.svelte',
  'modules/rooms/room-access.ts',
  'modules/rooms/room-window.ts',
] as const;
const ROOMS_HOST_MODULES = new Set([
  'modules/agents/conversation/index.ts',
  'modules/rooms/room-access.ts',
  'modules/rooms/room-window.ts',
]);
const AGENTS_HOST_MODULES = new Set([
  'modules/connections/NetworkProfilePicker.svelte',
  'modules/connections/SessionNetworkStatus.svelte',
  'modules/rooms/StartRoomModal.svelte',
  'modules/threads/ThreadDetailsCard.svelte',
  'modules/threads/ThreadUsageMeter.svelte',
  'modules/threads/runtime/runtimeMenu.ts',
  'modules/threads/runtime/runtimeThreads.svelte.ts',
  'modules/threads/threadFamilies.ts',
  'modules/threads/threadInbox.svelte.ts',
  'modules/threads/threadNav.svelte.ts',
  'shell/closeConfirm.ts',
  'shell/lazyDialogs.ts',
  'shell/openTabsCheck.ts',
  'shell/overlays.svelte.ts',
  'shell/pages.svelte.ts',
  'shell/workspaceActions.ts',
  'shell/workspaceSwitch.ts',
]);
const HOME_HOST_MODULES = new Set([
  'modules/database/WidgetCard.svelte',
  'modules/kubernetes/k8s-util.ts',
  'modules/kubernetes/monitor/monitor-util.ts',
]);
const THREADS_HOST_MODULES = new Set([
  'modules/agents/conversation/ConversationView.svelte',
  'modules/agents/conversation/Markdown.svelte',
  'modules/agents/conversation/chatMarkdown.ts',
  'modules/agents/conversation/context.ts',
  'modules/agents/conversation/format.ts',
  'modules/agents/conversation/inlineDiffLazy.ts',
  'modules/git/CommitCard.svelte',
  'modules/git/CreatePr.svelte',
  'modules/git/pushFlow.ts',
  'modules/rooms/StartRoomModal.svelte',
  'modules/rooms/room-access.ts',
  'modules/rooms/room-window.ts',
  'modules/settings/Settings.svelte',
  'modules/usage/UsagePage.svelte',
  'modules/usage/limitsText.ts',
  'shell/triageModel.ts',
]);
const PEERS = new Set([
  '@codemirror/language', '@codemirror/state', '@codemirror/view', '@tauri-apps/api/core',
  'sql-formatter', 'yaml',
  'svelte', 'svelte/internal/client', 'svelte/internal/disclose-version',
  'svelte/internal/flags/legacy', 'svelte/reactivity',
]);
export const INSTALLED_PLUGIN_ABI_FACADE_ID = 'virtual:otto-installed-plugin-host:';
const REQUIRED_UI_ID = '\0virtual:otto-required-installed-ui:';
const OPTIONAL_HOME_INBOX_ID = '\0virtual:otto-optional-home-inbox';
const HOME_INBOX_SOURCE = 'modules/home/LazyNeedsYouLink.svelte';
const HOME_INBOX_IMPORTER = 'modules/mcp/ApprovalsTab.svelte';
const USAGE_SHEET_SOURCE = 'modules/usage/UsagePage.svelte';
const USAGE_SHEET_IMPORTER = 'modules/threads/threadLazy.svelte.ts';
const USAGE_SHARED_SOURCES = ['modules/usage/limitsText.ts', 'modules/usage/providerCoverage.ts'] as const;
const INSTALLED_USAGE_SHEET_ID = '\0virtual:otto-installed-usage-sheet';
const THREAD_USAGE_EMBED = {
  key: 'threadUsage',
  source: 'modules/threads/ThreadUsageMeter.svelte',
  export: 'default',
  importer: 'modules/agents/AgentsInbox.svelte',
} as const;
const THREAD_SETTINGS_EMBED = {
  key: 'threadsSettings',
  source: 'modules/threads/ThreadsSettings.svelte',
  export: 'default',
  importer: 'modules/settings/Settings.svelte',
  adapter: 'lib/installed-threads/Settings.svelte',
} as const;
const THREAD_DETAILS_EMBED = {
  key: 'threadDetails',
  source: 'modules/threads/ThreadDetailsCard.svelte',
  export: 'default',
} as const;
const AGENTS_RUNTIME_EMBED = {
  key: 'agentsRuntime',
  source: 'modules/threads/agentsRuntime.ts',
  export: 'agentsRuntime',
} as const;
const AGENTS_RUNTIME_MODULES = {
  'modules/threads/runtime/runtimeThreads.svelte.ts': ['sessions', [
    'asThreadSession', 'runtimeThreads', 'isEngineThread', 'isRuntimeProvider',
    'RUNTIME_PROVIDERS', 'turnOutcomeOf', 'keepOutcome', 'isRuntimeThread',
  ]],
  'modules/threads/runtime/runtimeMenu.ts': ['menu', [
    'MOVE_TO_HISTORY', 'MOVE_TO_ACTIVE', 'runtimeThreadMenu', 'reopenThread', 'deleteThread',
  ]],
  'modules/threads/threadInbox.svelte.ts': ['inbox', ['inboxLive']],
  'modules/threads/threadNav.svelte.ts': ['navigation', [
    'threadNeedsYou', 'threadRowState', 'threadLastKnownState', 'threadClass', 'threadStateById',
    'threadUrgency', 'threadNav', 'nextNeedsYouId', 'openNextNeedsYou', 'openAdjacentThread',
    'initialThreadId', 'THREAD_KEYS',
  ]],
} as const;
const INSTALLED_AGENTS_RUNTIME_ID = '\0virtual:otto-installed-agents-runtime';
const INSTALLED_THREAD_DETAILS_ID = '\0virtual:otto-installed-thread-details';
const INSTALLED_THREAD_USAGE_ID = '\0virtual:otto-installed-thread-usage';
const PRODUCT_PEERS = new Set(['@terrastruct/d2', 'dompurify']);
const STRICT_PILOTS = new Set([
  'agents', 'api', 'aws', 'browser', 'ci', 'connectors', 'containers', 'git', 'home', 'ide',
  'insights', 'kubernetes', 'mcp', 'personal-agents', 'product',
  'rooms', 'skills-lab', 'usage', 'vault', 'workflows',
]);
const GIT_EMBED_IMPORTERS = {
  gitPanel: 'shell/RightPanel.svelte',
  gitAccounts: 'modules/settings/Settings.svelte',
} as const satisfies Partial<Record<GitUiEmbedKey, string>>;
const THREAD_GIT_ADAPTERS = {
  createPr: { importer: 'modules/threads/ThreadDetailsCard.svelte', module: 'lib/installed-git/ThreadCreatePr.svelte' },
  commitCard: { importer: 'modules/threads/ThreadCommitSheet.svelte', module: 'lib/installed-git/ThreadCommitCard.svelte' },
  gitPush: { importer: 'modules/threads/ThreadDetailsCard.svelte', module: 'lib/installed-git/threadPush.ts' },
} as const satisfies Partial<Record<GitUiEmbedKey, { importer: string; module: string }>>;
const CONNECTORS_EMBED_IMPORTERS = {
  sqlResults: 'shell/installShell.svelte.ts',
  confirmSqlRun: 'shell/installShell.svelte.ts',
  loadConnectionCommands: 'shell/paletteSources.svelte.ts',
  dbDashboardWidget: 'shell/installShell.svelte.ts',
} as const satisfies Record<ConnectorsUiEmbedKey, string>;
const SQL_READ_ONLY_GRID_IMPORTERS = [
  'modules/aws/AthenaView.svelte',
  'modules/aws/LogsView.svelte',
  'modules/database/Chart.svelte',
] as const;
const BROWSER_EMBED_LOADERS = {
  browserV1: { source: 'modules/panels/BrowserPanel.svelte', importer: 'shell/RightPanel.svelte' },
  browserV2: { source: 'modules/panels/BrowserPanelV2.svelte', importer: 'shell/RightPanel.svelte' },
  browserSettings: { source: 'modules/settings/BrowserSettings.svelte', importer: 'modules/settings/Settings.svelte' },
} as const;
const SLUGS = Object.keys(INSTALLED_PLUGIN_UI_ROUTES) as InstalledPluginUiSlug[];
const digest = (file: string) => createHash('sha256').update(readFileSync(file)).digest('hex');
const facadeKey = (specifier: string) => createHash('sha256').update(specifier).digest('hex').slice(0, 16);

/**
 * Emit a Wails-aware peer facade for `@tauri-apps/api/*` so prebuilt installed
 * plugin bundles (which bypass `wails-shell.ts` source transforms) route IPC
 * calls and listeners through `window.__OTTO_NATIVE__` when running under
 * `wails:`, while preserving raw Tauri/web behavior 100% unchanged elsewhere.
 */
export function tauriPeerFacadeSource(target: string): string | null {
  if (target === '@tauri-apps/api/core') {
    const specifier = JSON.stringify(target);
    return [
      `import { invoke as __ottoTauriInvoke } from ${specifier};`,
      `export * from ${specifier};`,
      `export async function invoke(cmd, args, options) {`,
      `  if (typeof window !== 'undefined' && window.location?.protocol === 'wails:') {`,
      `    const native = window.__OTTO_NATIVE__;`,
      `    if (typeof native?.invoke !== 'function') throw new Error('Wails native bridge unavailable');`,
      `    return native.invoke(cmd, args ?? {});`,
      `  }`,
      `  return __ottoTauriInvoke(cmd, args, options);`,
      `}`,
    ].join('\n');
  }
  if (target === '@tauri-apps/api/event') {
    const specifier = JSON.stringify(target);
    return [
      `import { listen as __ottoTauriListen, once as __ottoTauriOnce } from ${specifier};`,
      `export * from ${specifier};`,
      `export async function listen(event, handler, options) {`,
      `  if (typeof window !== 'undefined' && window.location?.protocol === 'wails:') {`,
      `    const native = window.__OTTO_NATIVE__;`,
      `    if (typeof native?.listen !== 'function') throw new Error('Wails native bridge unavailable');`,
      `    const unlisten = await native.listen(event, (payload) => handler({ event, id: 0, payload }));`,
      `    return () => { if (typeof unlisten === 'function') unlisten(); };`,
      `  }`,
      `  return __ottoTauriListen(event, handler, options);`,
      `}`,
      `export async function once(event, handler, options) {`,
      `  if (typeof window !== 'undefined' && window.location?.protocol === 'wails:') {`,
      `    let stop = () => {};`,
      `    let fired = false;`,
      `    stop = await listen(event, (ev) => {`,
      `      if (fired) return;`,
      `      fired = true;`,
      `      stop();`,
      `      handler(ev);`,
      `    }, options);`,
      `    if (fired) stop();`,
      `    return stop;`,
      `  }`,
      `  return __ottoTauriOnce(event, handler, options);`,
      `}`,
    ].join('\n');
  }
  return null;
}

/** Match the artifact's source to the route's own explicit dynamic import. */
function nativePageLoaders(file: string): Map<string, string> {
  const source = ts.createSourceFile(file, readFileSync(file, 'utf8'), ts.ScriptTarget.Latest);
  const loaders = source.statements.filter(ts.isVariableStatement)
    .flatMap((statement) => [...statement.declarationList.declarations])
    .find(({ name }) => ts.isIdentifier(name) && name.text === 'LOADERS')?.initializer;
  const paths = new Map<string, string>();
  if (!loaders || !ts.isObjectLiteralExpression(loaders)) return paths;
  for (const declaration of loaders.properties) {
    if (!ts.isPropertyAssignment(declaration) ||
        !(ts.isIdentifier(declaration.name) || ts.isStringLiteral(declaration.name)) ||
        !ts.isArrowFunction(declaration.initializer)) continue;
    const body = declaration.initializer.body;
    if (!ts.isCallExpression(body) || body.expression.kind !== ts.SyntaxKind.ImportKeyword) continue;
    const [target] = body.arguments;
    if (target && ts.isStringLiteral(target)) {
      paths.set(declaration.name.text, resolve(dirname(file), target.text));
    }
  }
  return paths;
}

// Source fingerprints belong to the original host modules. The configured
// build supplies the CSS contract without changing the loader that older
// installed Threads packages import by fingerprint.
const legacyDesignCheck = `  if (Object.keys(abi.designInputs).length !== Object.keys(manifest.source.designInputs).length ||
    Object.entries(abi.designInputs).some(([file, hash]) => manifest.source.designInputs[file] !== hash)) return null;`;

const unconfiguredUiEdits: Record<string, readonly [string, string][]> = {
  'installedPluginUi.ts': [
    [
      'export async function loadInstalledPluginPage(route: string): Promise<{ default: Component } | null> {',
      'export async function loadInstalledPluginPage(route: string): Promise<{ default: Component } | null> {\n  return null;',
    ],
    [
      'export function loadInstalledPluginEmbed(slug: InstalledPluginUiSlug, key: string, exportName: string): Promise<unknown> {',
      'export function loadInstalledPluginEmbed(slug: InstalledPluginUiSlug, key: string, exportName: string): Promise<unknown> {\n  return Promise.resolve(null);',
    ],
  ],
  'vaultStorePort.ts': [[
    `  const store = await loadInstalledPluginEmbed('vault', VAULT_UI_EMBED.key, VAULT_UI_EMBED.export);
  if (store && typeof store === 'object' && 'open' in store && typeof store.open === 'function') {
    return store as VaultPort;
  }
`,
    '',
  ]],
};

/** Expose one instance of each host module through the installed UI scopes. */
export function installedPluginAbi(root = fileURLToPath(new URL('..', import.meta.url))): Plugin {
  const paths = SLUGS.flatMap((slug) => {
    const suffix = slug.replaceAll('-', '_').toUpperCase();
    const path = process.env[`OTTO_INSTALLED_${suffix}_UI_ABI_MANIFEST`]
      ?? (slug === 'skills-lab' ? process.env.OTTO_INSTALLED_PLUGIN_UI_ABI_MANIFEST : undefined);
    return path ? [{ slug, path }] : [];
  });
  const inputs = new Map<string, { target: string; ref: string }>();
  const manifests = new Map<InstalledPluginUiSlug, FirstPartyUiManifest>();
  const requiredEmbeds = new Map<InstalledPluginUiSlug, NonNullable<InstalledUiAbi['requiredEmbeds']>>();
  const strictSlugs = new Set((process.env.OTTO_STRICT_INSTALLED_UI ?? '').split(',').map((slug) => slug.trim()).filter(Boolean));
  const source = resolve(realpathSync(root), 'src');
  const installedUiLoader = resolve(source, 'lib/installedPluginUi.ts');
  const shellPages = resolve(source, 'shell/pages.svelte.ts');
  const strictAgents = strictSlugs.has('agents');
  const strictHome = strictSlugs.has('home');
  const strictGit = strictSlugs.has('git');
  const strictConnectors = strictSlugs.has('connectors');
  const sqlGrid = resolve(source, CONNECTORS_UI_EMBEDS.sqlResults.source);
  const sqlGridAdapter = resolve(source, 'lib/installed-connectors/ReadOnlyResultsGrid.svelte');
  const sqlGridImporters = new Set(SQL_READ_ONLY_GRID_IMPORTERS.map(file => resolve(source, file)));
  const gitSources = resolve(source, 'modules/git') + sep;
  const threadGitAdapters = new Map(Object.entries(THREAD_GIT_ADAPTERS).map(([key, { importer, module }]) => [
    resolve(source, GIT_UI_EMBED_SOURCES[key as keyof typeof THREAD_GIT_ADAPTERS]),
    { importer: resolve(source, importer), module: resolve(source, module), key },
  ]));
  const strictUsage = strictSlugs.has('usage');
  const usageSourcePrefix = resolve(source, 'modules/usage') + sep;
  const usageSheet = resolve(source, USAGE_SHEET_SOURCE);
  const usageSheetImporter = resolve(source, USAGE_SHEET_IMPORTER);
  const threadUsage = resolve(source, THREAD_USAGE_EMBED.source);
  const threadUsageImporter = resolve(source, THREAD_USAGE_EMBED.importer);
  const threadSettings = resolve(source, THREAD_SETTINGS_EMBED.source);
  const threadSettingsImporter = resolve(source, THREAD_SETTINGS_EMBED.importer);
  const threadSettingsAdapter = resolve(source, THREAD_SETTINGS_EMBED.adapter);
  const threadDetails = resolve(source, THREAD_DETAILS_EMBED.source);
  const threadFamilies = resolve(source, 'modules/threads/threadFamilies.ts');
  const agentsInbox = resolve(source, 'modules/agents/AgentsInbox.svelte');
  const familyOrder = resolve(source, 'lib/sessionFamilyOrder.ts');
  const agentsRuntimeTargets = new Map(Object.entries(AGENTS_RUNTIME_MODULES).map(([path, [namespace, exports]]) => [
    resolve(source, path),
    { id: INSTALLED_AGENTS_RUNTIME_ID + ':' + namespace, namespace, exports },
  ]));
  const agentsRuntimeModules = new Map([...agentsRuntimeTargets.values()].map((module) => [module.id, module]));
  const sharedUsageSources = new Set(USAGE_SHARED_SOURCES.map((file) => resolve(source, file)));
  const strictRooms = strictSlugs.has('rooms');
  const strictMcp = strictSlugs.has('mcp');
  const strictCi = strictSlugs.has('ci');
  const strictBrowser = strictSlugs.has('browser');
  const strictAws = strictSlugs.has('aws');
  const strictInsights = strictSlugs.has('insights');
  const strictSkillsLab = strictSlugs.has('skills-lab');
  const strictContainers = strictSlugs.has('containers');
  const strictKubernetes = strictSlugs.has('kubernetes');
  const homeSourcePrefix = resolve(source, 'modules/home') + sep;
  const roomsSourcePrefix = resolve(source, 'modules/rooms') + sep;
  const mcpSourcePrefix = resolve(source, 'modules/mcp') + sep;
  const ciSourcePrefix = resolve(source, 'modules/ci') + sep;
  const browserSourcePrefix = resolve(source, 'modules/browser') + sep;
  const browserEmbedSources = new Set(Object.values(BROWSER_EMBED_LOADERS).map(({ source: file }) => resolve(source, file)));
  const awsSourcePrefix = resolve(source, 'modules/aws') + sep;
  const insightsSourcePrefix = resolve(source, 'modules/insights') + sep;
  const skillsLabSourcePrefix = resolve(source, 'modules/skills-lab') + sep;
  const containersSourcePrefix = resolve(source, 'modules/containers') + sep;
  const kubernetesSourcePrefix = resolve(source, 'modules/kubernetes') + sep;
  const sharedKubernetesSources = new Set(KUBERNETES_SHARED_SOURCES.map((file) => resolve(source, file)));
  const agentConversation = resolve(source, AGENT_CONVERSATION_SOURCE);
  const agentConversationBarrel = resolve(source, AGENT_CONVERSATION_BARREL);
  const agentSession = resolve(source, AGENT_SESSION_SOURCE);
  const sharedRoomSources = new Set(ROOMS_SHARED_SOURCES.map((file) => resolve(source, file)));
  const strictEntries = new Map<string, Map<string, { replacement: string; replaced: boolean }>>();
  const strictImporters = new Set<string>();
  function replaceNativeEntry(file: string, importer: string, replacement: string): void {
    let loaders = strictEntries.get(file);
    if (!loaders) {
      loaders = new Map();
      strictEntries.set(file, loaders);
    }
    loaders.set(importer, { replacement, replaced: false });
    strictImporters.add(importer);
  }
  let requireThreads = false;
  const emitAudit = process.env.OTTO_EMIT_STRICT_UI_AUDIT === '1';
  const manifestDigests = new Map<string, string>();
  const hashBytes = (bytes: Buffer | string) => createHash('sha256').update(bytes).digest('hex');
  const uiRoot = dirname(source);
  const auditModule = (id: string) => {
    if (id.startsWith('\0')) return id.slice(1);
    if (id.startsWith(uiRoot + sep)) return relative(uiRoot, id).replaceAll(sep, '/');
    const npm = id.indexOf('/node_modules/');
    return npm < 0 ? '(external)' : id.slice(npm + 1);
  };
  let audit: { manifests: Record<string, string>; imports: string; abi: string;
    excluded: Record<string, string[]>; threads: boolean; threadGateSources: Record<string, string>; styles: string[]; modules: Record<string, string[]> } | undefined;
  return {
    name: 'otto-installed-plugin-abi',
    apply: 'build',
    config() {
      return { define: {
        __OTTO_UI_ABI_CONFIGURED__: JSON.stringify(paths.length > 0),
        __OTTO_STRICT_PERSONAL_AGENTS_UI__: JSON.stringify(strictSlugs.has('personal-agents')),
      } };
    },
    transform: {
      order: 'pre',
      handler(code, id) {
        if (paths.length) {
          if (id !== installedUiLoader) return;
          const parts = code.split(legacyDesignCheck);
          if (parts.length !== 2) this.error('Expected one design compatibility check in the installed UI loader');
          return { code: `import { matchesDesignSdk } from './installedPluginDesign.ts';\n${parts.join(
            '  if (!matchesDesignSdk(manifest.source, abi)) return null;',
          )}`, map: null };
        }
        const file = id.slice(id.lastIndexOf('/') + 1);
        const edits = Object.hasOwn(unconfiguredUiEdits, file) ? unconfiguredUiEdits[file] : undefined;
        if (!edits || realpathSync(id) !== resolve(realpathSync(root), 'src/lib', file)) return;
        for (const [before, after] of edits) {
          const parts = code.split(before);
          if (parts.length !== 2) this.error(`Expected one installed UI seam in ${file}: ${before.trim()}`);
          code = parts.join(after);
        }
        return { code, map: null };
      },
    },
    configResolved(config) {
      requireThreads = config.env.VITE_OTTO_STRICT_THREADS_PLUGIN === '1';
    },
    buildStart() {
      inputs.clear();
      manifests.clear();
      requiredEmbeds.clear();
      manifestDigests.clear();
      audit = undefined;
      strictEntries.clear();
      strictImporters.clear();
      if ((requireThreads || paths.some(({ slug }) => requiresInstalledThreads(slug))) && !paths.some(({ slug }) => slug === 'threads')) {
        this.error('OTTO_INSTALLED_THREADS_UI_ABI_MANIFEST is required for a strict Threads build or dependent installed UI.');
      }
      for (const slug of strictSlugs) {
        if (!STRICT_PILOTS.has(slug) || !paths.some((entry) => entry.slug === slug)) {
          this.error(`OTTO_STRICT_INSTALLED_UI requires a supported plugin manifest for ${slug}.`);
        }
      }
      if (strictAgents && process.env.OTTO_BUILD_PLUGIN_UI === '1' && process.env.OTTO_DEV_AGENTS_UI_MANIFEST) {
        this.error('Strict Agents UI cannot be combined with a bundled Agents preview.');
      }
      if (strictRooms && process.env.OTTO_BUILD_PLUGIN_UI === '1' && process.env.OTTO_DEV_ROOMS_UI_MANIFEST) {
        this.error('Strict Rooms UI cannot be combined with a bundled Rooms preview.');
      }
      const loaders = strictSlugs.size ? nativePageLoaders(shellPages) : undefined;
      if (!paths.length) return;
      const host = realpathSync(root);
      const lock = digest(resolve(host, 'package-lock.json'));
      const designInputs = Object.fromEntries(Object.keys(designSdk.legacyDesignInputs)
        .map((file) => [file, digest(resolve(source, file))]));
      const hostDesign = { designSdk: designSdk.version, designInputs };

      for (const { slug, path } of paths) {
        const bytes = readFileSync(path);
        const manifest = JSON.parse(bytes.toString('utf8')) as FirstPartyUiManifest;
        if (emitAudit) manifestDigests.set(slug, hashBytes(bytes));
        if (manifest.schema !== 1 || manifest.plugin !== slug || !hasInstalledPluginRoutes(slug, manifest.routes)) {
          this.error(`Installed ${slug} UI ABI requires a schema-1 manifest with routes ${INSTALLED_PLUGIN_UI_ROUTES[slug].join(', ')}`);
        }
        if (slug === 'threads' && Object.entries(THREADS_UI_EMBEDS).some(([name, exported]) => {
          const embed = manifest.embeds?.[name];
          return !embed || embed.export !== exported || !Object.hasOwn(manifest.assets, embed.file);
        })) {
          this.error('Installed Threads UI ABI requires the conversation, mention and runtime session embeds.');
        }
        if (slug === 'threads' && requireThreads) {
          const validated: NonNullable<InstalledUiAbi['requiredEmbeds']> = {};
          for (const { key, source: file, export: exported } of [THREAD_USAGE_EMBED, THREAD_SETTINGS_EMBED, THREAD_DETAILS_EMBED, AGENTS_RUNTIME_EMBED]) {
            const embed = manifest.embeds?.[key];
            if (embed?.source !== file || embed.export !== exported
              || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
              this.error(`Strict Threads UI requires the verified ${key} embed.`);
            }
            validated[key] = { source: file, export: exported };
          }
          requiredEmbeds.set('threads', { ...requiredEmbeds.get('threads'), ...validated });
        }
        if (!hasDependentPageEmbeds(slug, manifest.embeds, manifest.assets)) {
          this.error(`Installed ${slug} UI ABI is missing one of its shared embeds.`);
        }
        if (slug === 'vault') {
          const embed = manifest.embeds?.[VAULT_UI_EMBED.key];
          if (!embed || embed.export !== VAULT_UI_EMBED.export || !Object.hasOwn(manifest.assets, embed.file)) {
            this.error('Installed Vault UI ABI requires the shared vaultStore embed.');
          }
        }
        if (slug === 'api') {
          const embed = manifest.embeds?.[API_UI_EMBED.key];
          if (!embed || embed.export !== API_UI_EMBED.export || !Object.hasOwn(manifest.assets, embed.file)) {
            this.error('Installed API Client UI ABI requires the apiPanel embed.');
          }
        }
        if (slug === 'home') {
          const embed = manifest.embeds?.[HOME_UI_EMBED.key];
          if (!embed || embed.export !== HOME_UI_EMBED.export || !Object.hasOwn(manifest.assets, embed.file)) {
            this.error('Installed Home UI ABI requires the shared homeNeedsYouLink embed.');
          }
          if (strictHome) {
            if (embed.source !== HOME_INBOX_SOURCE) {
              this.error(`Strict Home UI requires the inbox embed from ${HOME_INBOX_SOURCE}.`);
            }
            // Strict MCP removes the only consumer of this native fallback.
            // The emitted-module guard still rejects every native Home module.
            if (!strictSlugs.has('mcp')) {
              replaceNativeEntry(resolve(source, HOME_INBOX_SOURCE), resolve(source, HOME_INBOX_IMPORTER), OPTIONAL_HOME_INBOX_ID);
            }
          }
        }
        if (slug === 'usage' && strictUsage) {
          const embed = manifest.embeds?.usageSheet;
          if (embed?.source !== USAGE_SHEET_SOURCE || embed.export !== 'default'
            || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
            this.error(`Strict Usage UI requires the usageSheet embed from ${USAGE_SHEET_SOURCE}.`);
          }
        }
        const receipt = manifest.source;
        if (lock !== receipt.npmLockSha256
          || !matchesDesignSdk(receipt, hostDesign, designSdk.legacyDesignInputs)) {
          this.error(`Installed ${slug} was built with a different host package lock or design CSS contract`);
        }
        manifests.set(slug, manifest);
        if (strictSlugs.has(slug)) {
          for (const [route, { source: entry, file }] of Object.entries(manifest.routes)) {
            if (slug === 'ide' && route === 'workbench') {
              // Handled synchronously in host routeKeys.ts (unconditional ide?scratches=1)
              // before plugin resolution; keep 6-line zero-IDE-import stub (<= 165 B cap).
              continue;
            }
            if (slug === 'agents') {
              const expected = AGENTS_NATIVE_ENTRIES[route as keyof typeof AGENTS_NATIVE_ENTRIES];
              if (entry !== expected.source || !Object.hasOwn(receipt.inputs, entry)
                || !file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, file)) {
                this.error(`Strict Agents UI requires the verified ${route} entry from ${expected.source}.`);
              }
              for (const importer of expected.importers) {
                replaceNativeEntry(resolve(source, expected.source), resolve(source, importer), REQUIRED_UI_ID + slug);
              }
              continue;
            }
            if (slug === 'rooms') {
              const expected = ROOMS_NATIVE_ENTRIES[route as keyof typeof ROOMS_NATIVE_ENTRIES];
              if (entry !== expected.source || !Object.hasOwn(receipt.inputs, entry)) {
                this.error(`Strict Rooms UI requires ${route} from ${expected.source}.`);
              }
              replaceNativeEntry(resolve(source, expected.source), resolve(source, expected.importer), REQUIRED_UI_ID + slug);
              continue;
            }
            const page = realpathSync(resolve(source, entry));
            if (page !== loaders?.get(route) || !page.startsWith(resolve(source, 'modules') + sep)) {
              this.error(`Strict ${slug} UI source does not match the native loader for ${route}: ${entry}`);
            }
            replaceNativeEntry(page, shellPages, REQUIRED_UI_ID + slug);
          }
        }
        if (slug === 'agents' && strictAgents) {
          for (const [key, loader] of Object.entries(AGENTS_EMBED_LOADERS)) {
            const embed = manifest.embeds?.[key];
            if (embed?.source !== loader.source || embed.export !== 'default'
              || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
              this.error(`Strict Agents UI requires the ${key} embed from ${loader.source}.`);
            }
            for (const importer of loader.importers) {
              replaceNativeEntry(resolve(source, loader.source), resolve(source, importer), REQUIRED_UI_ID + slug);
            }
          }
          const sessionEmbed = manifest.embeds?.agentSession;
          if (sessionEmbed?.source !== AGENT_SESSION_SOURCE || sessionEmbed.export !== 'default'
            || !sessionEmbed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, sessionEmbed.file)) {
            this.error(`Strict Agents UI requires the agentSession embed from ${AGENT_SESSION_SOURCE}.`);
          }
        }
        if (slug === 'browser' && strictSlugs.has(slug)) {
          // Threads' inspector also obtains the Browser page through this shell port.
          const page = realpathSync(resolve(source, manifest.routes.browser.source));
          const replacement = REQUIRED_UI_ID + slug;
          replaceNativeEntry(page, resolve(source, 'shell/installShell.svelte.ts'), replacement);
          for (const [key, loader] of Object.entries(BROWSER_EMBED_LOADERS)) {
            const embed = manifest.embeds?.[key];
            if (embed?.source !== loader.source || embed.export !== 'default'
              || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
              this.error(`Strict Browser UI requires the ${key} embed from ${loader.source}.`);
            }
            replaceNativeEntry(resolve(source, loader.source), resolve(source, loader.importer), replacement);
          }
        }
        if (slug === 'api' && strictSlugs.has('api')) {
          const apiPanelSource = 'modules/api/ApiPanel.svelte';
          const embed = manifest.embeds?.[API_UI_EMBED.key];
          if (!embed || embed.source !== apiPanelSource || embed.export !== API_UI_EMBED.export
            || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
            this.error(`Strict API UI requires the ${API_UI_EMBED.key} embed from ${apiPanelSource}.`);
          }
          replaceNativeEntry(resolve(source, apiPanelSource), resolve(source, 'shell/RightPanel.svelte'), REQUIRED_UI_ID + slug);
        }
        if (slug === 'connectors' && strictConnectors) {
          requiredEmbeds.set('connectors', CONNECTORS_UI_EMBEDS);
          for (const [key, required] of Object.entries(CONNECTORS_UI_EMBEDS)) {
            const name = key as ConnectorsUiEmbedKey;
            const embed = manifest.embeds?.[name];
            if (!embed || !matchesConnectorsUiEmbed(name, embed)
              || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
              this.error(`Strict Connectors UI requires the ${key} embed from ${required.source}.`);
            }
            replaceNativeEntry(resolve(source, required.source),
              resolve(source, CONNECTORS_EMBED_IMPORTERS[name]), REQUIRED_UI_ID + slug);
          }
        }
        if (slug === 'git') {
          const panelKeys = Object.keys(GIT_EMBED_IMPORTERS) as (keyof typeof GIT_EMBED_IMPORTERS)[];
          const threadKeys = Object.keys(THREAD_GIT_ADAPTERS) as (keyof typeof THREAD_GIT_ADAPTERS)[];
          for (const key of strictGit ? [...panelKeys, ...threadKeys] : panelKeys) {
            const embed = manifest.embeds?.[key];
            const entry = GIT_UI_EMBED_SOURCES[key];
            if (!embed && !strictGit) continue;
            if (!embed || !matchesGitUiEmbed(key, embed)
              || !embed.file.endsWith('.mjs') || !Object.hasOwn(manifest.assets, embed.file)) {
              this.error(`Installed Git UI requires the ${key} embed from ${entry}.`);
            }
          }
          if (strictGit) {
            for (const key of panelKeys) {
              replaceNativeEntry(resolve(source, GIT_UI_EMBED_SOURCES[key]),
                resolve(source, GIT_EMBED_IMPORTERS[key]), REQUIRED_UI_ID + slug);
            }
          }
        }
        for (const specifier of new Set(manifest.hostModules)) {
          let target = specifier;
          if (specifier.startsWith(HOST_PREFIX)) {
            const relativeTarget = specifier.slice(HOST_PREFIX.length);
            const avatarUrl = slug === 'personal-agents' && relativeTarget.endsWith('.webp?url');
            const file = avatarUrl ? relativeTarget.slice(0, -4) : relativeTarget;
            const lib = resolve(source, 'lib');
            target = realpathSync(resolve(source, file));
            const shared = SHARED_FEATURE_MODULES.has(file)
              || (slug === 'aws' && file === CONNECTORS_UI_EMBEDS.sqlResults.source)
              || (slug === 'agents' && AGENTS_HOST_MODULES.has(file))
              || (slug === 'rooms' && ROOMS_HOST_MODULES.has(file))
              || (slug === 'home' && HOME_HOST_MODULES.has(file)) || (slug === 'threads' && THREADS_HOST_MODULES.has(file))
              || (slug === 'workflows' && file === 'modules/agents/SessionView.svelte')
              || (slug === 'kubernetes' && file === 'shell/kubernetesMonitorInsights.ts')
              || (slug === 'mcp' && (file === HOME_INBOX_SOURCE || file === 'shell/triageModel.ts'));
            if (!target.startsWith(lib + sep)
              && !(shared && target === resolve(source, file))) {
              this.error(`Installed ${slug} import leaves the published host sources: ${specifier}`);
            }
            if (avatarUrl && (target !== resolve(source, file) || !target.startsWith(resolve(source, 'lib/assets') + sep))) {
              this.error(`Installed ${slug} image leaves the published host assets: ${specifier}`);
            }
            if (digest(target) !== receipt.hostInputs[specifier]) {
              this.error(`Installed ${slug} was built for a different host input: ${file}`);
            }
            if (avatarUrl) target += '?url';
          } else if ((!PEERS.has(specifier) && !(slug === 'product' && PRODUCT_PEERS.has(specifier))
            && !(slug === 'agents' && specifier === 'qrcode'))
            || receipt.hostInputs[specifier] !== null) {
            this.error(`Unsupported installed ${slug} peer: ${specifier}`);
          }
          const key = facadeKey(specifier);
          const id = INSTALLED_PLUGIN_ABI_FACADE_ID + key;
          if (inputs.has(id)) continue;
          const ref = this.emitFile({ type: 'chunk', id, name: `otto-host-abi-${key}`, preserveSignature: 'strict' });
          inputs.set(id, { target, ref });
        }
      }
    },
    resolveId: {
      order: 'pre',
      handler(id, importer) {
        if (inputs.has(id) || id === INSTALLED_THREAD_USAGE_ID
          || id === INSTALLED_THREAD_DETAILS_ID || id === INSTALLED_AGENTS_RUNTIME_ID
          || id === INSTALLED_AGENT_CONVERSATION_ID || id === INSTALLED_AGENT_SESSION_ID
          || agentsRuntimeModules.has(id)) return id;
        const from = importer?.split('?')[0];
        if (!from || !id.startsWith('.')) return;
        const file = resolve(dirname(from), id);
        if (requireThreads && file === threadUsage && from === threadUsageImporter) {
          return INSTALLED_THREAD_USAGE_ID;
        }
        if (requireThreads && file === threadSettings && from === threadSettingsImporter) {
          return threadSettingsAdapter;
        }
        if (requireThreads && file === threadDetails) return INSTALLED_THREAD_DETAILS_ID;
        if (requireThreads && from === agentsInbox && (file === threadFamilies || file + '.ts' === threadFamilies)) {
          return familyOrder;
        }
        if (requireThreads) {
          const runtimeModule = agentsRuntimeTargets.get(file) ?? agentsRuntimeTargets.get(file + '.ts');
          if (runtimeModule) return runtimeModule.id;
        }
        const threadGit = strictGit && (threadGitAdapters.get(file) ?? threadGitAdapters.get(file + '.ts'));
        if (threadGit && from === threadGit.importer) return threadGit.module;
        if (strictConnectors && file === sqlGrid && sqlGridImporters.has(from)) return sqlGridAdapter;
        if (strictAgents && file === agentConversation && from === agentConversationBarrel) {
          return INSTALLED_AGENT_CONVERSATION_ID;
        }
        const fromUsageSheet = strictUsage && from === usageSheetImporter;
        if (!strictImporters.has(from) && !fromUsageSheet) return;
        // This native Threads fallback may itself be absent in a strict Threads build.
        if (fromUsageSheet && file === usageSheet) return INSTALLED_USAGE_SHEET_ID;
        const entry = strictEntries.get(file)?.get(from);
        if (!entry) return;
        entry.replaced = true;
        return entry.replacement;
      },
    },
    buildEnd(error) {
      if (error) return;
      const missing = [...strictEntries].flatMap(([file, loaders]) => [...loaders]
        .filter(([, entry]) => !entry.replaced)
        .map(([importer]) => `${file} from ${importer}`));
      if (missing.length) this.error(`Some strict installed UI entries still have native loaders: ${missing.join(', ')}`);
    },
    load(id) {
      const input = inputs.get(id);
      if (requireThreads && input?.target === threadUsage) {
        // Keep the existing Agents host alias and direct native import on one module.
        return `export { default } from ${JSON.stringify(INSTALLED_THREAD_USAGE_ID)};`;
      }
      if (requireThreads && input?.target === threadSettings) {
        return `export { default } from ${JSON.stringify(threadSettingsAdapter)};`;
      }
      if (requireThreads && input?.target === threadFamilies) {
        // Installed Agents pin the legacy source and consume only its sorter.
        return `export { inboxOrder } from ${JSON.stringify(familyOrder)};`;
      }
      if (requireThreads && input?.target === threadDetails) {
        return `export { default } from ${JSON.stringify(INSTALLED_THREAD_DETAILS_ID)};`;
      }
      if (requireThreads && input) {
        const runtimeModule = agentsRuntimeTargets.get(input.target);
        if (runtimeModule) return `export * from ${JSON.stringify(runtimeModule.id)};`;
      }
      if (id === INSTALLED_AGENTS_RUNTIME_ID) {
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from ${loader};
const runtime = await loadInstalledPluginEmbed('threads', 'agentsRuntime', 'agentsRuntime');
if (!runtime || typeof runtime !== 'object') throw new InstalledPluginUiRequiredError('threads');
export default runtime;`;
      }
      const runtimeModule = agentsRuntimeModules.get(id);
      if (runtimeModule) {
        const namespace = JSON.stringify(runtimeModule.namespace);
        const bindings = runtimeModule.exports.join(', ');
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import runtime from ${JSON.stringify(INSTALLED_AGENTS_RUNTIME_ID)};
import { InstalledPluginUiRequiredError } from ${loader};
const namespace = runtime[${namespace}];
if (!namespace || !${JSON.stringify(runtimeModule.exports)}.every((name) => Object.hasOwn(namespace, name))) {
  throw new InstalledPluginUiRequiredError('threads');
}
export const { ${bindings} } = namespace;`;
      }
      if (id === INSTALLED_THREAD_DETAILS_ID) {
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from ${loader};
const details = await loadInstalledPluginEmbed('threads', 'threadDetails', 'default');
if (typeof details !== 'function') throw new InstalledPluginUiRequiredError('threads');
export default details;`;
      }
      if (id === INSTALLED_THREAD_USAGE_ID) {
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from ${loader};
const meter = await loadInstalledPluginEmbed('threads', ${JSON.stringify(THREAD_USAGE_EMBED.key)}, 'default');
if (typeof meter !== 'function') throw new InstalledPluginUiRequiredError('threads');
export default meter;`;
      }
      if (id === INSTALLED_AGENT_CONVERSATION_ID || (strictAgents && input?.target === agentConversation)) {
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from ${loader};
const view = await loadInstalledPluginEmbed('agents', 'agentConversation', 'default');
if (typeof view !== 'function') throw new InstalledPluginUiRequiredError('agents');
export default view;`;
      }
      if (id === INSTALLED_AGENT_SESSION_ID || (strictAgents && input?.target === agentSession)) {
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from ${loader};
const view = await loadInstalledPluginEmbed('agents', 'agentSession', 'default');
if (typeof view !== 'function') throw new InstalledPluginUiRequiredError('agents');
export default view;`;
      }
      if (id === INSTALLED_USAGE_SHEET_ID || (strictUsage && input?.target === usageSheet)) {
        // Older installed Threads packages import the native Usage page specifier.
        // The verified embed and canonical route load the same component and stores.
        const loader = JSON.stringify(resolve(source, 'lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError, loadInstalledPluginEmbed } from ${loader};
const sheet = await loadInstalledPluginEmbed('usage', 'usageSheet', 'default');
if (typeof sheet !== 'function') throw new InstalledPluginUiRequiredError('usage');
export default sheet;`;
      }
      if (id === OPTIONAL_HOME_INBOX_ID) return 'export default null;';
      if (id.startsWith(REQUIRED_UI_ID)) {
        const slug = JSON.stringify(id.slice(REQUIRED_UI_ID.length));
        const loader = JSON.stringify(resolve(realpathSync(root), 'src/lib/installedPluginUi.ts'));
        return `import { InstalledPluginUiRequiredError } from ${loader}; throw new InstalledPluginUiRequiredError(${slug});`;
      }
      if (!input) return;
      // Installed AWS still references the ResultsGrid specifier. Keep its read-only
      // component contract while loading the selected Connectors implementation.
      if (strictConnectors && input.target === sqlGrid) return `export { default } from ${JSON.stringify(sqlGridAdapter)};`;
      // Older Home packages still import the original widget specifier.
      if (strictConnectors && input.target === resolve(source, CONNECTORS_UI_EMBEDS.dbDashboardWidget.source)) {
        const widget = JSON.stringify(resolve(source, 'lib/installed-connectors/LegacyDashboardWidget.svelte'));
        return `export { default } from ${widget};`;
      }
      // Keep the old Threads specifiers readable without shipping Git-owned code in the host.
      const threadGit = strictGit && threadGitAdapters.get(input.target);
      if (threadGit) {
        const adapter = JSON.stringify(threadGit.module);
        return threadGit.key === 'gitPush'
          ? `export { runPush } from ${adapter};`
          : `export { default } from ${adapter};`;
      }
      if (strictHome && input.target === resolve(source, HOME_INBOX_SOURCE)) {
        // Compiled MCP packages still import the original Home component specifier.
        const link = JSON.stringify(resolve(source, 'lib/home/InstalledNeedsYouLink.svelte'));
        return `export { default } from ${link};`;
      }
      if (input.target === resolve(source, VAULT_STORE_SOURCE)) {
        const port = JSON.stringify(resolve(source, 'lib/vaultStorePort.ts'));
        // Existing packages import the shared store only when the user opens
        // a vault picker or sends a note to the Vault pane.
        return `import { loadVaultStore } from ${port}; export const vault = await loadVaultStore();`;
      }
      if (process.env.OTTO_WAILS_SHELL === '1') {
        const tauriPeer = tauriPeerFacadeSource(input.target);
        if (tauriPeer) return tauriPeer;
      }
      const target = JSON.stringify(input.target);
      // Svelte components are default exports. Peer runtimes and host stores
      // use named exports, including compiler internals shared with the shell.
      const hasDefault = input.target.endsWith('.svelte') || input.target.endsWith('.webp?url') || input.target === 'dompurify' || input.target === 'qrcode';
      return `import ${target}; export * from ${target};${hasDefault ? `export { default } from ${target};` : ''}`;
    },
    generateBundle: {
      order: 'post',
      handler(_options, bundle) {
        if (!manifests.size) return;
        if (strictEntries.size || requireThreads) {
          for (const chunk of Object.values(bundle)) {
            if (chunk.type !== 'chunk') continue;
            const retained = chunk.moduleIds.find((id) => {
              const file = id.split('?')[0];
              return (requireThreads && (file === threadSettings || file === threadDetails
                || file === threadFamilies || agentsRuntimeTargets.has(file)))
                || strictEntries.has(file)
                || (strictGit && file.startsWith(gitSources))
                || (strictHome && file.startsWith(homeSourcePrefix))
                || (strictUsage && file.startsWith(usageSourcePrefix) && !sharedUsageSources.has(file))
                || (strictRooms && file.startsWith(roomsSourcePrefix) && !sharedRoomSources.has(file))
                || (strictMcp && file.startsWith(mcpSourcePrefix))
                || (strictCi && file.startsWith(ciSourcePrefix))
                || (strictBrowser && (file.startsWith(browserSourcePrefix) || browserEmbedSources.has(file)))
                || (strictAws && file.startsWith(awsSourcePrefix))
                || (strictInsights && file.startsWith(insightsSourcePrefix))
                || (strictSkillsLab && file.startsWith(skillsLabSourcePrefix))
                || (strictContainers && file.startsWith(containersSourcePrefix))
                || (strictKubernetes && file.startsWith(kubernetesSourcePrefix) && !sharedKubernetesSources.has(file))
                || (strictAgents && file === agentSession);
            });
            if (retained) this.error(`Strict installed UI still emitted a native entry: ${retained}`);
          }
        }
        const scopes: Record<string, Record<string, string>> = {};
        const abi: InstalledUiHostAbi = { schema: requiredEmbeds.size ? 2 : 1, plugins: {} };
        for (const [slug, manifest] of manifests) {
          const imports: Record<string, string> = {};
          const hostInputs: Record<string, string | null> = {};
          const styles = new Set<string>();
          const visited = new Set<string>();
          const collectCss = (file: string) => {
            if (visited.has(file)) return;
            visited.add(file);
            const chunk = bundle[file];
            if (chunk?.type !== 'chunk') return;
            for (const dependency of chunk.imports) collectCss(dependency);
            const metadata = (chunk as typeof chunk & { viteMetadata?: { importedCss: Set<string> } }).viteMetadata;
            for (const css of metadata?.importedCss ?? []) styles.add(`/${css}`);
          };
          for (const specifier of new Set(manifest.hostModules)) {
            const file = this.getFileName(inputs.get(INSTALLED_PLUGIN_ABI_FACADE_ID + facadeKey(specifier))!.ref);
            imports[specifier] = `/${file}`;
            hostInputs[specifier] = manifest.source.hostInputs[specifier];
            collectCss(file);
          }
          scopes[`/first-party-plugins/${slug}/`] = imports;
          const { npmLockSha256, designInputs, designSdk: packageDesignSdk } = manifest.source;
          abi.plugins[slug] = {
            schema: 1, npmLockSha256, designSdk: designSdk.version,
            designInputs: packageDesignSdk === undefined ? designInputs : designSdk.legacyDesignInputs,
            hostInputs, styles: [...styles],
            requiredEmbeds: requiredEmbeds.get(slug),
          };
        }
        const importMap = JSON.stringify({ scopes });
        const hostAbi = JSON.stringify(abi);
        this.emitFile({ type: 'asset', fileName: 'otto-installed-plugin-import-map.json', source: importMap });
        this.emitFile({ type: 'asset', fileName: 'assets/otto-installed-plugin-abi.json', source: hostAbi });
        if (emitAudit) {
          audit = {
            manifests: Object.fromEntries(manifestDigests), imports: hashBytes(importMap), abi: hashBytes(hostAbi),
            excluded: Object.fromEntries([...strictEntries].map(([file, entries]) => [
              auditModule(file), [...entries.values()].map(({ replacement }) => auditModule(replacement)),
            ])),
            threads: requireThreads,
            threadGateSources: requireThreads ? Object.fromEntries([
              'lib/installedPluginUi.ts', 'shell/installedThreads.ts', 'shell/pages.svelte.ts',
            ].map((file) => [file, digest(resolve(source, file))])) : {},
            styles: Object.values(bundle).flatMap((asset) => asset.type === 'asset' && asset.fileName.endsWith('.css')
              ? [asset.fileName] : []),
            modules: Object.fromEntries(Object.values(bundle).flatMap((chunk) => chunk.type === 'chunk'
              ? [[chunk.fileName, [...new Set(chunk.moduleIds.map(auditModule))].sort()]] : [])),
          };
          if (requireThreads && Object.values(audit.modules).flat().some((id) =>
            id.split('?')[0] === 'src/modules/threads/ThreadsPage.svelte'
              || id.split('?')[0] === `src/${THREAD_USAGE_EMBED.source}`
              || id.split('?')[0] === `src/${THREAD_SETTINGS_EMBED.source}`)) {
            this.error('Strict Threads emit audit found a native Threads component.');
          }
        }
      },
    },
    writeBundle: {
      order: 'post',
      handler(options) {
        if (!audit || !options.dir) return;
        // Use the final emitted bytes, after any other output hooks have run.
        const chunks = Object.fromEntries(Object.entries(audit.modules).map(([file, modules]) => [
          file, { modules, sha256: digest(resolve(options.dir!, file)) },
        ]));
        const manifest = digest(resolve(options.dir, '.vite/manifest.json'));
        const styles = Object.fromEntries(audit.styles.map((file) => [file, digest(resolve(options.dir!, file))]));
        writeFileSync(resolve(options.dir, '.vite/otto-strict-ui-audit.json'), JSON.stringify({
          schema: 1, viteManifest: manifest, ...audit, modules: undefined, chunks, styles,
        }));
      },
    },
  };
}
