import styles from './Chat.module.css'

interface LensChipProps {
  /** Whether the pane draws its raw audit view (duplicates, source, eventId). */
  raw: boolean
  setRaw: (raw: boolean) => void
  /** True while the Turns pane is hidden: raw is a mode of that pane, so with it closed
   *  the half would set a flag nothing draws. Greyed out where it is rather than
   *  removed, so it is found again in the same place. */
  rawDisabled: boolean
  /** Whether prose renders as markdown or as the plain source. */
  markdown: boolean
  setMarkdown: (markdown: boolean) => void
}

/** How the Turns pane draws its text, as one joined chip at the top of the header's ⋯
 *  menu: the left half flips markdown and plain text, the right half turns the raw audit
 *  view on and off. It sat on the header row beside the view tabs until the row was
 *  made to stay one line at every width; it is set rarely, so it went behind the menu.
 *
 *  The two halves stay separate buttons because they are different kinds of choice:
 *  markdown is a saved preference (`threadPersistence.ts`), raw is a look you take and
 *  is forgotten on reload (see the note on `raw` in BridgeChat).
 *
 *  ⚠️ The names are what the e2e specs and screen readers find: the markdown half keeps
 *  class `bc-turns-md-toggle` and the labels "Rendering markdown" / "Rendering plain
 *  text"; the raw half is named "Raw". */
export default function LensChip({ raw, setRaw, rawDisabled, markdown, setMarkdown }: LensChipProps) {
  return (
    <span className={styles.lensChip} role="group" aria-label="How the text is drawn">
      <button
        type="button"
        className={`bc-turns-md-toggle ${styles.lensHalf}`}
        onClick={() => setMarkdown(!markdown)}
        aria-pressed={markdown}
        aria-label={markdown ? 'Rendering markdown' : 'Rendering plain text'}
        title={markdown ? 'Rendering markdown — click for plain text' : 'Plain text — click for markdown'}
      >
        {markdown ? 'Markdown' : 'Plain text'}
      </button>
      <button
        type="button"
        className={styles.lensHalf}
        onClick={() => setRaw(!raw)}
        aria-pressed={raw}
        aria-label="Raw"
        disabled={rawDisabled}
        title={
          rawDisabled
            ? 'Raw needs the Turns pane — show it first'
            : raw
            ? 'Raw view — every entry incl. duplicates, with source + eventId. Click for the collapsed view'
            : 'Collapsed view — duplicates hidden. Click for raw: every entry, with source + eventId'
        }
      >
        Raw
      </button>
    </span>
  )
}
