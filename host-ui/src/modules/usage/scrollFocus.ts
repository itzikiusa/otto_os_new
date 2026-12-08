// Focus-on-overflow Svelte action (shared by Diagnostics and Report tables):
// makes a scroll container keyboard-focusable only when content overflows,
// so keyboard users can scroll without adding empty tab stops.
export function scrollFocus(node: HTMLElement): { destroy: () => void } {
  const update = () => {
    if (node.scrollWidth > node.clientWidth + 1 || node.scrollHeight > node.clientHeight + 1) node.tabIndex = 0;
    else node.removeAttribute('tabindex');
  };
  update();
  if (typeof ResizeObserver === 'undefined') {
    return { destroy: () => {} };
  }
  const observer = new ResizeObserver(update);
  observer.observe(node);
  if (node.firstElementChild) observer.observe(node.firstElementChild);
  return { destroy: () => observer.disconnect() };
}
