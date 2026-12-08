// Contract source: pinned Go desktop nativebridge/bootstrap.js and context.go.
// These are the only native methods used by the Wails pre-App barrier.
const continuityCommands = new Set([
  'continuity_status', 'continuity_begin', 'continuity_assert',
  'continuity_data_ready', 'continuity_commit', 'continuity_abort',
]);

let ownedDocument: Readonly<{ apiOrigin: string; label: string }> | undefined;

export function getOwnedWailsApiOrigin(): string {
  if (!ownedDocument) throw new Error('Native API origin is unavailable; configure the owned Go daemon endpoint.');
  return ownedDocument.apiOrigin;
}

export function getOwnedWailsWindowId(): string {
  if (!ownedDocument) throw new Error('Native caller context is unavailable');
  return ownedDocument.label;
}

// Match the Go registry's uint32 window IDs and ordinary main role.
function ordinaryWindowLabel(value: unknown): value is string {
  if (value === 'main') return true;
  if (typeof value !== 'string') return false;
  const number = /^w([0-9]+)$/.exec(value);
  return number !== null && number[0] === value &&
    Number(number[1]) >= 2 && Number(number[1]) <= 0xffffffff;
}

interface WailsBootDocument {
  location: Pick<Location, 'protocol' | 'origin'>;
  top: unknown;
  __OTTO_NATIVE__?: {
    ready?: () => Promise<void>;
    context?: () => Promise<unknown>;
    invoke?: (command: string, args: object) => Promise<unknown>;
    listen?: (name: string, callback: (payload: unknown) => void) => () => void;
  };
}

export async function readOwnedWailsContext(scope: WailsBootDocument) {
  if (scope.top !== scope || scope.location.protocol !== 'wails:' || scope.location.origin !== 'wails://wails') {
    throw new Error('Native origin is not authorized');
  }
  const bridge = scope.__OTTO_NATIVE__;
  if (!bridge || typeof bridge.ready !== 'function' || typeof bridge.invoke !== 'function' || typeof bridge.listen !== 'function') {
    throw new Error('Native bridge is unavailable for this asset document.');
  }
  await bridge.ready();
  if (typeof bridge.context !== 'function') throw new Error('Native caller context is unavailable');
  const value = await bridge.context();
  if (value === null || typeof value !== 'object' ||
      !('label' in value) || !ordinaryWindowLabel(value.label) || !('owner' in value) || value.owner !== null) {
    throw new Error('Invalid native caller context');
  }
  if (!('apiOrigin' in value) || typeof value.apiOrigin !== 'string') {
    throw new Error('Native API origin is unavailable; configure the owned Go daemon endpoint.');
  }
  const port = /^http:\/\/127\.0\.0\.1:([1-9][0-9]{0,4})$/.exec(value.apiOrigin);
  if (port === null || port[0] !== value.apiOrigin || Number(port[1]) > 65535) throw new Error('Invalid native API origin');
  const apiOrigin = value.apiOrigin;
  const label = value.label;
  const invoke = bridge.invoke.bind(bridge);
  if (label !== 'main') {
    const registry = await invoke('windows_registry', {});
    if (!Array.isArray(registry) || !registry.every(ordinaryWindowLabel) ||
        new Set(registry).size !== registry.length || !registry.includes('main') || !registry.includes(label)) {
      throw new Error('Invalid native caller context');
    }
  }
  return Object.freeze({
    apiOrigin,
    label,
    publishDocument(): void {
      if (ownedDocument && ownedDocument.apiOrigin !== apiOrigin) throw new Error('Invalid native API origin');
      if (ownedDocument && ownedDocument.label !== label) throw new Error('Invalid native caller context');
      ownedDocument = Object.freeze({ apiOrigin, label });
    },
    async invokeContinuity(command: string, args?: object): Promise<unknown> {
      if (!continuityCommands.has(command)) throw new Error(`Unknown native builtin command: ${command}`);
      if (label !== 'main' && command !== 'continuity_status') throw new Error('native caller is not authorized');
      return invoke(command, args ?? {});
    },
  });
}
