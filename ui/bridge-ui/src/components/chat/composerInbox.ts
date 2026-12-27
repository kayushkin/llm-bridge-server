import { createContext, useContext } from 'react'

/**
 * Puts files and words in the message box of the chat this is drawn in.
 *
 * The picture viewer sits inside the transcript and the file viewer beside it; the
 * message box is a sibling of both. The chat pane provides this, and it is null where
 * there is no box to put anything in: a subagent's thread, a connected server's thread,
 * or a message in an inbox. Nothing is sent until the person sends it.
 */
export type AttachToComposer = (files: readonly File[], text: string) => void

export const AttachToComposerContext = createContext<AttachToComposer | null>(null)

export function useAttachToComposer(): AttachToComposer | null {
  return useContext(AttachToComposerContext)
}
