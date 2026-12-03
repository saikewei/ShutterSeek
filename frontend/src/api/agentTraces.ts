import { api, THUMB_BASE } from './client'

export interface AgentTraceToolCall {
  name: string
  arguments: string
}

export interface AgentTraceStep {
  seq: number
  kind: 'llm' | 'vision' | 'tool' | string
  name: string
  start_offset_ms: number
  duration_ms: number
  status: 'ok' | 'error' | 'running' | string
  finish_reason?: string
  prompt_tokens?: number
  completion_tokens?: number
  total_tokens?: number
  msg_count?: number
  tool_count?: number
  content?: string
  reasoning?: string
  tool_calls?: AgentTraceToolCall[]
  arguments?: string
  result?: string
  result_bytes?: number
  inspected_photo_ids?: number[]
  error?: string
}

export interface AgentTraceRecord {
  id: string
  conv_key: string
  scope: 'admin' | 'public' | string
  status: 'ok' | 'error' | string
  started_at: string
  finished_at: string
  duration_ms: number
  history_turns: number
  seen_count: number
  user_message: string
  reply?: string
  error?: string
  photo_ids?: number[]
  llm_calls: number
  vision_calls: number
  tool_calls: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  steps: AgentTraceStep[]
}

export interface AgentTraceSummary {
  total_turns: number
  ok_turns: number
  error_turns: number
  avg_duration_ms: number
  total_tokens: number
  prompt_tokens: number
  completion_tokens: number
  total_llm_calls: number
  total_vision_calls: number
  total_tool_calls: number
  tool_counts: Record<string, number>
}

export interface AgentTraceListResponse {
  items: AgentTraceRecord[]
  total: number
  summary: AgentTraceSummary
  redis_ok: boolean
}

export interface AgentTraceQuery {
  limit?: number
  offset?: number
  scope?: string
  status?: string
  q?: string
}

export interface VisionInspectionItem {
  photo_id: number
  match: 'high' | 'medium' | 'low' | string
  summary: string
}

export interface VisionInspectionResult {
  items: VisionInspectionItem[]
  recommended_ids: number[]
}

/** Read-only list of qqbot agent call traces for the admin visualizer. */
export async function fetchAgentTraces(params: AgentTraceQuery = {}): Promise<AgentTraceListResponse> {
  const { data } = await api.get<AgentTraceListResponse>('/admin/agent-traces', { params })
  return data
}

/**
 * Builds a collision-free key for trace rows, including legacy records whose
 * in-memory `turn-1` IDs reset whenever qqbot restarted.
 */
export function traceUniqueKey(
  item: Pick<AgentTraceRecord, 'id' | 'started_at' | 'finished_at' | 'conv_key' | 'duration_ms' | 'total_tokens'>,
): string {
  return `${item.id}|${item.started_at || ''}|${item.finished_at || ''}|${item.conv_key || ''}|${item.duration_ms ?? ''}|${item.total_tokens ?? ''}`
}

export function photoThumbUrl(id: number): string {
  return `${THUMB_BASE}/${id}.webp`
}

export function photoOriginalUrl(id: number): string {
  return `/api/v1/photos/${id}/original`
}

export function formatDuration(ms: number | undefined): string {
  if (ms === undefined || !Number.isFinite(ms) || ms < 0) return '—'
  if (ms < 1000) return `${Math.round(ms)}ms`
  return `${(ms / 1000).toFixed(2)}s`
}

export function formatTokens(n: number | undefined): string {
  if (n === undefined || !Number.isFinite(n) || n < 0) return '—'
  if (n >= 10000) return `${(n / 1000).toFixed(1)}k`
  return Math.round(n).toLocaleString()
}

export function formatConvLabel(convKey: string): string {
  if (!convKey) return '未知会话'
  if (convKey.startsWith('dm:')) return `私聊 · ${convKey.slice(3)}`
  if (convKey.startsWith('group:')) return `群聊 · ${convKey.slice(6)}`
  if (convKey.startsWith('debug:')) return `调试 · ${convKey.slice(6)}`
  return convKey
}

export function formatTraceTime(iso: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const pad = (x: number) => String(x).padStart(2, '0')
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

export function prettyJSON(raw: string | undefined): string {
  if (!raw) return ''
  const trimmed = raw.trim()
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2)
  } catch {
    return trimmed
  }
}

export function waterfallBarStyle(
  step: Pick<AgentTraceStep, 'start_offset_ms' | 'duration_ms'>,
  totalMs: number,
): { left: string; width: string } {
  const denom = Math.max(totalMs, 1)
  const rawLeft = (Math.max(0, step.start_offset_ms) / denom) * 100
  const left = Math.min(98, Math.max(0, rawLeft))
  const rawWidth = (Math.max(0, step.duration_ms) / denom) * 100
  const width = Math.min(100 - left, Math.max(2, rawWidth))
  return {
    left: `${left.toFixed(2)}%`,
    width: `${width.toFixed(2)}%`,
  }
}

function stripJSONFences(raw: string): string {
  const s = raw.trim()
  if (!s.startsWith('```')) return s
  const lines = s.split('\n')
  if (lines.length >= 2 && lines[lines.length - 1].trim().startsWith('```')) {
    return lines.slice(1, -1).join('\n').trim()
  }
  return s.replace(/^```[a-zA-Z]*\n?/, '').replace(/```$/, '').trim()
}

/**
 * Extracts structured visual review items from either an `inspect_photos` tool
 * result payload or a `vision` LLM step content payload.
 */
export function parseVisionInspection(step: Pick<AgentTraceStep, 'kind' | 'name' | 'result' | 'content'>): VisionInspectionResult | null {
  let candidateJSON = ''
  if (step.kind === 'vision' && step.content) {
    candidateJSON = stripJSONFences(step.content)
  } else if (step.kind === 'tool' && step.name === 'inspect_photos' && step.result) {
    try {
      const outer = JSON.parse(step.result) as { analysis?: string }
      if (typeof outer.analysis === 'string' && outer.analysis.trim() !== '') {
        candidateJSON = stripJSONFences(outer.analysis)
      }
    } catch {
      return null
    }
  }
  if (!candidateJSON) return null

  try {
    const parsed = JSON.parse(candidateJSON) as {
      items?: Array<{ photo_id?: unknown; match?: unknown; summary?: unknown }>
      recommended_ids?: unknown[]
    }
    if (!Array.isArray(parsed.items)) return null
    const items: VisionInspectionItem[] = parsed.items
      .filter((it) => typeof it?.photo_id === 'number' && it.photo_id > 0)
      .map((it) => ({
        photo_id: it.photo_id as number,
        match: typeof it.match === 'string' ? it.match : 'medium',
        summary: typeof it.summary === 'string' ? it.summary : '',
      }))
    const recommended_ids = Array.isArray(parsed.recommended_ids)
      ? parsed.recommended_ids.filter((id): id is number => typeof id === 'number' && id > 0)
      : []
    if (items.length === 0 && recommended_ids.length === 0) return null
    return { items, recommended_ids }
  } catch {
    return null
  }
}
