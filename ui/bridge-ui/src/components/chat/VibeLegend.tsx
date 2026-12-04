import { VIBES, VIBE_GLYPH, VIBE_LABEL, VIBE_MEANING } from './vibes'
import styles from './Chat.module.css'

/** What the colors and glyphs on the bar beside an agent's answer mean.
 *
 *  A section of the session's details: the header's ⋯ dropdown on a desktop, the chrome
 *  sheet on a phone, where the header is not drawn. It used to float in the corner of
 *  the Turns pane behind a toggle of its own, over the text it explained. The scheme is
 *  the same in every turn of every session, so it is read once or twice, and that is
 *  what the dropdown holds.
 *
 *  Drawn only while the transcript draws its marks: the plain-text lens shows the source
 *  verbatim, and a legend there would explain something not on screen. The caller
 *  decides that, since it holds the lens. */
export default function VibeLegendSection() {
  return (
    <div className={styles.detailsSection}>
      <span className={styles.detailsSectionLabel}>Marks beside a reply</span>
      <dl className={styles.vibeLegend}>
        {VIBES.map((vibe) => (
          <div key={vibe} className={styles.vibeLegendRow} data-vibe={vibe}>
            {/* The glyph is the same character the transcript draws, taken from the same
                record — a legend that hard-coded its own copy could drift from the
                thing it explains. */}
            <dt className={styles.vibeLegendTerm}>
              <span aria-hidden="true">{VIBE_GLYPH[vibe]}</span> {VIBE_LABEL[vibe]}
            </dt>
            <dd className={styles.vibeLegendMeaning}>{VIBE_MEANING[vibe]}</dd>
          </div>
        ))}
      </dl>
    </div>
  )
}
