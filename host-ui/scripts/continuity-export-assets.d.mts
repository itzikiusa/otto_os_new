import type { Plugin } from 'vite';

export interface ContinuityExportAssetFile {
  path: string;
  sha256: string;
  bytes: number;
}

export interface ContinuityExportAssetManifest {
  version: 1;
  module: string;
  files: [ContinuityExportAssetFile, ContinuityExportAssetFile];
  source_sha256: {
    'ui/src/lib/continuity/nativeExportEntry.ts': string;
    'ui/src/lib/continuity/indexedDB.ts': string;
  };
}

export interface ContinuityExportEmitResult {
  exportDir: string;
  manifestPath: string;
  manifestSha256: string;
  manifest: ContinuityExportAssetManifest;
  modulePath: string;
  indexPath: string;
}

export function continuityExportAssets(): Plugin;
export function emitContinuityExportAssets(options: {
  uiDir?: string;
  outDir: string;
}): Promise<ContinuityExportEmitResult>;
export function verifyContinuityExportAssets(
  exportDir: string,
  options?: { uiDir?: string },
): ContinuityExportEmitResult;
