import { describe, expect, it } from 'vitest'
import type { RoomImageSaving, WithheldImage } from '@kayushkin/multichat-types'
import {
  approveWithheldImagePath, IMAGE_SAVING_ROUTES_CALLED, imageSavingChoices, imageSavingEffect, roomImageSavingPath,
  withheldImageOffer, withheldImagesByNotice,
} from '../src/imageSaving'
import { MULTICHAT_ROUTES_CALLED } from '../src/multichatMessages'

const image = (over: Partial<WithheldImage> = {}): WithheldImage => ({
  withheld_image_id: 7, conversation_id: 'c', message_id: 'm1', part_index: 0, room_id: '!a:chat.example',
  placeholder_event_id: '$notice', sender_user_id: '@gmessagesweb_x:chat.example', timestamp_ms: 1, state: 'withheld', error: '', ...over,
})
const saving = (over: Partial<RoomImageSaving> = {}): RoomImageSaving => ({
  room_id: '!a:chat.example', choice: 'ask', saves_images: false, save_images_by_default: true, withheld_images: [image()], ...over,
})

describe('which images are saved', () => {
  it('names routes the host must forward', () => {
    expect(roomImageSavingPath('!a:chat.example')).toBe('/conversations/!a%3Achat.example/image-saving')
    expect(approveWithheldImagePath(image())).toBe('/google-messages/withheld-images/7/approve')
    for (const route of IMAGE_SAVING_ROUTES_CALLED) expect(MULTICHAT_ROUTES_CALLED).toContain(route)
  })

  it('says what the default comes to, in the menu and beside it', () => {
    expect(imageSavingChoices(true)[0].label).toContain('save them')
    expect(imageSavingChoices(false)[0].label).toContain('ask me first')
    expect(imageSavingEffect(saving())).toContain('not saved')
    expect(imageSavingEffect(saving({ saves_images: true }))).toContain('saved as they arrive')
  })

  it('finds the image a notice stands for, across rooms', () => {
    const other = saving({ room_id: '!b:chat.example', withheld_images: [image({ withheld_image_id: 8, placeholder_event_id: '$other' })] })
    const byNotice = withheldImagesByNotice([saving(), other])
    expect(byNotice.get('$notice')?.withheld_image_id).toBe(7)
    expect(byNotice.get('$other')?.withheld_image_id).toBe(8)
  })

  it('offers a button while pressing it does something, and says why one failed', () => {
    expect(withheldImageOffer(image())).toEqual({ note: null, button: 'Save image' })
    expect(withheldImageOffer(image({ state: 'approved' })).button).toBeNull()
    const failed = withheldImageOffer(image({ state: 'failed', error: 'the page no longer shows the message' }))
    expect(failed.button).toBe('Try again')
    expect(failed.note).toContain('no longer shows')
  })
})
