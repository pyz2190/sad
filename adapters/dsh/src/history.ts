import type { Agent } from '@deepseek-ai/dsh-agent'
import { createUserMessage } from '@deepseek-ai/dsh-llm'
import { render, type Item, type HistoryCheck } from './bridge.js'

declare module '@deepseek-ai/dsh-llm' {
  interface MessageSourceMap {
    devcontext: {
      kind: 'devcontext'
      form: 'recall' | 'invalidated'
      decision: string
      version: string
      validUntil: number
    }
  }
}

type Session = Agent['session']
type Seq = Session['surface']['nodes'][number]
interface Owned {
  message: ReturnType<typeof createUserMessage>
  from: Session['seq']
  seq?: Seq
  label: string
  exposed?: boolean
}

// Never reconstruct ownership from a transcript, a rule ID or a prompt.
// Bind an injection to this exact live session and to the generated message.
export class History {
  private entries = new Map<string, Owned>()
  constructor(private readonly session: Session) {}
  get size() {
    return this.entries.size
  }
  check(): HistoryCheck {
    return { ids: [...this.entries.keys()] }
  }
  exposed() {
    const ids: string[] = []
    if (![...this.entries.values()].some((entry) => !entry.exposed)) return ids
    const visible = this.session.deriveMessages()
    for (const [id, entry] of this.entries) {
      if (
        !entry.exposed &&
        visible.some(
          (m) =>
            m.id === entry.message.id &&
            m.source.kind === 'devcontext' &&
            m.source.decision === id,
        )
      ) {
        entry.exposed = true
        ids.push(id)
      }
    }
    return ids
  }
  inject(agent: Agent, item: Item, version: string, started: number) {
    if (
      agent.session !== this.session ||
      this.entries.has(item.decision_id) ||
      this.size >= 32
    )
      return
    const message = createUserMessage({
      content: [{ type: 'text', text: render([item]) }],
      source: {
        kind: 'devcontext',
        form: 'recall',
        decision: item.decision_id,
        version,
        validUntil: started + item.ttl_ms,
      },
    })
    const from = this.session.seq
    agent.inject(message)
    this.entries.set(item.decision_id, {
      message,
      from,
      label: item.rule_id + '@' + item.revision,
    })
    // DSH claimed the inbox before pre-step. Move this exact message into
    // the accepted step if still queued, without consuming any other input.
    // If the host deferred it, admit() will recheck it on the next claim.
    const pending = agent.inbox.nextStep.find((m) => m.id === message.id)
    if (
      pending?.source.kind === 'devcontext' &&
      pending.source.decision === item.decision_id &&
      JSON.stringify(pending.content) === JSON.stringify(message.content) &&
      agent.inbox.remove(message.id)
    )
      return message
  }

  admit(id: string, messageID: string, valid: boolean) {
    const owned = this.entries.get(id)
    if (!owned || owned.message.id !== messageID) return false
    if (!valid) this.entries.delete(id)
    return valid
  }

  async invalidate(ids: string[], current: () => boolean) {
    const session = this.session
    for (const id of ids) {
      const owned = this.entries.get(id)
      if (!owned || !current()) continue
      const events = await session.readEvents(owned.from)
      if (!current() || this.entries.get(id) !== owned) return
      const matches = events.filter(
        (e) =>
          e.type === 'user/message' &&
          e.surfaceOp === 'append' &&
          e.data.id === owned.message.id &&
          e.data.source.kind === 'devcontext' &&
          e.data.source.form === 'recall' &&
          e.data.source.decision === id &&
          JSON.stringify(e.data.content) ===
            JSON.stringify(owned.message.content),
      )
      // A missing admission (e.g. dropped inbox) is not a compacted message.
      if (matches.length !== 1) continue
      const seq = matches[0].seq
      if (owned.seq !== undefined && owned.seq !== seq) continue
      owned.seq = seq
      const live = session.surface.nodes.includes(seq)
      const marker = createUserMessage({
        content: [
          {
            type: 'text',
            text:
              '[DevContext 已失效 · ' +
              owned.label +
              '] 旧建议不再适用，请重新核实。',
          },
        ],
        source: {
          kind: 'devcontext',
          form: 'invalidated',
          decision: id,
          version: owned.message.id,
          validUntil: 0,
        },
      })
      // Session.append is synchronous. No await between checking surface
      // membership and atomically citing and replacing this one source.
      session.append('user/message', marker, {
        surfaceOp: live
          ? { op: 'replace', startSeq: seq, endSeq: seq }
          : 'append',
        sourceEventSeqs: [seq],
      })
      this.entries.delete(id)
    }
  }
}
