import { useCallback, useEffect, useRef, useState, type RefObject } from 'react'
import { useChatContext, type MessageQueue, type QueueChange } from '@kayushkin/chat-core'
import ReactMarkdown from 'react-markdown'
import { useChangesOnceKnown } from '../../useChangesOnceKnown'
import { LineIcon } from './LineIcon'

export type SendAction = 'send' | 'queue' | 'fork' | 'side'

export const sideCommand = /^\/btw(?:\s|$)/i

function failure(error: unknown) {
  return error instanceof Error ? error.message : String(error)
}

interface SideReply {
  question: string
  pending?: boolean
  answer?: string
  model?: string
  error?: string
}

export function useSideQuestions(sessionId: string | null) {
  const { api } = useChatContext()
  const [replies, setReplies] = useState<Record<string, SideReply>>({})
  const reply = sessionId ? replies[sessionId] : undefined
  function close() {
    if (!sessionId) return
    setReplies(previous => {
      const next = { ...previous }
      delete next[sessionId]
      return next
    })
  }
  function ask(question: string) {
    if (!sessionId || reply?.pending) return
    function show(value: SideReply) {
      if (sessionId) setReplies(previous => ({ ...previous, [sessionId]: value }))
    }
    show({ question, pending: true })
    void api.askOnSide(sessionId, question).then(
      result => show({ question, answer: result.text, model: result.model }),
      error => show({ question, error: failure(error) }),
    )
  }
  const panel = reply && (
    <aside className="bc-side-reply" aria-label="Side question" aria-live="polite">
      <div className="bc-send-heading">
        <strong>/btw</strong><span>{reply.pending ? 'Asking…' : reply.model}</span>
        {!reply.pending && <button type="button" onClick={close} aria-label="Close side answer">×</button>}
      </div>
      <b>{reply.question}</b>
      {reply.error && <p role="alert">{reply.error} <button type="button" onClick={() => ask(reply.question)}>Retry</button></p>}
      {reply.answer && <ReactMarkdown disallowedElements={['img']}>{reply.answer}</ReactMarkdown>}
    </aside>
  )
  return { ask, pending: !!reply?.pending, panel }
}

/** The session's queued messages. Read when the session is opened, when its turn starts or
 *  ends, when the window gets the focus, and every five seconds while there is something to
 *  watch. `running` is undefined until the session's status is known. */
export function useMessageQueue(sessionId: string | null, running: boolean | undefined) {
  const { api } = useChatContext()
  const [record, setRecord] = useState<{ id: string; queue: MessageQueue }>()
  const [problem, setProblem] = useState<string>()
  const [readError, setReadError] = useState<string>()
  const [saving, setSaving] = useState(false)
  const [managing, setManaging] = useState(false)
  const current = useRef(sessionId)
  current.current = sessionId
  const queue = record?.id === sessionId ? record?.queue : undefined

  const accept = useCallback((next: MessageQueue) => {
    if (!sessionId || current.current !== sessionId) return
    setRecord(previous => previous?.id === sessionId && previous.queue.revision > next.revision
      ? previous : { id: sessionId, queue: next })
  }, [sessionId])

  const refresh = useCallback(async () => {
    if (!sessionId) return
    try {
      accept(await api.messageQueue(sessionId))
      if (current.current === sessionId) setReadError(undefined)
    } catch (error) {
      if (current.current === sessionId) setReadError(failure(error))
    }
  }, [sessionId, api, accept])

  useEffect(() => {
    setManaging(false)
    setReadError(undefined)
    setProblem(undefined)
    setSaving(false)
  }, [sessionId])
  const turnChanges = useChangesOnceKnown(sessionId, running)
  useEffect(() => { void refresh() }, [refresh, turnChanges, managing])
  const watching = managing || !!queue?.messages.length
  useEffect(() => {
    window.addEventListener('focus', refresh)
    const timer = watching ? window.setInterval(refresh, 5000) : undefined
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
    }
  }, [refresh, watching])

  async function change(action: QueueChange) {
    if (!sessionId || !queue || saving) return false
    setProblem(undefined)
    setSaving(true)
    try {
      const next = await api.changeMessageQueue(sessionId, queue.revision, action)
      accept(next)
      return true
    } catch (error) {
      if (current.current === sessionId) setProblem(failure(error))
      await refresh()
      return false
    } finally {
      if (current.current === sessionId) setSaving(false)
    }
  }
  return { queue, change, refresh, saving, problem: problem || readError, managing, setManaging }
}

type QueueControls = ReturnType<typeof useMessageQueue>

function QueueDialog({ controls }: { controls: QueueControls }) {
  const { queue, change, problem, saving, setManaging } = controls
  const dialog = useRef<HTMLDialogElement>(null)
  const [edit, setEdit] = useState<{ index: number; text: string; revision: number }>()
  useEffect(() => {
    const element = dialog.current!
    element.showModal()
    return () => element.close()
  }, [])
  if (!queue) return null
  return (
    <dialog ref={dialog} aria-label="Message queue" className="bc-queue-dialog"
      onCancel={() => setManaging(false)} onClick={e => { if (e.target === dialog.current) setManaging(false) }}>
      <div>
        <div className="bc-send-heading">
          <strong>Message queue · {queue.messages.length}</strong>
          <button type="button" aria-label="Close queue" onClick={() => setManaging(false)}>×</button>
        </div>
        <div className="bc-send-heading">
          <span>{queue.paused ? 'Queue paused' : 'One message after each turn'}</span>
          <button type="button" disabled={saving || !!edit} onClick={() => void change({ action: queue.paused ? 'resume' : 'pause' })}>
            {queue.paused ? 'Resume queue' : 'Pause queue'}
          </button>
        </div>
        {(problem || queue.problem) && <p role="alert">{problem || queue.problem}</p>}
        {edit && edit.revision !== queue.revision && <p role="alert">The queue changed. Copy your edit before closing it.</p>}
        {!queue.messages.length && <p>Nothing waiting. Use the arrow beside Send to add a message.</p>}
        {edit && <form onSubmit={async event => {
          event.preventDefault()
          if (edit.revision === queue.revision && await change({ action: 'edit', index: edit.index, message: edit.text })) setEdit(undefined)
        }}>
          <textarea autoFocus aria-label="Edit message" rows={4} value={edit.text} onChange={e => setEdit({ ...edit, text: e.target.value })}/>
          <button type="submit" disabled={saving || !edit.text.trim() || edit.revision !== queue.revision}>Save</button>
          <button type="button" onClick={() => setEdit(undefined)}>Cancel</button>
        </form>}
        {queue.messages.map(({ message }, index) => (
          <section key={index}>
            <div className="bc-send-heading">
              <strong>{index === 0 ? 'Up next' : 'Then · ' + (index + 1)}</strong>
              <button type="button" aria-label="Move up" disabled={!!edit || saving || !index} onClick={() => void change({ action: 'up', index })}>↑</button>
              <button type="button" aria-label="Move down" disabled={!!edit || saving || index === queue.messages.length - 1} onClick={() => void change({ action: 'down', index })}>↓</button>
            </div>
            <p>{message}</p>
            <button type="button" disabled={!!edit || saving} onClick={() => setEdit({ index, text: message, revision: queue.revision })}>Edit</button>
            <button type="button" disabled={!!edit || saving} onClick={() => void change({ action: 'send', index })}>Send now</button>
            <button type="button" disabled={!!edit || saving} onClick={() => void change({ action: 'remove', index })}>Remove</button>
          </section>
        ))}
      </div>
    </dialog>
  )
}

export function SendOptions({ controls, running, disabled, canFork, sideDisabled, onPick, arrow, focusDraft }: {
  arrow: RefObject<HTMLButtonElement | null>
  focusDraft: () => void
  controls: QueueControls
  running: boolean
  disabled: boolean
  canFork: boolean
  sideDisabled: string | null
  onPick: (action: SendAction) => void
}) {
  const [open, setOpen] = useState(false)
  const root = useRef<HTMLDivElement>(null)
  const { queue, managing, setManaging, problem, refresh } = controls
  const count = queue?.messages.length ?? 0
  useEffect(() => {
    if (!open) return
    root.current?.querySelector<HTMLButtonElement>('.bc-send-options button:enabled')?.focus({ preventScroll: true })
    const outside = (event: Event) => { if (!root.current?.contains(event.target as Node)) setOpen(false) }
    document.addEventListener('pointerdown', outside)
    document.addEventListener('focusin', outside)
    return () => {
      document.removeEventListener('pointerdown', outside)
      document.removeEventListener('focusin', outside)
    }
  }, [open])
  function manage() {
    setOpen(false)
    if (queue) setManaging(true)
    void refresh()
  }
  function pick(action: SendAction) {
    setOpen(false)
    onPick(action)
  }
  return (
    <div ref={root} className="bc-send-choices" onKeyDown={event => {
      if (event.key === 'Escape' && open) {
        event.stopPropagation()
        setOpen(false)
        focusDraft()
      }
    }}>
      <button ref={arrow} type="button" className="bc-composer-btn bc-send-arrow" aria-label="Send options"
        aria-keyshortcuts="Alt+ArrowDown" title="Send options (Alt+↓)"
        aria-expanded={open} onClick={() => { setOpen(!open); if (!open) void refresh() }}>
        <svg aria-hidden="true" width="16" height="16" viewBox="0 0 16 16" fill="none"><path d="m3 6 5 5 5-5" stroke="currentColor" strokeWidth="2"/></svg>
      </button>
      {(count > 0 || queue?.paused) && (
        <button className="bc-queue-count" aria-label={'Manage queue, ' + count + (queue?.paused ? ' paused' : ' waiting')} type="button" onClick={manage}>
          {queue?.paused && 'Ⅱ '}{count}
        </button>
      )}
      {open && <div className="bc-send-options" role="group" aria-label="Message actions">
        <button type="button" disabled={disabled} onClick={() => pick('send')}>
          <span aria-hidden="true">↵</span><span><b>{running ? 'Interrupt & send' : 'Send now'}</b><small>{running ? 'Stop this turn and send now' : 'Start a new turn'}</small></span>
        </button>
        <button type="button" disabled={disabled || !queue} onClick={() => pick('queue')}>
          <LineIcon name="timeline"/><span><b>Add to queue</b><small>{queue?.paused ? 'Wait until you resume' : 'Send after this turn'}</small></span>
        </button>
        <button type="button" disabled={disabled || !canFork} onClick={() => pick('fork')}>
          <LineIcon name="git"/><span><b>Fork &amp; send</b><small>{canFork ? 'Continue in a new chat' : 'Fork unavailable in this chat'}</small></span>
        </button>
        <button type="button" disabled={disabled || !!sideDisabled} onClick={() => pick('side')}>
          <LineIcon name="turns"/><span><b>Ask on the side · /btw</b><small>{sideDisabled || 'Use recent context without interrupting'}</small></span>
        </button>
        <button type="button" onClick={manage}>
          <span aria-hidden="true">≡</span><span><b>{queue ? 'Manage queue · ' + count : 'Reload queue'}</b><small>{problem || (queue?.paused ? 'Paused' : 'Edit, reorder or pause')}</small></span>
        </button>
      </div>}
      {managing && queue && <QueueDialog controls={controls}/>}
    </div>
  )
}
