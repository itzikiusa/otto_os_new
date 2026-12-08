import { readOwnedWailsContext } from '../wails-native.ts';
import { adoptSelectedContinuity } from './preApp.ts';

export async function bootstrapWailsWindow(scope: Parameters<typeof readOwnedWailsContext>[0]) {
  const runtime = await readOwnedWailsContext(scope);
  // The native host stalls restored secondary status calls until main has
  // committed its lease. Only main may submit the import and readback.
  const outcome = await adoptSelectedContinuity(runtime.invokeContinuity, undefined, runtime.label === 'main');
  if (outcome.state === 'ready') runtime.publishDocument();
  return outcome;
}
