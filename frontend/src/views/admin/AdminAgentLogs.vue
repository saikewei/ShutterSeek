<template>
  <div class="p-3 sm:p-4 max-w-7xl mx-auto">
    <!-- Top Header + Controls -->
    <div class="flex flex-wrap items-center justify-between gap-2 mb-3">
      <div>
        <h2 class="font-display text-base text-ink">Agent 调用追踪</h2>
        <p class="text-[11px] text-ink-3">
          可视化查看 照片姬 的推理步数、多模态识图、MCP 工具与耗时分布
        </p>
      </div>
      <div class="flex items-center gap-2">
        <button
          type="button"
          class="pill border transition-colors"
          :class="autoRefresh
            ? 'border-accent/50 bg-accent-soft text-accent-strong'
            : 'border-line-strong bg-raised text-ink-2 hover:text-ink'"
          @click="autoRefresh = !autoRefresh"
        >
          {{ autoRefresh ? '● 自动刷新 5s' : '自动刷新' }}
        </button>
        <button
          type="button"
          class="btn-ghost px-3 py-1.5 text-xs"
          :disabled="loading"
          @click="load"
        >
          {{ loading ? '刷新中...' : '刷新' }}
        </button>
      </div>
    </div>

    <!-- KPI Cards -->
    <div class="grid grid-cols-2 lg:grid-cols-4 gap-2.5">
      <div class="rounded-xl bg-raised border border-line p-3.5">
        <div class="flex items-center justify-between">
          <p class="text-xs text-ink-3">调用轮次</p>
          <span class="inline-flex items-center gap-1 text-[10px]" :class="redisOK ? 'text-success' : 'text-danger-ink'">
            <span class="w-1.5 h-1.5 rounded-full" :class="redisOK ? 'bg-success' : 'bg-danger'"></span>
            {{ redisOK ? 'Redis 正常' : 'Redis 离线' }}
          </span>
        </div>
        <p class="mt-1.5 font-display text-2xl leading-none text-ink tabular-nums">{{ formatTokens(summary.total_turns) }}</p>
        <p class="mt-1.5 text-[11px] text-ink-3 tabular-nums">
          成功 {{ summary.ok_turns }} · 异常 {{ summary.error_turns }}
        </p>
      </div>

      <div class="rounded-xl bg-raised border border-line p-3.5">
        <p class="text-xs text-ink-3">平均端到端耗时</p>
        <p class="mt-1.5 font-display text-2xl leading-none text-ink tabular-nums">{{ formatDuration(summary.avg_duration_ms) }}</p>
        <p class="mt-1.5 text-[11px] text-ink-3 tabular-nums">
          单轮包含检索、识图与总结
        </p>
      </div>

      <div class="rounded-xl bg-raised border border-line p-3.5">
        <p class="text-xs text-ink-3">累计 Token 消耗</p>
        <p class="mt-1.5 font-display text-2xl leading-none text-ink tabular-nums">{{ formatTokens(summary.total_tokens) }}</p>
        <div class="mt-2 h-1.5 rounded-full bg-surface overflow-hidden flex">
          <div class="h-full bg-[#C98862]" :style="{ width: promptShare }"></div>
          <div class="h-full bg-[#9E86D8]" :style="{ width: completionShare }"></div>
        </div>
        <p class="mt-1 text-[10px] text-ink-3 tabular-nums">
          输入 {{ formatTokens(summary.prompt_tokens) }} / 输出 {{ formatTokens(summary.completion_tokens) }}
        </p>
      </div>

      <div class="rounded-xl bg-raised border border-line p-3.5">
        <p class="text-xs text-ink-3">识图 &amp; 工具频次</p>
        <p class="mt-1.5 font-display text-2xl leading-none text-ink tabular-nums">
          <span class="text-[#B8A2E8]">{{ summary.total_vision_calls }}</span>
          <span class="text-sm text-ink-3 mx-1">/</span>
          <span>{{ summary.total_tool_calls }}</span>
        </p>
        <div class="mt-1.5 flex flex-wrap gap-1">
          <span
            v-for="entry in topTools"
            :key="entry.name"
            class="px-1.5 py-0.5 text-[10px] rounded bg-surface border border-line text-ink-2 tabular-nums"
          >
            {{ entry.name }} ×{{ entry.count }}
          </span>
          <span v-if="topTools.length === 0" class="text-[11px] text-ink-3">暂无工具记录</span>
        </div>
      </div>
    </div>

    <!-- Filters -->
    <div class="mt-3 flex flex-wrap items-center gap-2">
      <div class="flex items-center gap-1 rounded-full bg-raised border border-line p-0.5">
        <button
          v-for="opt in scopeOptions"
          :key="opt.key"
          type="button"
          class="px-3 py-1 text-xs rounded-full transition-colors"
          :class="scopeFilter === opt.key ? 'bg-ink text-[#1C1208] font-medium' : 'text-ink-2 hover:text-ink'"
          @click="setScope(opt.key)"
        >
          {{ opt.label }}
        </button>
      </div>

      <div class="flex items-center gap-1 rounded-full bg-raised border border-line p-0.5">
        <button
          v-for="opt in statusOptions"
          :key="opt.key"
          type="button"
          class="px-3 py-1 text-xs rounded-full transition-colors"
          :class="statusFilter === opt.key ? 'bg-ink text-[#1C1208] font-medium' : 'text-ink-2 hover:text-ink'"
          @click="setStatus(opt.key)"
        >
          {{ opt.label }}
        </button>
      </div>

      <div class="flex-1 min-w-[200px] sm:max-w-xs ml-auto flex items-center gap-1.5">
        <input
          v-model="keyword"
          type="search"
          placeholder="搜索提问、回复、工具名..."
          class="input py-1.5 text-xs"
          @keydown.enter="load"
        />
        <button type="button" class="btn-ghost px-3 py-1.5 text-xs shrink-0" @click="load">搜索</button>
      </div>
    </div>

    <p v-if="error" class="mt-3 text-xs text-danger-ink">{{ error }}</p>

    <!-- Empty State -->
    <div
      v-if="!loading && items.length === 0"
      class="mt-4 rounded-xl bg-raised border border-line px-6 py-12 text-center"
    >
      <p class="text-sm text-ink-2">暂无 Agent 调用记录</p>
      <p class="mt-1.5 text-xs text-ink-3">
        通过 QQ 向「照片姬」发送找图消息后，每一轮 LLM 推理、多模态识图和 MCP 工具耗时都会实时呈现在这里。
      </p>
    </div>

    <!-- Master-Detail Workspace -->
    <div v-else-if="items.length > 0" class="mt-4 lg:grid lg:grid-cols-[360px_1fr] lg:gap-4 items-start">
      <!-- Trace List (hidden on mobile when inspecting a trace) -->
      <div
        class="space-y-1.5 lg:max-h-[calc(100vh-290px)] lg:overflow-y-auto lg:pr-1"
        :class="mobileDetailOpen ? 'hidden lg:block' : 'block'"
      >
        <p class="text-[11px] text-ink-3 px-1 pb-1 tabular-nums">匹配 {{ total }} 条（最多保留最近 200 条）</p>
        <button
          v-for="item in items"
          :key="traceUniqueKey(item)"
          type="button"
          class="w-full text-left rounded-xl border p-3 transition-colors"
          :class="selectedKey === traceUniqueKey(item)
            ? 'bg-surface border-accent'
            : 'bg-raised border-line hover:border-line-strong hover:bg-white/[0.02]'"
          @click="selectTrace(item)"
        >
          <div class="flex items-center gap-1.5">
            <span
              class="w-2 h-2 rounded-full shrink-0"
              :class="item.status === 'error' ? 'bg-danger' : 'bg-success'"
            ></span>
            <span
              class="px-1.5 py-0.5 text-[10px] rounded"
              :class="item.scope === 'admin' ? 'bg-accent-soft text-accent-strong' : 'bg-surface text-ink-2'"
            >
              {{ item.scope === 'admin' ? '全库' : '公开' }}
            </span>
            <span class="text-[11px] text-ink-3 truncate">{{ formatConvLabel(item.conv_key) }}</span>
            <span class="ml-auto text-[11px] text-ink-2 tabular-nums shrink-0">{{ formatDuration(item.duration_ms) }}</span>
          </div>

          <p class="mt-1.5 text-sm text-ink line-clamp-2 leading-snug">{{ item.user_message }}</p>

          <div class="mt-2 flex flex-wrap items-center gap-2 text-[11px] text-ink-3 tabular-nums">
            <span>{{ formatTraceTime(item.started_at) }}</span>
            <span>·</span>
            <span>LLM {{ item.llm_calls }}</span>
            <span v-if="item.vision_calls > 0" class="text-[#B8A2E8]">· 识图 {{ item.vision_calls }}</span>
            <span>· 工具 {{ item.tool_calls }}</span>
            <span v-if="item.photo_ids && item.photo_ids.length > 0" class="ml-auto text-success">
              出图 {{ item.photo_ids.length }} 张
            </span>
          </div>
        </button>
      </div>

      <!-- Detail Pane -->
      <div v-if="selectedTrace" :class="mobileDetailOpen ? 'block' : 'hidden lg:block'">
        <div class="lg:hidden mb-3">
          <button type="button" class="btn-ghost px-3 py-1.5 text-xs" @click="mobileDetailOpen = false">
            ← 返回记录列表
          </button>
        </div>
        <AgentTraceDetail :trace="selectedTrace" />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import AgentTraceDetail from '@/components/AgentTraceDetail.vue'
import {
  fetchAgentTraces,
  formatConvLabel,
  formatDuration,
  formatTokens,
  formatTraceTime,
  traceUniqueKey,
  type AgentTraceRecord,
  type AgentTraceSummary,
} from '@/api/agentTraces'

const emptySummary: AgentTraceSummary = {
  total_turns: 0,
  ok_turns: 0,
  error_turns: 0,
  avg_duration_ms: 0,
  total_tokens: 0,
  prompt_tokens: 0,
  completion_tokens: 0,
  total_llm_calls: 0,
  total_vision_calls: 0,
  total_tool_calls: 0,
  tool_counts: {},
}

const items = ref<AgentTraceRecord[]>([])
const total = ref(0)
const summary = ref<AgentTraceSummary>({ ...emptySummary })
const redisOK = ref(true)
const loading = ref(false)
const error = ref('')

const scopeFilter = ref('')
const statusFilter = ref('')
const keyword = ref('')
const autoRefresh = ref(false)

const selectedKey = ref<string | null>(null)
const mobileDetailOpen = ref(false)

let refreshTimer: number | null = null

const scopeOptions = [
  { key: '', label: '全部权限' },
  { key: 'admin', label: '主人全库' },
  { key: 'public', label: '公开范围' },
]

const statusOptions = [
  { key: '', label: '全部状态' },
  { key: 'ok', label: '成功' },
  { key: 'error', label: '异常' },
]

const selectedTrace = computed<AgentTraceRecord | null>(() => {
  if (items.value.length === 0) return null
  return items.value.find((it) => traceUniqueKey(it) === selectedKey.value) || items.value[0]
})

const promptShare = computed(() => {
  const sum = summary.value.prompt_tokens + summary.value.completion_tokens
  if (sum <= 0) return '0%'
  return `${((summary.value.prompt_tokens / sum) * 100).toFixed(1)}%`
})

const completionShare = computed(() => {
  const sum = summary.value.prompt_tokens + summary.value.completion_tokens
  if (sum <= 0) return '0%'
  return `${((summary.value.completion_tokens / sum) * 100).toFixed(1)}%`
})

const topTools = computed(() =>
  Object.entries(summary.value.tool_counts || {})
    .map(([name, count]) => ({ name, count }))
    .sort((a, b) => b.count - a.count)
    .slice(0, 4),
)

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const data = await fetchAgentTraces({
      limit: 100,
      scope: scopeFilter.value || undefined,
      status: statusFilter.value || undefined,
      q: keyword.value.trim() || undefined,
    })
    items.value = data.items || []
    total.value = data.total || 0
    summary.value = data.summary || { ...emptySummary }
    redisOK.value = data.redis_ok
    if (items.value.length > 0 && (!selectedKey.value || !items.value.some((it) => traceUniqueKey(it) === selectedKey.value))) {
      selectedKey.value = traceUniqueKey(items.value[0])
    } else if (items.value.length === 0) {
      selectedKey.value = null
      mobileDetailOpen.value = false
    }
  } catch {
    error.value = '加载 Agent 调用日志失败，请稍后重试'
  } finally {
    loading.value = false
  }
}

function setScope(next: string) {
  scopeFilter.value = next
  load()
}

function setStatus(next: string) {
  statusFilter.value = next
  load()
}

function selectTrace(item: AgentTraceRecord) {
  selectedKey.value = traceUniqueKey(item)
  mobileDetailOpen.value = true
}

watch(autoRefresh, (enabled) => {
  if (refreshTimer !== null) {
    window.clearInterval(refreshTimer)
    refreshTimer = null
  }
  if (enabled) {
    refreshTimer = window.setInterval(() => {
      if (!loading.value) load()
    }, 5000)
  }
})

onMounted(load)

onUnmounted(() => {
  if (refreshTimer !== null) {
    window.clearInterval(refreshTimer)
    refreshTimer = null
  }
})
</script>
