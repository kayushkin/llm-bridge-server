import { questionTrayViewFromStored, type QuestionTrayView } from '../../questionTray'
import { chatKey } from './storageKeys'

// The two choices the answer tray remembers in this browser: whether a click on
// a choice only picks ("Pick first, send with the button"), and whether several
// questions show all at once or one at a time. Both are habits of the person,
// not facts about a session, so they are kept once and apply to every chat.
//
// The keys were first written under the `chat:` prefix, so there is no row
// under the page's old prefix to carry over (`storageKeys.ts`).

const PICK_FIRST_KEY = chatKey('question-tray-pick-first')
const VIEW_KEY = chatKey('question-tray-view')

function storage(): Storage | null {
  try {
    if (typeof window === 'undefined') return null
    return window.localStorage ?? null
  } catch {
    return null
  }
}

function read(key: string): string | null {
  try {
    return storage()?.getItem(key) ?? null
  } catch {
    return null
  }
}

function write(key: string, value: string): void {
  try {
    storage()?.setItem(key, value)
  } catch {
    // A browser that refuses the write still has the choice for this page load.
  }
}

/** Whether a click on a choice only picks. Off until the person ticks it. */
export function loadPickFirst(): boolean {
  return read(PICK_FIRST_KEY) === 'true'
}

export function savePickFirst(pickFirst: boolean): void {
  write(PICK_FIRST_KEY, pickFirst ? 'true' : 'false')
}

export function loadQuestionTrayView(): QuestionTrayView {
  return questionTrayViewFromStored(read(VIEW_KEY))
}

export function saveQuestionTrayView(view: QuestionTrayView): void {
  write(VIEW_KEY, view)
}
