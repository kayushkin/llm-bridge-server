// Runs in the page's own JavaScript world, before the page's code, so the
// page always believes it is in a background tab without focus. Messages for
// web is expected to mark a conversation read only when it is shown to
// someone, so this is what lets the bridge open a conversation without
// sending a read receipt. Whether the page honours it is measured, not
// assumed: see the repo prompt.
(() => {
  const documentPrototype = Document.prototype;
  Object.defineProperty(documentPrototype, 'visibilityState', { configurable: true, get() { return 'hidden'; } });
  Object.defineProperty(documentPrototype, 'hidden', { configurable: true, get() { return true; } });
  Object.defineProperty(documentPrototype, 'webkitVisibilityState', { configurable: true, get() { return 'hidden'; } });
  Object.defineProperty(documentPrototype, 'webkitHidden', { configurable: true, get() { return true; } });
  documentPrototype.hasFocus = function hasFocus() { return false; };
  // Keep focus and visibility events from reaching the page's own handlers.
  for (const target of [window, document]) {
    for (const type of ['focus', 'focusin', 'visibilitychange', 'webkitvisibilitychange', 'pageshow']) {
      target.addEventListener(type, (event) => { if (event.target === window || event.target === document) event.stopImmediatePropagation(); }, true);
    }
  }
})();
