/** Whether a click on a link asks the browser for a new tab, a new window or a
 *  download, and so must be left to it. A middle click never gets this far: the
 *  browser sends it as `auxclick`, not `click`. */
export function asksForANewTabOrWindow(event: { ctrlKey: boolean; metaKey: boolean; shiftKey: boolean; altKey: boolean }): boolean {
  return event.ctrlKey || event.metaKey || event.shiftKey || event.altKey
}
