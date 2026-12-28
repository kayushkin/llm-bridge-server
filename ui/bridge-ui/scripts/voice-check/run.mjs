// Voice in a real browser, over made-up servers: Chrome's fake microphone plays
// a WAV, the page captures and sends it, and a fake voice server that keeps to
// voice-intake's contract says what it "heard". Nothing real is called.
//
//   PLAYWRIGHT_FROM=<a repo with playwright-core> node scripts/voice-check/run.mjs <folder for screenshots> [scenario…]
//
// Needs chat-core built (`npm run build` in ui/chat-core) and Chrome. Run one
// at a time: the timing is real time.
import { build } from 'esbuild'
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { startServers } from './fakeServers.mjs'
import { wavWithSpeech } from './speechSounds.mjs'

const here = dirname(fileURLToPath(import.meta.url))
const [screenshots, ...chosen] = process.argv.slice(2)
if (!screenshots || !process.env.PLAYWRIGHT_FROM) {
  console.error('usage: PLAYWRIGHT_FROM=<repo with playwright-core> node scripts/voice-check/run.mjs <folder for screenshots> [scenario…]')
  process.exit(2)
}
await mkdir(screenshots, { recursive: true })
const { chromium } = createRequire(resolve(process.env.PLAYWRIGHT_FROM, 'package.json'))('playwright-core')

const problems = []
let scenarioName = ''
const check = (what, holds, detail = '') => {
  console.log(`${holds ? '  ok  ' : ' FAIL '} ${scenarioName}: ${what}${holds || detail === '' ? '' : ` (${detail})`}`)
  if (!holds) problems.push(`${scenarioName}: ${what} ${detail}`)
}
async function until(what, ready, seconds = 20) {
  const deadline = Date.now() + seconds * 1000
  for (;;) {
    const answer = await ready()
    if (answer) return answer
    if (Date.now() > deadline) {
      check(what, false, 'it never came')
      throw new Error(`${scenarioName}: gave up waiting for: ${what}`)
    }
    await new Promise((resolve) => setTimeout(resolve, 40))
  }
}

async function bundledPage() {
  const { outputFiles } = await build({
    entryPoints: [join(here, 'page.tsx')], bundle: true, format: 'esm', splitting: true, outdir: '/assets', write: false,
    jsx: 'automatic', target: 'es2022', logLevel: 'error', define: { 'process.env.NODE_ENV': '"development"' },
    loader: { '.woff': 'file', '.woff2': 'file', '.png': 'file', '.svg': 'file', '.webp': 'file', '.jpg': 'file' },
    alias: { react: resolve(here, '../../node_modules/react'), 'react-dom': resolve(here, '../../node_modules/react-dom') },
  })
  const types = { js: 'text/javascript', css: 'text/css', svg: 'image/svg+xml', woff2: 'font/woff2', woff: 'font/woff', png: 'image/png', webp: 'image/webp', jpg: 'image/jpeg' }
  const assets = new Map(outputFiles.map((file) => [file.path, { type: types[file.path.split('.').pop()] ?? 'application/octet-stream', contents: file.contents }]))
  assets.set('/', {
    type: 'text/html',
    contents: '<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover"><link rel="stylesheet" href="/assets/page.css"><style>*{box-sizing:border-box}html,body,#root{margin:0;height:100%}</style></head><body><div id="root"></div><script type="module" src="/assets/page.js"></script></body></html>',
  })
  return assets
}

/** A speechSynthesis that takes the time a voice would and writes down what it
 *  said: headless Chrome has no voice. */
function speakOnPaper() {
  const said = []
  let playing = null
  const stop = () => {
    if (!playing) return
    clearTimeout(playing.timer)
    playing.record.cutOff = true
    playing = null
  }
  const fake = Object.assign(new EventTarget(), {
    getVoices: () => [
      { voiceURI: 'voice:paper', name: 'Paper', lang: 'en-US', localService: true, default: true },
      { voiceURI: 'voice:papier', name: 'Papier', lang: 'de-DE', localService: true, default: false },
    ],
    speak(utterance) {
      const record = { text: utterance.text, at: Date.now(), cutOff: false, voice: utterance.voice?.voiceURI ?? null, rate: utterance.rate }
      if (utterance.text.trim() !== '') said.push(record)
      const timer = setTimeout(() => {
        playing = null
        utterance.onend?.(new Event('end'))
      }, 120 + utterance.text.length * 55)
      playing = { timer, record }
      setTimeout(() => utterance.onstart?.(new Event('start')), 20)
    },
    cancel: stop,
  })
  Object.defineProperty(window, 'speechSynthesis', { value: fake })
  window.SpeechSynthesisUtterance = class { constructor(text) { this.text = text; this.rate = 1; this.volume = 1; this.voice = null } }
  window.saidAloud = said
}

/** Writes down each status Talk shows, since a short one can come and go
 *  between two looks on a busy machine. */
function noteEachTalkStatus() {
  const shown = []
  new MutationObserver(() => {
    const status = document.querySelector('.bc-talk-strip')?.getAttribute('data-status') ?? 'off'
    if (shown.at(-1)?.status !== status) shown.push({ status, at: Date.now() })
  }).observe(document, { subtree: true, childList: true, attributes: true, attributeFilter: ['data-status'] })
  window.talkStatuses = shown
}

const assets = await bundledPage()
const scratch = await mkdtemp(join(tmpdir(), 'voice-check-'))

const DESKTOP = { viewport: { width: 1280, height: 800 } }
const PHONE = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, deviceScaleFactor: 2 }

/** One browser with its own servers and its own sound. */
async function inBrowser({ seconds = 30, spoken = [], theme = 'light', device = DESKTOP, microphone = 'allowed', address = '/', host = 'localhost' }, scenario) {
  const servers = await startServers(assets)
  const wav = join(scratch, 'microphone.wav')
  await writeFile(wav, wavWithSpeech(seconds, spoken))
  const browser = await chromium.launch({
    executablePath: process.env.CHROME ?? '/usr/bin/google-chrome',
    args: [
      '--autoplay-policy=no-user-gesture-required', `--host-resolver-rules=MAP ${host} 127.0.0.1`,
      ...(microphone === 'missing' ? [] : ['--use-fake-device-for-media-stream', `--use-file-for-fake-audio-capture=${wav}%noloop`]),
      ...(microphone === 'refused' ? [] : ['--use-fake-ui-for-media-stream']),
    ],
  })
  try {
    const context = await browser.newContext(device)
    await context.addInitScript(speakOnPaper)
    await context.addInitScript(noteEachTalkStatus)
    await context.addInitScript((chosenTheme) => localStorage.setItem('voice-check-theme', chosenTheme), theme)
    const page = await context.newPage()
    const pageErrors = []
    page.on('pageerror', (error) => pageErrors.push(String(error)))
    page.on('console', (message) => { if (process.env.VERBOSE && message.type() !== 'debug') console.log('   page:', message.text().slice(0, 300)) })
    const origin = servers.origin.replace('localhost', host)
    await page.goto(`${origin}/?session=br_1${address.replace('/', '')}`, { waitUntil: 'domcontentloaded', timeout: 60_000 })
    const box = page.locator('.bc-composer-input')
    await box.waitFor({ timeout: 60_000 })
    await until('the chat connects', async () => (await box.getAttribute('placeholder')) === 'Send a message...')
    await scenario({
      page, box, ...servers,
      dictate: page.locator('.bc-voice-dictate'), talk: page.locator('.bc-voice-talk'),
      status: () => page.evaluate(() => document.querySelector('.bc-talk-strip')?.getAttribute('data-status') ?? null),
      heard: () => page.evaluate(() => document.querySelector('.bc-talk-heard')?.textContent ?? ''),
      statuses: () => page.evaluate(() => window.talkStatuses),
      said: () => page.evaluate(() => window.saidAloud),
      shot: (name) => page.screenshot({ path: join(screenshots, `${name}.png`) }),
    })
    check('no error in the page', pageErrors.length === 0, pageErrors.join(' | '))
    check('the voice server’s contract was kept', servers.voice.faults.length === 0, servers.voice.faults.join(' | '))
  } finally {
    if (process.env.VERBOSE) console.log('   routes the fake bridge does not have:', [...servers.bridge.unanswered].join(', '))
    await browser.close()
    servers.server.closeAllConnections()
    servers.server.close()
  }
}

const scenarios = {
  async dictation() {
    await inBrowser({ spoken: [[1, 3], [4.6, 6.4]], theme: 'light' }, async ({ page, box, dictate, voice, bridge, shot }) => {
      voice.phrases = ['the tomatoes need more water', 'and the beans want a taller pole']
      await box.fill('Please note that  before Friday.')
      await box.evaluate((element) => { element.focus(); element.setSelectionRange(17, 17) })
      await shot('desktop-light-1-ready')
      await dictate.click()
      await until('the words appear while they are spoken', async () => (await box.inputValue()).includes('the tomatoes need'))
      check('at the cursor, with nothing around them changed', /^Please note that the tomatoes need.* before Friday\.$/.test(await box.inputValue()), await box.inputValue())
      check('the box keeps the focus', await box.evaluate((element) => document.activeElement === element))
      await shot('desktop-light-2-dictating')
      await until('the first thought is written', async () => (await box.inputValue()).includes('more water'))
      const behindTheCaret = await box.evaluate((element) => element.value.slice(element.selectionStart))
      check('the caret stands behind the words', behindTheCaret === ' before Friday.', behindTheCaret)
      // Typing in another place while the second thought is spoken.
      await until('the second thought begins', async () => (await box.inputValue()).includes('and the beans'))
      await box.evaluate((element) => element.setSelectionRange(0, 6))
      await page.keyboard.type('Kindly')
      await until('the second thought is written', async () => (await box.inputValue()).includes('taller pole'))
      const written = 'Kindly note that the tomatoes need more water and the beans want a taller pole before Friday.'
      check('the edit and the words both stand', (await box.inputValue()) === written, await box.inputValue())
      check('a pause did not end it', (await dictate.getAttribute('aria-pressed')) === 'true')
      await page.keyboard.press('Enter')
      await until('Enter sends it all', () => bridge.sent.length === 1)
      check('as one message', bridge.sent[0].message === written, bridge.sent[0].message)
      check('and the microphone is off', (await dictate.getAttribute('aria-pressed')) === 'false')
      const [utterance] = voice.utterances
      check('one long utterance was used', voice.utterances.length === 1 && utterance.asked.mode === 'long' && utterance.stopReason === 'user', JSON.stringify(voice.utterances.map((each) => [each.asked.mode, each.stopReason])))
      // Not checked: on a busy machine more builds up while a piece is on its way.
      const sizes = utterance.chunks.map((chunk) => chunk.bytes / 32)
      const loud = utterance.loudness.findIndex((loudness) => loudness > 0.02) * 20
      console.log(`       ${sizes.length} pieces, median ${Math.round([...sizes].sort((first, second) => first - second)[sizes.length >> 1])} ms; speech begins ${loud} ms into the sound`)
    })
  },

  async talk() {
    // Speech at 1 s, and again over the reading of the first reply.
    await inBrowser({ seconds: 40, spoken: [[1, 2.6], [9.5, 11.3]], theme: 'dark' }, async ({ box, talk, voice, bridge, status, heard, statuses, said, shot, page }) => {
      voice.phrases = ['what should I plant in march', 'wait which of them needs shade']
      bridge.replies = [
        [
          { wait: 1500, think: 'The person asks about March. Peas, lettuce and radishes stand cold.', pace: 25 },
          { say: 'Let me look at the calendar.', pace: 40 },
          { call: 'cat calendar.txt' },
          { say: 'Plant **peas** and lettuce first. They stand a light frost, see [the calendar](https://example.com/calendar).\n\n```sh\nseed --month march\n```\n\nRadishes can follow two weeks later. Leave the beans until May, when the soil is warm. Everything else can wait until the nights are mild.', pace: 60 },
        ],
        [{ say: 'Lettuce does. Peas want full sun.', pace: 60 }],
      ]
      await box.fill('a draft I keep')
      await talk.click()
      await until('it listens', async () => (await status()) === 'listening')
      await shot('desktop-dark-1-listening')
      await until('it hears', async () => (await status()) === 'hearing')
      await until('it shows the words as they come', async () => (await heard()).includes('what should'))
      await shot('desktop-dark-2-hearing')
      await until('the thought is sent', () => bridge.sent.length === 1)
      check('with its words', bridge.sent[0].message === 'what should I plant in march')
      check('and the draft stays', (await box.inputValue()) === 'a draft I keep', await box.inputValue())
      await until('it thinks', async () => (await status()) === 'thinking')
      await shot('desktop-dark-3-thinking')
      await until('it reads aloud', async () => (await status()) === 'speaking')
      await until('it reads the answer', async () => (await said()).some((sentence) => sentence.text.startsWith('Plant')))
      await shot('desktop-dark-4-speaking')
      await until('a voice stops the reading', async () => (await said()).some((sentence) => sentence.cutOff))
      await until('the interruption is sent', () => bridge.sent.length === 2)
      check('with its words', bridge.sent[1].message === 'wait which of them needs shade', bridge.sent[1].message)
      const firstReply = await said()
      const spokenText = firstReply.map((sentence) => sentence.text).join(' ')
      check('no thinking, no code, no address was read', !/stand cold|seed --month|example\.com|\*\*|```/.test(spokenText), spokenText)
      await until('the second reply is read', async () => (await said()).some((sentence) => sentence.text.startsWith('Peas want')))
      check('nothing of the first reply was read after the interruption', (await said()).slice(firstReply.length).every((sentence) => /^(Lettuce does|Peas want)/.test(sentence.text)), JSON.stringify((await said()).map((sentence) => sentence.text)))
      await until('it listens again', async () => (await status()) === 'listening')
      console.log('       read aloud:', JSON.stringify((await said()).map((sentence) => (sentence.cutOff ? `${sentence.text} [cut off]` : sentence.text))))
      const answerBegan = (await said()).find((sentence) => sentence.text.startsWith('Plant')).at
      check('the reading began before the reply was written to its end', answerBegan < (bridge.lastWordAt[0] ?? Infinity), `${answerBegan - bridge.lastWordAt[0]} ms after`)
      const shown = await statuses()
      check('each status was shown in its turn', shown.map((each) => each.status).join(' ') === 'off starting listening hearing thinking speaking hearing thinking speaking listening', shown.map((each) => each.status).join(' '))
      console.log('       statuses:', shown.map((each) => `${each.status} +${each.at - shown[0].at}`).join(', '))
      check('its own microphone stayed open throughout', voice.utterances.every((utterance) => !utterance.canceled))
      await page.keyboard.press('Escape')
      await until('Escape ends it', async () => (await status()) === null)
      check('and the draft still stands', (await box.inputValue()) === 'a draft I keep')
    })
  },

  async phone() {
    for (const theme of ['zine', 'dark']) {
      await inBrowser({ seconds: 30, spoken: [[1.2, 3.4]], theme, device: PHONE }, async ({ page, box, dictate, talk, voice, bridge, status, heard, shot }) => {
        voice.phrases = ['the beans want a taller pole']
        await shot(`phone-${theme}-1-ready`)
        await dictate.tap()
        await until('the words appear', async () => (await box.inputValue()).includes('the beans want'))
        await shot(`phone-${theme}-2-dictating`)
        check('the keyboard stays down', await box.evaluate((element) => document.activeElement !== element))
        await dictate.tap()
        await until('a second press ends it', async () => (await dictate.getAttribute('aria-pressed')) === 'false')
        await shot(`phone-${theme}-3-dictated`)
        check('Talk makes room for Send', !(await talk.isVisible()))
        bridge.replies = [[{ wait: 2_500, say: 'Yes.' }]]
        await page.locator('.bc-composer-send').tap()
        await until('it is sent', () => bridge.sent.length === 1)
        await page.locator('.bc-btn-stop').waitFor()
        await shot(`phone-${theme}-3b-turn-running`)
        await until('the reply is there', async () => (await page.locator('.bc-turns-body').innerText()).includes('Yes.'))
        await box.fill('')
        voice.phrases = ['what about the peas we planted last week beside the old shed']
        bridge.replies = [[{ say: 'They came up on Tuesday. Water them in the evening, and keep the snails away.', pace: 60 }]]
        await talk.tap()
        await until('Talk listens', async () => (await status()) === 'listening')
        await shot(`phone-${theme}-4-listening`)
        await until('Talk hears', async () => (await heard()).split(' ').length > 6)
        await shot(`phone-${theme}-5-hearing`)
        await until('Talk speaks', async () => (await status()) === 'speaking')
        await shot(`phone-${theme}-6-speaking`)
        await page.locator('.bc-talk-end').tap()
        await until('End ends it', async () => (await status()) === null)
        const wide = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
        check('nothing runs past the edge', wide <= 0, `${wide}px`)
      })
    }
  },

  async themes() {
    await inBrowser({ seconds: 20, spoken: [[1, 5]], theme: 'zine' }, async ({ box, dictate, talk, voice, status, heard, shot, page }) => {
      voice.phrases = ['the tomatoes need more water than the beans do']
      await shot('desktop-zine-1-ready')
      await dictate.click()
      await until('the words appear', async () => (await box.inputValue()).includes('tomatoes'))
      await shot('desktop-zine-2-dictating')
      await page.keyboard.press('Escape')
      await until('Escape ends the dictation', async () => (await dictate.getAttribute('aria-pressed')) === 'false')
      check('and what was heard stays', (await box.inputValue()).includes('tomatoes'))
      await box.fill('')
      voice.phrases = ['the tomatoes need more water than the beans do']
      await page.keyboard.press('Alt+Shift+KeyM')
      await until('the keys start Talk', async () => (await status()) === 'hearing')
      await until('it shows the words', async () => (await heard()).includes('need more'))
      await shot('desktop-zine-3-hearing')
      await page.keyboard.press('Alt+Shift+KeyM')
      await until('and end it', async () => (await status()) === null)
      await page.keyboard.press('Alt+KeyM')
      await until('Alt+M dictates', async () => (await dictate.getAttribute('aria-pressed')) === 'true')
      await page.keyboard.press('Alt+KeyM')
    })
  },

  async problems() {
    const alert = ({ page }) => page.locator('.bc-voice-problem').innerText({ timeout: 15_000 })
    await inBrowser({ microphone: 'refused' }, async (chat) => {
      await chat.dictate.click()
      check('a refused microphone is said', (await alert(chat)).includes('not allowed to use the microphone'), await alert(chat))
      await chat.shot('desktop-light-3-refused')
      await chat.page.getByRole('button', { name: 'Dismiss' }).click()
      check('and dismissed', (await chat.page.locator('.bc-voice-problem').count()) === 0)
    })
    await inBrowser({ microphone: 'missing' }, async (chat) => {
      await chat.dictate.click()
      check('a missing microphone is said', (await alert(chat)).includes('No microphone was found'), await alert(chat))
    })
    await inBrowser({ host: 'voice-check.test' }, async (chat) => {
      await chat.talk.click()
      check('a page without https is said', (await alert(chat)).includes('https'), await alert(chat))
    })
    await inBrowser({ spoken: [[0.5, 3]] }, async (chat) => {
      chat.voice.refuseCreate = { status: 503, error: 'the transcriber is not set up' }
      await chat.dictate.click()
      check('the voice server’s refusal is shown in its words', (await alert(chat)).includes('the transcriber is not set up'), await alert(chat))
    })
    await inBrowser({ address: '&without-voice' }, async ({ dictate, talk, page }) => {
      check('a host without voice routes has no microphone', (await dictate.count()) + (await talk.count()) === 0)
      await page.keyboard.press('Alt+KeyM')
      check('and no shortcut', (await page.locator('.bc-voice-problem').count()) === 0)
    })
  },

  async settings() {
    await inBrowser({ theme: 'zine' }, async ({ page, said, shot }) => {
      await page.evaluate(() => { history.pushState({}, '', '/settings'); dispatchEvent(new PopStateEvent('popstate')) })
      const section = page.locator('[data-section="voice"]')
      await section.scrollIntoViewIfNeeded()
      await section.getByLabel('Voice', { exact: true }).selectOption('voice:papier')
      await section.getByRole('slider').fill('1.5')
      await section.getByRole('button', { name: 'Hear it' }).click()
      const [sample] = await until('it can be heard', async () => ((await said()).length > 0 ? said() : null))
      check('in the voice and at the speed chosen', sample.voice === 'voice:papier' && sample.rate === 1.5, JSON.stringify(sample))
      await section.screenshot({ path: join(screenshots, 'desktop-zine-4-settings.png') })
      await section.getByLabel('Read replies aloud').uncheck()
      check('and is kept in this browser', (await page.evaluate(() => localStorage.getItem('chat:voice'))) === '{"readAloud":false,"voiceUri":"voice:papier","rate":1.5}')
      await shot('desktop-zine-5-settings-page')
    })
  },
}

try {
  for (const name of chosen.length > 0 ? chosen : Object.keys(scenarios)) {
    scenarioName = name
    if (!scenarios[name]) throw new Error(`there is no scenario called ${name}`)
    try {
      await scenarios[name]()
    } catch (error) {
      problems.push(String(error))
      console.error(error)
    }
  }
} finally {
  await rm(scratch, { recursive: true })
}
console.log(problems.length === 0 ? 'voice check passed' : `voice check: ${problems.length} problems\n- ${problems.join('\n- ')}`)
process.exit(problems.length === 0 ? 0 : 1)
