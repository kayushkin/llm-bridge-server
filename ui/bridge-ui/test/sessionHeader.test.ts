import { describe, expect, it } from 'vitest'
import type { Project } from '@kayushkin/project-store-types'
import { COMMON_EFFORT_LEVELS } from '../src/harnessModels'
import { projectTree } from '../src/projects'
import {
  chipModelSetting,
  autoCompactNotch,
  contextTokenCount,
  contextUsageLine,
  effortBarsFilled,
  popupShiftToStayInside,
  projectPickerRows,
  shortMoney,
  shortMoneyText,
} from '../src/sessionHeader'

describe('shortMoney', () => {
  it('writes each size of sum in its own short form', () => {
    const shown = (usd: number) => shortMoneyText(usd)
    expect(shown(0)).toBe('0¢')
    expect(shown(0.004)).toBe('<1¢')
    expect(shown(0.05)).toBe('5¢')
    expect(shown(0.62)).toBe('62¢')
    expect(shown(1.4)).toBe('$1')
    expect(shown(12.06)).toBe('$12')
    expect(shown(340.2)).toBe('$340')
    expect(shown(1234)).toBe('$1.2k')
    expect(shown(12480)).toBe('$12k')
    expect(shown(1_240_000)).toBe('$1.2M')
    expect(shown(23_400_000)).toBe('$23M')
  })

  it('never prints the next form up in this form\'s unit', () => {
    // 99.5 cents rounds to a dollar, not to "100¢".
    expect(shortMoneyText(0.994)).toBe('99¢')
    expect(shortMoneyText(0.995)).toBe('$1')
    // $999.50 rounds to a thousand, not to "$1000".
    expect(shortMoneyText(999.49)).toBe('$999')
    expect(shortMoneyText(999.5)).toBe('$1k')
    // $999,500 rounds to a million, not to "$1000k".
    expect(shortMoneyText(999_499)).toBe('$999k')
    expect(shortMoneyText(999_500)).toBe('$1M')
  })

  it('keeps one decimal only below ten, and drops a zero decimal', () => {
    expect(shortMoneyText(1000)).toBe('$1k')
    expect(shortMoneyText(9940)).toBe('$9.9k')
    expect(shortMoneyText(9950)).toBe('$10k')
    expect(shortMoneyText(2_000_000)).toBe('$2M')
  })

  it('keeps the sign, the digits and the unit apart for the header to draw', () => {
    expect(shortMoney(0.05)).toEqual({ sign: '', digits: '5', unit: '¢' })
    expect(shortMoney(12.06)).toEqual({ sign: '$', digits: '12', unit: '' })
    expect(shortMoney(1234)).toEqual({ sign: '$', digits: '1.2', unit: 'k' })
  })

  it('shows a sum that is not a positive number as nothing spent', () => {
    expect(shortMoneyText(-3)).toBe('0¢')
    expect(shortMoneyText(Number.NaN)).toBe('0¢')
  })
})

describe('the context reading', () => {
  it('rounds a token count to thousands and millions', () => {
    expect(contextTokenCount(812)).toBe('812')
    expect(contextTokenCount(142_336)).toBe('142k')
    expect(contextTokenCount(999_600)).toBe('1M')
    expect(contextTokenCount(1_000_000)).toBe('1M')
    expect(contextTokenCount(1_500_000)).toBe('1.5M')
    expect(contextTokenCount(12_300_000)).toBe('12M')
  })

  it('words the pop-up line as used, window and share', () => {
    expect(contextUsageLine(250_000, 1_000_000, 25)).toBe('250k / 1M · 25%')
    expect(contextUsageLine(71_480, 200_000, 35.74)).toBe('71k / 200k · 36%')
  })
})

describe('autoCompactNotch', () => {
  it('draws nothing when the session reported no threshold', () => {
    expect(autoCompactNotch(undefined, 1_000_000)).toBeNull()
  })

  it('places a reported threshold as a share of the window', () => {
    expect(autoCompactNotch(840_000, 1_000_000)).toEqual({ tokens: 840_000, percent: 84 })
  })

  it('draws nothing for a threshold that cannot be placed', () => {
    expect(autoCompactNotch(0, 1_000_000)).toBeNull()
    expect(autoCompactNotch(840_000, 0)).toBeNull()
    expect(autoCompactNotch(1_200_000, 1_000_000)).toBeNull()
  })
})

describe('effort', () => {
  it('fills one bar per level reached', () => {
    expect(effortBarsFilled('low', COMMON_EFFORT_LEVELS)).toBe(1)
    expect(effortBarsFilled('high', COMMON_EFFORT_LEVELS)).toBe(3)
    expect(effortBarsFilled('max', COMMON_EFFORT_LEVELS)).toBe(COMMON_EFFORT_LEVELS.length)
  })

  it('fills none it can stand behind for no level or an unknown one', () => {
    expect(effortBarsFilled('', COMMON_EFFORT_LEVELS)).toBeNull()
    expect(effortBarsFilled('ludicrous', COMMON_EFFORT_LEVELS)).toBeNull()
  })
})

describe('projectPickerRows', () => {
  const project = (id: string, name: string, parent_id = '', takes_chats = true): Project =>
    ({ id, name, parent_id, kind: 'project', takes_chats }) as Project
  const tree = projectTree([
    project('project_000001', 'Platform'),
    project('project_000002', 'Access', 'project_000001'),
    project('project_000003', 'Chat interface'),
  ])
  const filed = new Map([
    ['project_000002', ['session-a', 'session-b']],
    ['project_000003', ['session-c']],
  ])

  it('lists the whole tree, indented, when nothing is typed', () => {
    expect(projectPickerRows(tree, filed, '  ').map((row) => [row.name, row.depth, row.sessionCount])).toEqual([
      ['Chat interface', 0, 1],
      ['Platform', 0, 0],
      ['Access', 1, 2],
    ])
  })

  it('lists matches flat, by their whole path, while searching', () => {
    expect(projectPickerRows(tree, filed, 'plat acc').map((row) => [row.name, row.depth])).toEqual([
      ['Platform › Access', 0],
    ])
    expect(projectPickerRows(tree, filed, 'PLATFORM').map((row) => row.name)).toEqual(['Platform', 'Platform › Access'])
  })

  it('finds what sits under an area by the area\'s name, and never the area itself', () => {
    const withArea = projectTree([
      project('project_000004', 'Games', '', false),
      project('project_000005', 'Raid', 'project_000004'),
      project('project_000006', 'Chess', 'project_000004'),
    ])
    expect(projectPickerRows(withArea, filed, 'games').map((row) => row.name)).toEqual(['Games › Chess', 'Games › Raid'])
    expect(projectPickerRows(withArea, filed, '').map((row) => [row.name, row.project.takes_chats])).toEqual([
      ['Games', false], ['Chess', true], ['Raid', true],
    ])
  })

  it('lists nothing for a search no project matches', () => {
    expect(projectPickerRows(tree, filed, 'zebra')).toEqual([])
  })
})

describe('popupShiftToStayInside', () => {
  const header = { left: 300, right: 820 }

  it('leaves a pop-up that fits where it opened', () => {
    expect(popupShiftToStayInside({ left: 400, right: 700 }, header, 8)).toBe(0)
  })

  it('moves a pop-up left by what hangs past the header\'s right edge and margin', () => {
    expect(popupShiftToStayInside({ left: 600, right: 900 }, header, 8)).toBe(88)
  })

  it('never moves it past the header\'s left edge', () => {
    // 600px wide in a 520px header: it can give back only the 12px it stood in from the left.
    expect(popupShiftToStayInside({ left: 320, right: 920 }, header, 8)).toBe(12)
    expect(popupShiftToStayInside({ left: 300, right: 900 }, header, 8)).toBe(0)
  })
})

describe('chipModelSetting', () => {
  const base = { pickedModel: '', pickedShortName: '', runningModelValue: '', runningShortName: '', pickedEffort: '', reportedEffort: '' }

  it('names what the harness runs over a pick it refused', () => {
    expect(chipModelSetting({ ...base, pickedModel: 'gemini-4-neon', pickedShortName: 'neon', runningModelValue: 'claude-opus-5-5', runningShortName: 'opus-5.5', pickedEffort: 'xhigh', reportedEffort: 'medium' }))
      .toEqual({ name: 'opus-5.5', effort: 'medium', modelDiffers: true, effortDiffers: true })
  })

  it('agrees when the harness runs the pick', () => {
    expect(chipModelSetting({ ...base, pickedModel: 'gemini-4-neon', pickedShortName: 'neon', runningModelValue: 'gemini-4-neon', runningShortName: 'neon', pickedEffort: 'xhigh', reportedEffort: 'xhigh' }))
      .toEqual({ name: 'neon', effort: 'xhigh', modelDiffers: false, effortDiffers: false })
  })

  it('shows the pick where the harness reports nothing, and calls nothing a disagreement', () => {
    expect(chipModelSetting({ ...base, pickedModel: 'gpt-6', pickedShortName: 'gpt-6', pickedEffort: 'high' }))
      .toEqual({ name: 'gpt-6', effort: 'high', modelDiffers: false, effortDiffers: false })
  })

  it('names the running default when nothing is picked', () => {
    expect(chipModelSetting({ ...base, runningModelValue: 'claude-opus-5', runningShortName: 'opus-5[1m]', reportedEffort: 'high' }))
      .toEqual({ name: 'opus-5[1m]', effort: 'high', modelDiffers: false, effortDiffers: false })
  })
})
