import type { JSX } from 'react'
import type { ProjectTreeRow } from '../../projects'

/** Every project as the options of a select that files a chat, in tree order.
 *  An area takes no chats, so it is drawn as a heading that cannot be picked. */
export function ProjectOptions({ rows }: { rows: readonly ProjectTreeRow[] }): JSX.Element {
  return (
    <>
      {rows.map(({ project, depth }) => (
        <option key={project.id} value={project.id} disabled={!project.takes_chats}>
          {'\u00a0\u00a0'.repeat(depth)}
          {project.name}
        </option>
      ))}
    </>
  )
}
