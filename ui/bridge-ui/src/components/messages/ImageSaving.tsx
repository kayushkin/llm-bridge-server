import { useCallback, useEffect, useMemo, useState } from 'react'
import type { ImageSavingChoice, RoomImageSaving, WithheldImage } from '@kayushkin/multichat-types'
import type { MultichatConversation } from '../../types-multichat'
import {
  approveWithheldImagePath, GOOGLE_MESSAGES_WEB_PLATFORM, IMAGE_SAVING_SETTINGS_PATH, imageSavingChoices, imageSavingEffect,
  roomImageSavingPath, withheldImageOffer, withheldImagesByNotice,
} from '../../imageSaving'
import { errorText, useMultichat } from './useMultichat'
import styles from './Messages.module.css'

const IMAGE_SAVING_POLL_MS = 5_000

/** The images withheld from the Google Messages rooms among these, by the
 *  event id of the notice standing for each, and the approval of one. */
export function useWithheldImages(conversations: readonly MultichatConversation[]): {
  withheld: Map<string, WithheldImage>
  error: string | null
  approve: (image: WithheldImage) => Promise<string | null>
} {
  const { read, write } = useMultichat()
  const [savings, setSavings] = useState<RoomImageSaving[]>([])
  const [error, setError] = useState<string | null>(null)
  const roomKey = conversations.filter(conversation => conversation.platform === GOOGLE_MESSAGES_WEB_PLATFORM)
    .map(conversation => conversation.room_id).join(' ')

  const refresh = useCallback(async () => {
    const roomIDs = roomKey ? roomKey.split(' ') : []
    setSavings(await Promise.all(roomIDs.map(roomID => read<RoomImageSaving>(roomImageSavingPath(roomID)))))
    setError(null)
  }, [read, roomKey])

  useEffect(() => {
    if (!roomKey) return
    const poll = () => { refresh().catch(err => setError(errorText(err))) }
    poll()
    const timer = window.setInterval(poll, IMAGE_SAVING_POLL_MS)
    return () => window.clearInterval(timer)
  }, [refresh, roomKey])

  const approve = useCallback(async (image: WithheldImage) => {
    const result = await write<WithheldImage>('POST', approveWithheldImagePath(image))
    if (!result.ok) return result.error
    try {
      await refresh()
      return null
    } catch (err) {
      return errorText(err)
    }
  }, [write, refresh])

  return { withheld: useMemo(() => withheldImagesByNotice(savings), [savings]), error, approve }
}

/** Under the notice for an image that was not saved: the button that saves
 *  this one, or how that went. */
export function WithheldImageOffer({ image, approve }: {
  image: WithheldImage
  approve: (image: WithheldImage) => Promise<string | null>
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { note, button } = withheldImageOffer(image)
  const press = async () => {
    setBusy(true)
    setError(await approve(image))
    setBusy(false)
  }
  return (
    <div className={styles.buttonChips} data-withheld-image={image.withheld_image_id} data-state={image.state}>
      {button && <button type="button" className={styles.olderButton} disabled={busy} onClick={() => { void press() }}>{button}</button>}
      {note && <span className={styles.muted}>{note}</span>}
      {error && <pre className={styles.error}>{error}</pre>}
    </div>
  )
}

/** Whether the open Google Messages chat's images are saved, and what the
 *  chats left on the default do. Nothing for a room on another app. */
export function ImageSavingEditor({ conversation }: { conversation: MultichatConversation }) {
  const { read, write } = useMultichat()
  const roomID = conversation.room_id
  const applies = conversation.platform === GOOGLE_MESSAGES_WEB_PLATFORM
  const [saving, setSaving] = useState<RoomImageSaving | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!applies) return
    let canceled = false
    setSaving(null)
    read<RoomImageSaving>(roomImageSavingPath(roomID))
      .then(next => { if (!canceled) { setSaving(next); setError(null) } })
      .catch(err => { if (!canceled) setError(errorText(err)) })
    return () => { canceled = true }
  }, [read, roomID, applies])

  /** A write, then the room's choice read back, since the default changes what it comes to. */
  const save = async (path: string, body: unknown) => {
    setBusy(true)
    const result = await write<unknown>('PUT', path, body)
    try {
      if (!result.ok) throw new Error(result.error)
      setSaving(await read<RoomImageSaving>(roomImageSavingPath(roomID)))
      setError(null)
    } catch (err) {
      setError(errorText(err))
    }
    setBusy(false)
  }

  if (!applies) return null
  return (
    <div className={styles.threadTags} data-image-saving={roomID}>
      <span className={styles.muted}>Images</span>
      {saving && (
        <>
          <select className={styles.tagSelect} value={saving.choice} disabled={busy} aria-label="Images in this chat"
            onChange={event => { void save(roomImageSavingPath(roomID), { choice: event.target.value as ImageSavingChoice }) }}>
            {imageSavingChoices(saving.save_images_by_default).map(({ choice, label }) => <option key={choice} value={choice}>{label}</option>)}
          </select>
          <span className={styles.muted}>{imageSavingEffect(saving)}</span>
          <label className={styles.check}>
            <input type="checkbox" checked={saving.save_images_by_default} disabled={busy}
              onChange={event => { void save(IMAGE_SAVING_SETTINGS_PATH, { save_images_by_default: event.target.checked }) }} /> Save images in every text chat left on Default
          </label>
        </>
      )}
      {error && <pre className={styles.error}>{error}</pre>}
    </div>
  )
}
