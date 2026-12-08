// Shared with the lazy telemetry runtime. Only a static route key crosses this boundary.
export let mountedPage: string | null = null;
let notify: (() => void) | undefined;

export function publishMountedPage(page: string | null): void {
  mountedPage = page;
  if (page) notify?.();
}

export function onMountedPage(fn: () => void): void {
  notify = fn;
}
