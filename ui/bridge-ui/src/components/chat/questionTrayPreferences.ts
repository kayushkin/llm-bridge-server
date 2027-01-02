import { questionTrayViewFromStored, type QuestionTrayView } from '../../questionTray'
import {
  parseQuestionTrayChoicesBySession,
  questionTrayChoicesOfSession,
  withQuestionTrayChoice,
  type QuestionTrayChoices,
} from '../../questionTrayChoicesBySession'
import { parseTrayRooms, withTrayRoom } from '../../trayRoom'
import { chatKey } from './storageKeys'

// What the answer tray remembers in this browser, of three kinds.
//
// Two habits of the person, kept once and applied to every chat: whether a
// click on a choice only picks ("Pick first, send with the button"), and
// whether several questions show all at once or one at a time.
//
// And what the person did with each chat's own tray, kept per chat: whether
// they showed or hid it, and which of its sections they folded or opened
// (`questionTrayChoicesBySession.ts`). That is a fact about one chat, so a
// tray opened in one chat stays hidden in the next.
//
// And how tall each chat's tray last was, so its room is held while it loads (`trayRoom.ts`).
//
// Kept in the browser, like every other fold in the chat, and not on the
// server: a chat first seen on another device starts with its tray hidden,
// which is how every tray starts, so the only thing that does not follow a
// person between devices is a Show they pressed on the other one.
//
// The keys were first written under the `chat:` prefix, so there is no row
// under the page's old prefix to carry over (`storageKeys.ts`).

const PICK_FIRST_KEY = chatKey('question-tray-pick-first')
const VIEW_KEY = chatKey('question-tray-view')
const CHOICES_BY_SESSION_KEY = chatKey('question-tray-choices-by-session')
const ROOMS_KEY = chatKey('question-tray-rooms')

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

/** What the person did with this chat's tray, as last saved. Nothing, for a
 *  chat whose tray they never touched. */
export function loadQuestionTrayChoicesOfSession(sessionId: string): QuestionTrayChoices {
  return questionTrayChoicesOfSession(parseQuestionTrayChoicesBySession(read(CHOICES_BY_SESSION_KEY)), sessionId)
}

/** Saves one click on this chat's tray. The stored list is read again at the
 *  moment of the write, not taken from a copy held since the page loaded, so
 *  a click in another tab on another chat's tray is not written over. */
export function saveQuestionTrayChoiceOfSession(sessionId: string, change: QuestionTrayChoices): void {
  const stored = parseQuestionTrayChoicesBySession(read(CHOICES_BY_SESSION_KEY))
  write(CHOICES_BY_SESSION_KEY, JSON.stringify(withQuestionTrayChoice(stored, sessionId, change)))
}

/** How tall the chat's tray last was, 0 when it had none, null for a chat not opened here. */
export function loadTrayHeightOfSession(sessionId: string): number | null {
  return parseTrayRooms(read(ROOMS_KEY)).find((room) => room.sessionId === sessionId)?.heightPixels ?? null
}

export function saveTrayHeightOfSession(sessionId: string, heightPixels: number): void {
  write(ROOMS_KEY, JSON.stringify(withTrayRoom(parseTrayRooms(read(ROOMS_KEY)), { sessionId, heightPixels })))
}
