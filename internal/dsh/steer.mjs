// Only loaded in SR Code's ACP worker. The private pipes leave ACP stdio
// and the single writer of the native session log untouched.
import { realpathSync, writeSync } from 'node:fs'
import { createRequire } from 'node:module'
import { Socket } from 'node:net'
import { createInterface } from 'node:readline'
import { pathToFileURL } from 'node:url'

export const name = 'srcode-steer'
export const inject = ['agents']

export async function apply(ctx) {
  try {
    const resolve = createRequire(realpathSync(process.argv[1])).resolve
    const { createUserMessage } = await import(pathToFileURL(resolve('@deepseek-ai/dsh-llm/message')).href)
    if (typeof createUserMessage !== 'function') return
    const input = new Socket({ fd: 3, readable: true, writable: false }).unref()
    const reply = value => {
      try { writeSync(4, value + '\n') } catch { input.destroy() }
    }
    input.on('error', () => input.destroy())
    createInterface({input}).on('line', line => {
      try {
        const { id, text } = JSON.parse(line)
        const agent = ctx.agents.get(id)
        if (agent?.status !== 'running' || !text?.trim()) return reply('inactive')
        agent.steer(createUserMessage({ source: {kind: 'user'}, content: [{type: 'text', text}] }))
        reply('injected')
      } catch { reply('failed') }
    })
    ctx.on('dispose', () => input.destroy())
    reply('ready')
  } catch {
    // An incompatible DSH installation can still serve ordinary ACP turns.
    try { writeSync(4, 'unsupported\n') } catch {}
  }
}
