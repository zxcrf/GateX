import { describe, expect, it } from 'vitest'
import type { ReasoningModelConfig } from '@/api/providers'
import {
  activeRuleCount,
  formatParamChip,
  pruneConfig,
  REASONING_PRESETS,
  simulateRequest,
  takesReasoningMapping,
  validateConfig
} from '../reasoningMapping'

describe('reasoningMapping helpers', () => {
  it('takesReasoningMapping matches supported platforms and excludes passthrough/gemini', () => {
    for (const p of ['openai', 'anthropic', 'kimi', 'zhipu', 'deepseek', 'minimax']) {
      expect(takesReasoningMapping(p, 'chat_completions')).toBe(true)
    }
    expect(takesReasoningMapping('openai', 'responses')).toBe(true)
    expect(takesReasoningMapping('openai', 'passthrough')).toBe(false)
    expect(takesReasoningMapping('gemini', '')).toBe(false)
  })

  it('pruneConfig drops default rules and trims strings', () => {
    const cfg: ReasoningModelConfig = {
      schema_version: 1,
      rules: {
        disabled: {
          mode: 'replace',
          params: [{ path: ' chat_template_kwargs.enable_thinking ', type: 'boolean', value: false }]
        },
        low: { mode: 'default' },
        medium: { mode: 'replace', params: [{ path: 'reasoning_effort', type: 'string', value: ' medium ' }] }
      }
    }
    const pruned = pruneConfig(cfg)
    expect(pruned).toEqual({
      schema_version: 1,
      rules: {
        disabled: {
          mode: 'replace',
          params: [{ path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: false }]
        },
        medium: {
          mode: 'replace',
          params: [{ path: 'reasoning_effort', type: 'string', value: 'medium' }]
        }
      }
    })
    expect(activeRuleCount(pruned)).toBe(2)
    expect(pruneConfig({ schema_version: 1, rules: { low: { mode: 'default' } } })).toBeNull()
  })

  it('validateConfig enforces path safety, conflicts, and value types', () => {
    const presetCfg: ReasoningModelConfig = { schema_version: 1, rules: REASONING_PRESETS[0].rules }
    expect(validateConfig(presetCfg)).toEqual([])

    expect(
      validateConfig({
        schema_version: 1,
        rules: {
          disabled: { mode: 'replace', params: [] }
        }
      }).map((x) => x.key)
    ).toContain('replaceNeedParam')

    expect(
      validateConfig({
        schema_version: 1,
        rules: {
          disabled: {
            mode: 'replace',
            params: [
              { path: 'messages.0', type: 'string', value: 'x' },
              { path: 'a.__proto__', type: 'boolean', value: true },
              { path: 'thinking', type: 'boolean', value: true },
              { path: 'thinking.type', type: 'string', value: 'enabled' },
              { path: 'num', type: 'number', value: Number.NaN }
            ]
          }
        }
      }).map((x) => x.key)
    ).toEqual(expect.arrayContaining(['pathProtected', 'pathInvalid', 'pathConflict', 'numberRequired']))
  })

  it('simulateRequest renders strip and replace previews accurately', () => {
    const stripRes = simulateRequest('Qwen/Qwen3-32B', 'disabled', 'strip', [])
    expect(stripRes.before.reasoning_effort).toBe('none')
    expect(stripRes.after).not.toHaveProperty('reasoning_effort')

    const repRes = simulateRequest('Qwen/Qwen3-32B', 'disabled', 'replace', [
      { path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: false }
    ])
    expect(repRes.after).not.toHaveProperty('reasoning_effort')
    expect(repRes.after.chat_template_kwargs).toEqual({ enable_thinking: false })
    expect(formatParamChip({ path: 'chat_template_kwargs.enable_thinking', type: 'boolean', value: false })).toBe(
      'chat_template_kwargs.enable_thinking = false'
    )
  })
})
