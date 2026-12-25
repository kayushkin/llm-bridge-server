// Which images from Google Messages are saved: the paths of
// gmessages-web-bridge's routes among multichat's, and the words the
// Conversations page puts on them. The components only fetch and draw.

import { ImageSavingAsk, ImageSavingDefault, ImageSavingSave, WithheldImageStateApproved, WithheldImageStateFailed } from '@kayushkin/multichat-types'
import type { ImageSavingChoice, RoomImageSaving, WithheldImage } from '@kayushkin/multichat-types'

/** The platform whose rooms have the choice: texts read from Google Messages for web. */
export const GOOGLE_MESSAGES_WEB_PLATFORM = 'gmessagesweb'

/** The routes this file's paths name, for the host's proxy allowlist. */
export const IMAGE_SAVING_ROUTES_CALLED: readonly string[] = [
  'GET /conversations/{room_id}/image-saving',
  'PUT /conversations/{room_id}/image-saving',
  'PUT /google-messages/image-saving-settings',
  'POST /google-messages/withheld-images/{withheld_image_id}/approve',
]

export const IMAGE_SAVING_SETTINGS_PATH = '/google-messages/image-saving-settings'

export function roomImageSavingPath(roomID: string): string {
  return `/conversations/${encodeURIComponent(roomID)}/image-saving`
}

export function approveWithheldImagePath(image: WithheldImage): string {
  return `/google-messages/withheld-images/${image.withheld_image_id}/approve`
}

/** The choices for one conversation, in the order the menu lists them. */
export function imageSavingChoices(saveImagesByDefault: boolean): { choice: ImageSavingChoice; label: string }[] {
  return [
    { choice: ImageSavingDefault, label: `Default (${saveImagesByDefault ? 'save them' : 'ask me first'})` },
    { choice: ImageSavingSave, label: 'Save them' },
    { choice: ImageSavingAsk, label: 'Ask me first' },
  ]
}

/** What the choice comes to, in words. */
export function imageSavingEffect(saving: RoomImageSaving): string {
  return saving.saves_images
    ? 'New images here are saved as they arrive.'
    : 'New images here are not saved. Each shows a Save button, and only the ones you press it on are kept.'
}

/** The images of several rooms still waiting, by the notice that stands for each. */
export function withheldImagesByNotice(savings: readonly RoomImageSaving[]): Map<string, WithheldImage> {
  return new Map(savings.flatMap(saving => saving.withheld_images.map(image => [image.placeholder_event_id, image] as const)))
}

/** What stands under an image's notice: the words, and the button's label
 *  while pressing it does something. */
export function withheldImageOffer(image: WithheldImage): { note: string | null; button: string | null } {
  switch (image.state) {
    case WithheldImageStateApproved:
      return { note: 'Saving. It shows here once Google Messages hands it over.', button: null }
    case WithheldImageStateFailed:
      return { note: `Not saved: ${image.error}`, button: 'Try again' }
    default:
      return { note: null, button: 'Save image' }
  }
}
