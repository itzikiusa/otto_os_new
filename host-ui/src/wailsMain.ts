import './lib/tokens.css';
import './app.css';
import './wails-titlebar.css';
import {
  prepareContinuityApplication,
  renderContinuityPending, renderContinuityRecovery,
} from './lib/wails-continuity/preApp.ts';
import { bootstrapWailsWindow } from './lib/wails-continuity/bootWindow.ts';

renderContinuityPending();
let continuityReady = false;
try {
  continuityReady = (await bootstrapWailsWindow(window)).state === 'ready';
} catch {
  // Keep native or system errors, paths and records out of the recovery UI.
}
let app: unknown;
if (continuityReady) {
  // This existing cosmetic script reads localStorage. In the Wails document
  // load it only after the adopted storage receipt has been verified.
  await new Promise<void>(resolve => {
    const theme = document.createElement('script');
    theme.src = '/theme-boot.js';
    theme.onload = theme.onerror = () => resolve();
    document.head.append(theme);
  });
  prepareContinuityApplication();
  app = (await import('./main.ts')).default;
} else {
  renderContinuityRecovery({ state: 'blocked', reason: 'continuity_recovery_required' });
}
export default app;
