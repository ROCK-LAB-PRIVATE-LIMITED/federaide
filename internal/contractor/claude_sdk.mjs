import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { createInterface } from 'node:readline'
import { pathToFileURL } from 'node:url'

const write = event => process.stdout.write(JSON.stringify(event) + '\n')

async function run() {
  const [sdkPath, configPath] = process.argv.slice(1)
  if (!sdkPath || !/^([A-Za-z]:[\\/]|[/])/.test(sdkPath)) {
    throw new Error('Provide the absolute path to the installed Claude Agent SDK entry module.')
  }
  if (configPath && !/^([A-Za-z]:[\\/]|[/])/.test(configPath)) {
    throw new Error('The optional Claude SDK configuration path must be absolute.')
  }
  const { query } = await import(pathToFileURL(sdkPath).href)
  const options = configPath ? JSON.parse(await readFile(configPath, 'utf8')) : {}
  const lines = createInterface({ input: process.stdin, crlfDelay: Infinity })
  const messages = lines[Symbol.asyncIterator]()
  const controller = new AbortController()
  lines.once('close', () => controller.abort())

  try {
    const first = await messages.next()
    const task = first.done ? null : JSON.parse(first.value)
    if (task?.type !== 'task' || typeof task.prompt !== 'string') {
      throw new Error('Missing contractor task.')
    }
    let pending = Promise.resolve()
    let deniedByUser = false
    const request = (kind, prompt, secret = false) => {
      const answer = pending.then(async () => {
        const id = randomUUID()
        write({ type: 'request', id, kind, prompt, secret })
        const next = await messages.next()
        const reply = next.done ? null : JSON.parse(next.value)
        if (reply?.type !== 'reply' || reply.id !== id) {
          throw new Error('No matching contractor response.')
        }
        return reply
      })
      pending = answer.then(() => {}, () => {})
      return answer
    }
    const permit = async (tool, input) => {
      try {
        if (tool === 'AskUserQuestion') {
          const answers = {}
          for (const question of input.questions ?? []) {
            const choices = (question.options ?? []).map(option => option.label + ' — ' + option.description)
            const reply = await request('input', [question.header, question.question, ...choices].filter(Boolean).join('\n'))
            answers[question.question] = reply.input ?? ''
          }
          return { behavior: 'allow', updatedInput: { ...input, answers } }
        }
        const reply = await request('approval', tool + '\n' + JSON.stringify(input))
        if (reply.approve) {
          return { behavior: 'allow', updatedInput: input }
        }
        deniedByUser = true
        return { behavior: 'deny', message: 'User denied the contractor tool request.' }
      } catch (error) {
        controller.abort()
        throw error
      }
    }
    const session = query({
      prompt: task.prompt,
      options: { ...options, cwd: process.cwd(), abortController: controller, canUseTool: permit },
    })
    try {
      for await (const event of session) {
        if (event.type !== 'result') continue
        if (event.is_error || event.subtype !== 'success') {
          write({ type: 'error', text: (event.errors ?? [event.subtype]).join('\n') })
        } else if (event.permission_denials?.length) {
          write(deniedByUser
            ? { type: 'error', text: 'The user denied a contractor tool call.' }
            : { type: 'permission_unavailable', text: 'Claude reported denied tool calls.' })
        } else {
          write({ type: 'result', text: event.structured_output == null ? event.result : JSON.stringify(event.structured_output) })
        }
        return
      }
      throw new Error('Claude closed the stream without a result.')
    } finally {
      session.close()
    }
  } finally {
    lines.close()
    process.stdin.pause()
  }
}

run().catch(error => {
  write({ type: 'error', text: String(error.message ?? error) })
  process.exitCode = 1
})
