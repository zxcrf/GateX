import { describe, expect, it } from 'vitest'
import { previewText, replyTranscript, requestTranscript, type TranscriptMessage } from '../sessionTranscript'

const sse = (events: unknown[]) => events.map((e) => (typeof e === 'string' ? e : `data: ${JSON.stringify(e)}`)).join('\n\n') + '\n\n'
const named = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}`
const roles = (ms: TranscriptMessage[]) => ms.map((m) => m.role)

describe('requestTranscript: what a call added to the conversation', () => {
  it('OpenAI chat: the messages after the last assistant message; the first turn is all of it', () => {
    const first = requestTranscript(JSON.stringify({ model: 'gpt-4o', messages: [{ role: 'system', content: 'be kind' }, { role: 'user', content: 'hi' }] }))!
    expect(roles(first.messages)).toEqual(['system', 'user'])
    expect(roles(first.latest)).toEqual(['system', 'user'])

    const third = requestTranscript(
      JSON.stringify({
        messages: [
          { role: 'system', content: 'be kind' },
          { role: 'user', content: 'q1' },
          { role: 'assistant', content: 'a1' },
          { role: 'user', content: 'q2' },
          { role: 'assistant', content: 'a2' },
          { role: 'user', content: [{ type: 'text', text: 'q3' }, { type: 'image_url', image_url: { url: 'data:image/png;base64,AAAA' } }] }
        ]
      })
    )!
    expect(third.messages).toHaveLength(6)
    expect(third.latest).toEqual([{ role: 'user', parts: [{ kind: 'text', text: 'q3' }, { kind: 'image' }] }])
  })

  it('OpenAI chat tools: the assistant tool call is the last answer, the tool result after it is what the turn adds', () => {
    const t = requestTranscript(
      JSON.stringify({
        messages: [
          { role: 'user', content: 'weather?' },
          { role: 'assistant', content: null, tool_calls: [{ id: 'c1', type: 'function', function: { name: 'get_weather', arguments: '{"city":"上海"}' } }] },
          { role: 'tool', tool_call_id: 'c1', content: '晴 25°C' }
        ]
      })
    )!
    expect(t.messages[1]).toEqual({ role: 'assistant', parts: [{ kind: 'toolCall', name: 'get_weather', args: '{"city":"上海"}' }] })
    expect(t.latest).toEqual([{ role: 'tool', parts: [{ kind: 'toolResult', text: '晴 25°C' }] }])
  })

  it('Anthropic messages: `system` first, tool_use / tool_result blocks, a user turn of only tool results is the tools speaking', () => {
    const t = requestTranscript(
      JSON.stringify({
        system: [{ type: 'text', text: 'sys' }],
        messages: [
          { role: 'user', content: 'list files' },
          { role: 'assistant', content: [{ type: 'thinking', thinking: 'use ls' }, { type: 'tool_use', id: 't1', name: 'bash', input: { cmd: 'ls' } }] },
          { role: 'user', content: [{ type: 'tool_result', tool_use_id: 't1', content: [{ type: 'text', text: 'a.txt' }] }] }
        ]
      })
    )!
    expect(roles(t.messages)).toEqual(['system', 'user', 'assistant', 'tool'])
    expect(t.messages[2].parts).toEqual([{ kind: 'thinking', text: 'use ls' }, { kind: 'toolCall', name: 'bash', args: '{"cmd":"ls"}' }])
    expect(t.latest).toEqual([{ role: 'tool', parts: [{ kind: 'toolResult', text: 'a.txt' }] }])
  })

  it('OpenAI responses: `instructions`, a string input, and the items of a list input', () => {
    expect(requestTranscript(JSON.stringify({ instructions: 'sys', input: 'hello' }))!.latest).toEqual([
      { role: 'system', parts: [{ kind: 'text', text: 'sys' }] },
      { role: 'user', parts: [{ kind: 'text', text: 'hello' }] }
    ])
    const t = requestTranscript(
      JSON.stringify({
        input: [
          { role: 'user', content: [{ type: 'input_text', text: 'q1' }, { type: 'input_file', file_id: 'f' }] },
          { type: 'message', role: 'assistant', content: [{ type: 'output_text', text: 'a1' }] },
          { type: 'function_call', name: 'search', arguments: '{"q":"x"}', call_id: 'c' },
          { type: 'function_call_output', call_id: 'c', output: 'found' },
          { role: 'developer', content: 'note' }
        ]
      })
    )!
    // the answer and its call are one assistant message
    expect(roles(t.messages)).toEqual(['user', 'assistant', 'tool', 'system'])
    expect(t.messages[0].parts).toEqual([{ kind: 'text', text: 'q1' }, { kind: 'file' }])
    expect(t.messages[1].parts).toEqual([{ kind: 'text', text: 'a1' }, { kind: 'toolCall', name: 'search', args: '{"q":"x"}' }])
    expect(roles(t.latest)).toEqual(['tool', 'system'])
  })

  it('Gemini contents: model turns are the assistant, functionCall / functionResponse / inlineData parts', () => {
    const t = requestTranscript(
      JSON.stringify({
        systemInstruction: { parts: [{ text: 'sys' }] },
        contents: [
          { role: 'user', parts: [{ text: 'q' }, { inlineData: { mimeType: 'image/jpeg', data: 'AAAA' } }] },
          { role: 'model', parts: [{ functionCall: { name: 'f', args: { a: 1 } } }] },
          { role: 'user', parts: [{ functionResponse: { name: 'f', response: { ok: true } } }] }
        ]
      })
    )!
    expect(roles(t.messages)).toEqual(['system', 'user', 'assistant', 'tool'])
    expect(t.messages[1].parts).toEqual([{ kind: 'text', text: 'q' }, { kind: 'image' }])
    expect(t.messages[2].parts).toEqual([{ kind: 'toolCall', name: 'f', args: '{"a":1}' }])
    expect(t.latest).toEqual([{ role: 'tool', parts: [{ kind: 'toolResult', text: '{"ok":true}' }] }])
  })

  it('not a conversation: no messages, a body cut off by the store, not JSON', () => {
    expect(requestTranscript(JSON.stringify({ model: 'text-embedding-3', input: [1, 2, 3] }))!.messages).toEqual([])
    expect(requestTranscript(JSON.stringify({ model: 'dall-e', prompt: 'a cat' }))).toBeNull()
    expect(requestTranscript('{"model":"gpt-4o","messages":[{"role":"user","con')).toBeNull()
    expect(requestTranscript('')).toBeNull()
    expect(requestTranscript(null)).toBeNull()
  })

  it('text stays text: markup in a message is never interpreted', () => {
    const t = requestTranscript(JSON.stringify({ messages: [{ role: 'user', content: '<img src=x onerror=alert(1)>' }] }))!
    expect(t.latest[0].parts).toEqual([{ kind: 'text', text: '<img src=x onerror=alert(1)>' }])
  })
})

describe('replyTranscript: what the model answered', () => {
  it('a non-stream chat completion, with its reasoning and tool calls', () => {
    const r = replyTranscript(
      JSON.stringify({
        object: 'chat.completion',
        choices: [{ index: 0, message: { role: 'assistant', content: '好的', reasoning_content: '想一想', tool_calls: [{ function: { name: 'f', arguments: '{}' } }] } }]
      })
    )!
    expect(r.incomplete).toBe(false)
    expect(r.message).toEqual({ role: 'assistant', parts: [{ kind: 'thinking', text: '想一想' }, { kind: 'text', text: '好的' }, { kind: 'toolCall', name: 'f', args: '{}' }] })
  })

  it('an OpenAI chat stream is put back together first', () => {
    const chunk = (delta: unknown, finish: string | null = null) => ({ object: 'chat.completion.chunk', choices: [{ index: 0, delta, finish_reason: finish }] })
    const r = replyTranscript(sse([chunk({ role: 'assistant', content: '你好' }), chunk({ content: '，世界' }, 'stop'), 'data: [DONE]']))!
    expect(r).toEqual({ message: { role: 'assistant', parts: [{ kind: 'text', text: '你好，世界' }] }, incomplete: false })
  })

  it('an Anthropic stream: thinking then text; a stream cut off by the store is incomplete', () => {
    const events = [
      named('message_start', { type: 'message_start', message: { type: 'message', role: 'assistant', content: [] } }),
      named('content_block_start', { type: 'content_block_start', index: 0, content_block: { type: 'thinking', thinking: '' } }),
      named('content_block_delta', { type: 'content_block_delta', index: 0, delta: { type: 'thinking_delta', thinking: 'hmm' } }),
      named('content_block_stop', { type: 'content_block_stop', index: 0 }),
      named('content_block_start', { type: 'content_block_start', index: 1, content_block: { type: 'text', text: '' } }),
      named('content_block_delta', { type: 'content_block_delta', index: 1, delta: { type: 'text_delta', text: 'answer' } }),
      named('content_block_stop', { type: 'content_block_stop', index: 1 }),
      named('message_stop', { type: 'message_stop' })
    ]
    const r = replyTranscript(sse(events))!
    expect(r.message!.parts).toEqual([{ kind: 'thinking', text: 'hmm' }, { kind: 'text', text: 'answer' }])
    expect(r.incomplete).toBe(false)
    expect(replyTranscript(sse(events), true)!.incomplete).toBe(true)
  })

  it('an OpenAI responses object: messages and function calls of `output`', () => {
    const r = replyTranscript(
      JSON.stringify({
        object: 'response',
        output: [
          { type: 'reasoning', summary: [{ type: 'summary_text', text: 'plan' }] },
          { type: 'message', role: 'assistant', content: [{ type: 'output_text', text: 'done' }] },
          { type: 'function_call', name: 'g', arguments: '{"x":1}' }
        ]
      })
    )!
    expect(r.message!.parts).toEqual([{ kind: 'thinking', text: 'plan' }, { kind: 'text', text: 'done' }, { kind: 'toolCall', name: 'g', args: '{"x":1}' }])
  })

  it('Gemini: one response, or a JSON list of streamed chunks joined', () => {
    expect(replyTranscript(JSON.stringify({ candidates: [{ content: { role: 'model', parts: [{ text: 'hi' }] } }] }))!.message!.parts).toEqual([{ kind: 'text', text: 'hi' }])
    const chunks = [{ candidates: [{ content: { parts: [{ text: '你' }] } }] }, { candidates: [{ content: { parts: [{ text: '好' }] } }] }]
    expect(replyTranscript(JSON.stringify(chunks))!.message!.parts).toEqual([{ kind: 'text', text: '你好' }])
  })

  it('no answer: an error object has no message, text that is neither JSON nor a stream is null', () => {
    expect(replyTranscript(JSON.stringify({ type: 'error', error: { message: 'slow down' } }))).toEqual({ message: null, incomplete: false })
    expect(replyTranscript('<html>bad gateway</html>')).toBeNull()
    expect(replyTranscript('')).toBeNull()
  })
})

describe('previewText', () => {
  it('the text parts on one line, cut with an ellipsis', () => {
    expect(previewText({ role: 'user', parts: [{ kind: 'text', text: 'a\n\nb' }, { kind: 'image' }, { kind: 'text', text: 'c' }] })).toBe('a b c')
    expect(previewText({ role: 'user', parts: [{ kind: 'text', text: 'x'.repeat(10) }] }, 4)).toBe('xxxx…')
    expect(previewText(null)).toBe('')
  })
})
