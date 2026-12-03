import { describe, expect, it } from 'vitest'
import {
  formatConvLabel,
  formatDuration,
  formatTokens,
  parseVisionInspection,
  prettyJSON,
  traceUniqueKey,
  waterfallBarStyle,
} from './agentTraces'

describe('agentTraces helpers', () => {
  it('formats durations, tokens, and conversation keys', () => {
    expect(formatDuration(250)).toBe('250ms')
    expect(formatDuration(5254)).toBe('5.25s')
    expect(formatDuration(-1)).toBe('—')

    expect(formatTokens(420)).toBe('420')
    expect(formatTokens(19842)).toBe('19.8k')

    expect(formatConvLabel('dm:3183054890')).toBe('私聊 · 3183054890')
    expect(formatConvLabel('group:797854409')).toBe('群聊 · 797854409')
    expect(formatConvLabel('debug:vision')).toBe('调试 · vision')
  })

  it('clamps waterfall bar positions within 0..100%', () => {
    expect(waterfallBarStyle({ start_offset_ms: 0, duration_ms: 0 }, 1000)).toEqual({
      left: '0.00%',
      width: '2.00%',
    })
    expect(waterfallBarStyle({ start_offset_ms: 500, duration_ms: 250 }, 1000)).toEqual({
      left: '50.00%',
      width: '25.00%',
    })
    expect(waterfallBarStyle({ start_offset_ms: 995, duration_ms: 100 }, 1000)).toEqual({
      left: '98.00%',
      width: '2.00%',
    })
  })

  it('parses multimodal vision results from both tool and vision steps', () => {
    const inner = JSON.stringify({
      items: [
        { photo_id: 24708, match: 'medium', summary: '海滨步道与阴云晚霞' },
        { photo_id: 48965, match: 'low', summary: '教室屏幕画面' },
      ],
      recommended_ids: [24708],
    })

    const fromVision = parseVisionInspection({
      kind: 'vision',
      name: 'deepseek-chat',
      content: '```json\n' + inner + '\n```',
    })
    expect(fromVision?.items).toHaveLength(2)
    expect(fromVision?.items[0].photo_id).toBe(24708)
    expect(fromVision?.recommended_ids).toEqual([24708])

    const fromTool = parseVisionInspection({
      kind: 'tool',
      name: 'inspect_photos',
      result: JSON.stringify({ inspected_ids: [24708, 48965], analysis: inner }),
    })
    expect(fromTool?.items[1].match).toBe('low')
    expect(parseVisionInspection({ kind: 'tool', name: 'search_photos', result: '{}' })).toBeNull()
  })

  it('pretty-prints JSON strings and falls back safely for invalid JSON', () => {
    expect(prettyJSON('{"a":1}')).toBe('{\n  "a": 1\n}')
    expect(prettyJSON('not-json')).toBe('not-json')
  })

  it('builds distinct selection keys for legacy traces with duplicate turn IDs', () => {
    const a = traceUniqueKey({
      id: 'turn-1',
      started_at: '2026-12-03T15:56:00+08:00',
      finished_at: '2026-12-03T15:56:07+08:00',
      conv_key: 'dm:1001',
      duration_ms: 7000,
      total_tokens: 1000,
    })
    const b = traceUniqueKey({
      id: 'turn-1',
      started_at: '2026-12-03T16:16:00+08:00',
      finished_at: '2026-12-03T16:16:02+08:00',
      conv_key: 'dm:1001',
      duration_ms: 2000,
      total_tokens: 500,
    })
    expect(a).not.toBe(b)
  })
})
