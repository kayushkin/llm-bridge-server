import type { AnchorHTMLAttributes, JSX, ReactNode, Ref } from 'react'
import { Link, useInRouterContext } from 'react-router-dom'
import { isOffSiteHref } from '../referenceChips'

/**
 * A link to a page: another site's in a new tab, and one of this site's
 * through the router.
 *
 * A path on this site (`/principals?id=…`, `/?session=…`) is written from the
 * root of the host's pages, as reference-store's `page_url`s and this library's
 * routes are. A plain `<a href>` sends it to the root of the origin, which is
 * right for a host that mounts its pages there (dash) and wrong for one that
 * mounts them under a base: llm-bridge-server serves them at `/ui/`, so
 * `/principals` there is its JSON route, not the page. The router adds its
 * basename, so the same path works on both.
 *
 * Outside a router (a chip rendered on its own) there is no basename to add,
 * and the path is used as written.
 */
export function PageLink({
  href,
  linkRef,
  children,
  ...anchorProps
}: {
  href: string
  /** The anchor itself: for a caller that follows the link from a key press,
   *  or that needs the element. */
  linkRef?: Ref<HTMLAnchorElement>
  children?: ReactNode
} & Omit<AnchorHTMLAttributes<HTMLAnchorElement>, 'href' | 'children'>): JSX.Element {
  const inRouter = useInRouterContext()
  if (isOffSiteHref(href)) {
    return <a ref={linkRef} href={href} {...anchorProps} target="_blank" rel="noreferrer">{children}</a>
  }
  if (!inRouter) return <a ref={linkRef} href={href} {...anchorProps}>{children}</a>
  // Link adds the router's base to the address and follows a plain click
  // through the router, unless the caller's onClick prevented it; a middle or
  // Ctrl click is left to the browser, with the whole address.
  return <Link ref={linkRef} {...anchorProps} to={href}>{children}</Link>
}
