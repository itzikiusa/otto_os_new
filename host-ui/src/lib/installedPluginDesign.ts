import designSdk from './design-sdk.json' with { type: 'json' };

export { designSdk };

interface DesignReceipt {
  designSdk?: number;
  designInputs: Record<string, string>;
}

const designFiles = Object.keys(designSdk.legacyDesignInputs);
const sha256 = /^[0-9a-f]{64}$/;

function sameInputs(left: DesignReceipt['designInputs'], right: DesignReceipt['designInputs']) {
  return !!left && !!right && Object.keys(left).length === Object.keys(right).length
    && Object.entries(right).every(([file, hash]) => Object.hasOwn(left, file) && left[file] === hash);
}

/** v1 allows cosmetic CSS changes that retain the names and semantics of
 * shared tokens, utilities and selectors. Removing or redefining those hooks
 * requires a new contract version. JS, slots, assets and peers are checked separately.
 */
export function matchesDesignSdk(source: DesignReceipt, host: DesignReceipt, reviewedLegacyInputs?: DesignReceipt['designInputs']): boolean {
  if (host.designSdk === undefined) {
    return source.designSdk === undefined && sameInputs(source.designInputs, host.designInputs);
  }
  if (host.designSdk !== designSdk.version) return false;
  if (source.designSdk === undefined) {
    return sameInputs(source.designInputs, host.designInputs)
      || (!!reviewedLegacyInputs && sameInputs(source.designInputs, reviewedLegacyInputs));
  }
  return source.designSdk === designSdk.version && !!source.designInputs
    && Object.keys(source.designInputs).length === designFiles.length
    && designFiles.every((file) => Object.hasOwn(source.designInputs, file)
      && typeof source.designInputs[file] === 'string' && sha256.test(source.designInputs[file]));
}
