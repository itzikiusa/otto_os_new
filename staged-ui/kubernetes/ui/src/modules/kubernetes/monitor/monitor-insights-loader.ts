// The Insights tab loads markdown and the shared watchdog UI on first open.
export async function loadMonitorInsights() {
  const { registerKubernetesWatchdogUi } = await import('../../../shell/kubernetesMonitorInsights');
  registerKubernetesWatchdogUi();
  return import('./MonitorInsights.svelte');
}
