<template>
  <div class="space-y-4">
    <!-- Conversation & Delivery Header -->
    <section class="rounded-xl bg-raised border border-line p-4">
      <div class="flex flex-wrap items-center gap-2">
        <span
          class="px-2.5 py-0.5 text-[11px] font-medium rounded-full"
          :class="trace.status === 'error' ? 'bg-danger-soft text-danger-ink' : 'bg-success/15 text-success'"
        >
          {{ trace.status === 'error' ? '异常' : '成功' }}
        </span>
        <span
          class="px-2.5 py-0.5 text-[11px] rounded-full border"
          :class="trace.scope === 'admin'
            ? 'border-accent/40 bg-accent-soft text-accent-strong'
            : 'border-line-strong bg-surface text-ink-2'"
        >
          {{ trace.scope === 'admin' ? '主人全库' : '公开范围' }}
        </span>
        <span class="chip-ghost">{{ formatConvLabel(trace.conv_key) }}</span>
        <span class="text-[11px] text-ink-3 tabular-nums">{{ trace.id }}</span>
        <span class="ml-auto text-[11px] text-ink-3 tabular-nums">{{ formatTraceTime(trace.started_at) }}</span>
      </div>

      <!-- Turn metrics row -->
      <div class="mt-3 grid grid-cols-2 sm:grid-cols-5 gap-2">
        <div class="rounded-lg bg-surface border border-line px-3 py-2">
          <p class="text-[11px] text-ink-3">总耗时</p>
          <p class="mt-0.5 text-sm font-medium text-ink tabular-nums">{{ formatDuration(trace.duration_ms) }}</p>
        </div>
        <div class="rounded-lg bg-surface border border-line px-3 py-2">
          <p class="text-[11px] text-ink-3">LLM / 识图</p>
          <p class="mt-0.5 text-sm font-medium text-ink tabular-nums">
            {{ trace.llm_calls }} <span class="text-ink-3">/</span>
            <span class="text-[#B8A2E8]">{{ trace.vision_calls }}</span>
          </p>
        </div>
        <div class="rounded-lg bg-surface border border-line px-3 py-2">
          <p class="text-[11px] text-ink-3">工具调用</p>
          <p class="mt-0.5 text-sm font-medium text-ink tabular-nums">{{ trace.tool_calls }} 次</p>
        </div>
        <div class="rounded-lg bg-surface border border-line px-3 py-2">
          <p class="text-[11px] text-ink-3">总 Token</p>
          <p class="mt-0.5 text-sm font-medium text-ink tabular-nums">{{ formatTokens(trace.total_tokens) }}</p>
        </div>
        <div class="rounded-lg bg-surface border border-line px-3 py-2 col-span-2 sm:col-span-1">
          <p class="text-[11px] text-ink-3">上下文</p>
          <p class="mt-0.5 text-sm font-medium text-ink tabular-nums">
            {{ trace.history_turns }} 轮 · 已发 {{ trace.seen_count }}
          </p>
        </div>
      </div>

      <!-- Prompt & Reply Bubbles -->
      <div class="mt-3 space-y-2.5">
        <div class="rounded-lg bg-surface border border-line px-3.5 py-2.5">
          <p class="text-[11px] text-ink-3 mb-1">用户输入</p>
          <p class="text-sm text-ink whitespace-pre-wrap break-words select-text leading-relaxed">{{ trace.user_message }}</p>
        </div>

        <div v-if="trace.error" class="rounded-lg bg-danger-soft border border-danger/30 px-3.5 py-2.5">
          <p class="text-[11px] text-danger-ink mb-1">错误信息</p>
          <p class="text-xs text-danger-ink font-mono whitespace-pre-wrap break-all select-text">{{ trace.error }}</p>
        </div>

        <div v-if="trace.reply" class="rounded-lg bg-surface border border-line px-3.5 py-2.5">
          <p class="text-[11px] text-accent-strong mb-1">照片姬回复</p>
          <p class="text-sm text-ink-2 whitespace-pre-wrap break-words select-text leading-relaxed">{{ trace.reply }}</p>
        </div>
      </div>

      <!-- Delivered Photos Strip -->
      <div v-if="trace.photo_ids && trace.photo_ids.length > 0" class="mt-3.5">
        <p class="text-xs text-ink-3 mb-2">最终发出的照片（{{ trace.photo_ids.length }} 张，点击查看大图）</p>
        <div class="flex flex-wrap gap-2">
          <button
            v-for="pid in trace.photo_ids"
            :key="pid"
            type="button"
            class="group relative w-20 h-20 rounded-lg overflow-hidden bg-surface border border-line hover:border-accent transition-colors"
            @click="previewPhotoId = pid"
          >
            <img
              :src="photoThumbUrl(pid)"
              :alt="`照片 #${pid}`"
              loading="lazy"
              class="w-full h-full object-cover group-hover:scale-105 transition-transform duration-200"
            />
            <span class="absolute inset-x-0 bottom-0 bg-black/65 px-1.5 py-0.5 text-[10px] text-ink tabular-nums text-left">
              #{{ pid }}
            </span>
          </button>
        </div>
      </div>
    </section>

    <!-- Execution Waterfall / Gantt Timeline -->
    <section v-if="trace.steps && trace.steps.length > 0" class="rounded-xl bg-raised border border-line p-4">
      <div class="flex flex-wrap items-center justify-between gap-2 mb-3">
        <div>
          <h3 class="text-sm font-medium text-ink">调用时序瀑布图</h3>
          <p class="text-[11px] text-ink-3">点击任意阶段可定位并展开详细入参与返回</p>
        </div>
        <div class="flex flex-wrap items-center gap-3 text-[11px] text-ink-2">
          <span class="inline-flex items-center gap-1.5">
            <span class="w-2.5 h-2.5 rounded-sm bg-[#C98862]"></span>LLM 推理
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="w-2.5 h-2.5 rounded-sm bg-[#9E86D8]"></span>多模态识图
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="w-2.5 h-2.5 rounded-sm bg-[#85B08A]"></span>工具调用
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="w-2.5 h-2.5 rounded-sm bg-danger"></span>异常
          </span>
        </div>
      </div>

      <!-- Time axis ticks -->
      <div class="hidden sm:grid grid-cols-[180px_1fr_64px] items-center gap-3 px-2 pb-1.5 text-[10px] text-ink-3 tabular-nums border-b border-line">
        <span>阶段 / 组件</span>
        <div class="flex justify-between">
          <span>0ms</span>
          <span>{{ formatDuration(Math.round(traceTotalMs / 2)) }}</span>
          <span>{{ formatDuration(traceTotalMs) }}</span>
        </div>
        <span class="text-right">耗时</span>
      </div>

      <div class="divide-y divide-line/60">
        <button
          v-for="step in trace.steps"
          :key="step.seq"
          type="button"
          class="w-full text-left grid grid-cols-1 sm:grid-cols-[180px_1fr_64px] items-center gap-1.5 sm:gap-3 px-2 py-2 hover:bg-white/5 rounded-md transition-colors"
          @click="focusStep(step.seq)"
        >
          <div class="flex items-center gap-2 min-w-0">
            <span class="text-[11px] text-ink-3 tabular-nums shrink-0 w-5">#{{ step.seq }}</span>
            <span class="w-2 h-2 rounded-full shrink-0" :class="stepDotClass(step)"></span>
            <span class="text-xs text-ink truncate">{{ stepTitle(step) }}</span>
            <span class="sm:hidden ml-auto text-[11px] text-ink-2 tabular-nums">{{ formatDuration(step.duration_ms) }}</span>
          </div>

          <div class="relative h-5 rounded bg-surface border border-line/70 overflow-hidden">
            <div
              class="absolute inset-y-0.5 rounded-sm transition-all duration-200"
              :class="stepBarClass(step)"
              :style="waterfallBarStyle(step, traceTotalMs)"
              :title="`+${step.start_offset_ms}ms · ${formatDuration(step.duration_ms)}`"
            ></div>
          </div>

          <span class="hidden sm:block text-right text-xs text-ink-2 tabular-nums">
            {{ formatDuration(step.duration_ms) }}
          </span>
        </button>
      </div>
    </section>

    <!-- Token Usage Composition -->
    <section v-if="modelSteps.length > 0 && trace.total_tokens > 0" class="rounded-xl bg-raised border border-line p-4">
      <div class="flex flex-wrap items-center justify-between gap-2 mb-3">
        <div>
          <h3 class="text-sm font-medium text-ink">Token 消耗分布</h3>
          <p class="text-[11px] text-ink-3 tabular-nums">
            输入 {{ formatTokens(trace.prompt_tokens) }} · 输出 {{ formatTokens(trace.completion_tokens) }} · 合计 {{ formatTokens(trace.total_tokens) }}
          </p>
        </div>
        <div class="flex items-center gap-3 text-[11px] text-ink-2">
          <span class="inline-flex items-center gap-1.5">
            <span class="w-2.5 h-2.5 rounded-sm bg-[#C98862]"></span>Prompt 输入
          </span>
          <span class="inline-flex items-center gap-1.5">
            <span class="w-2.5 h-2.5 rounded-sm bg-[#9E86D8]"></span>Completion 输出
          </span>
        </div>
      </div>

      <div class="space-y-2">
        <div v-for="step in modelSteps" :key="`tok-${step.seq}`" class="flex items-center gap-3 text-xs">
          <span class="w-24 shrink-0 text-ink-2 truncate tabular-nums">
            #{{ step.seq }} {{ step.kind === 'vision' ? '识图' : 'LLM' }}
          </span>
          <div class="flex-1 h-3 rounded-full bg-surface border border-line overflow-hidden flex">
            <div
              class="h-full bg-[#C98862]"
              :style="{ width: tokenBarWidth(step.prompt_tokens || 0) }"
            ></div>
            <div
              class="h-full bg-[#9E86D8]"
              :style="{ width: tokenBarWidth(step.completion_tokens || 0) }"
            ></div>
          </div>
          <span class="w-24 shrink-0 text-right text-[11px] text-ink-3 tabular-nums">
            {{ formatTokens(step.prompt_tokens) }} / {{ formatTokens(step.completion_tokens) }}
          </span>
        </div>
      </div>
    </section>

    <!-- Step-by-Step Interactive Inspector -->
    <section v-if="trace.steps && trace.steps.length > 0" class="rounded-xl bg-raised border border-line p-4">
      <div class="flex items-center justify-between mb-3">
        <h3 class="text-sm font-medium text-ink">步骤详情（{{ trace.steps.length }} 步）</h3>
        <button
          type="button"
          class="btn-ghost px-3 py-1 text-xs"
          @click="toggleAll"
        >
          {{ allExpanded ? '全部收起' : '全部展开' }}
        </button>
      </div>

      <div class="space-y-2.5">
        <div
          v-for="step in trace.steps"
          :id="`trace-step-${step.seq}`"
          :key="`detail-${step.seq}`"
          class="rounded-xl bg-surface border overflow-hidden transition-colors"
          :class="highlightedSeq === step.seq ? 'border-accent' : 'border-line'"
        >
          <button
            type="button"
            class="w-full px-3.5 py-2.5 flex flex-wrap items-center gap-2 text-left hover:bg-white/5 transition-colors"
            @click="toggleStep(step.seq)"
          >
            <span class="text-xs text-ink-3 tabular-nums">#{{ step.seq }}</span>
            <span class="px-2 py-0.5 text-[11px] rounded-full" :class="stepBadgeClass(step)">
              {{ stepKindLabel(step) }}
            </span>
            <span class="text-sm font-medium text-ink truncate">{{ step.name }}</span>
            <span v-if="step.status === 'error'" class="px-2 py-0.5 text-[10px] rounded-full bg-danger-soft text-danger-ink">
              失败
            </span>

            <span class="ml-auto flex items-center gap-2.5 text-[11px] text-ink-3 tabular-nums">
              <span v-if="step.total_tokens">{{ formatTokens(step.total_tokens) }} tok</span>
              <span v-else-if="step.result_bytes">{{ (step.result_bytes / 1024).toFixed(1) }} KB</span>
              <span>+{{ step.start_offset_ms }}ms</span>
              <span class="text-ink-2 font-medium">{{ formatDuration(step.duration_ms) }}</span>
              <span class="text-ink-3">{{ isExpanded(step.seq) ? '▾' : '▸' }}</span>
            </span>
          </button>

          <div v-if="isExpanded(step.seq)" class="px-3.5 pb-3.5 pt-2 border-t border-line space-y-3">
            <!-- Vision candidate visual grid when available -->
            <div v-if="visionMap[step.seq]" class="space-y-2">
              <p class="text-xs text-[#C7B5F2]">多模态看图核对结果</p>
              <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                <div
                  v-for="item in visionMap[step.seq]!.items"
                  :key="`${step.seq}-vis-${item.photo_id}`"
                  class="flex gap-2.5 rounded-lg bg-raised border p-2"
                  :class="visionMap[step.seq]!.recommended_ids.includes(item.photo_id)
                    ? 'border-accent/50'
                    : 'border-line'"
                >
                  <button
                    type="button"
                    class="w-16 h-16 shrink-0 rounded-md overflow-hidden bg-surface border border-line hover:border-accent transition-colors"
                    @click="previewPhotoId = item.photo_id"
                  >
                    <img
                      :src="photoThumbUrl(item.photo_id)"
                      :alt="`照片 #${item.photo_id}`"
                      loading="lazy"
                      class="w-full h-full object-cover"
                    />
                  </button>
                  <div class="min-w-0 flex-1">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="text-xs font-medium text-ink tabular-nums">#{{ item.photo_id }}</span>
                      <span class="px-1.5 py-0.5 text-[10px] rounded-full" :class="matchBadgeClass(item.match)">
                        {{ matchLabel(item.match) }}
                      </span>
                      <span
                        v-if="visionMap[step.seq]!.recommended_ids.includes(item.photo_id)"
                        class="px-1.5 py-0.5 text-[10px] rounded-full bg-accent-soft text-accent-strong"
                      >
                        ★ 推荐
                      </span>
                    </div>
                    <p class="mt-1 text-xs text-ink-2 leading-relaxed select-text">{{ item.summary || '—' }}</p>
                  </div>
                </div>
              </div>
            </div>

            <!-- Fallback inspected thumbnail strip when vision JSON couldn't parse -->
            <div v-else-if="step.inspected_photo_ids && step.inspected_photo_ids.length > 0">
              <p class="text-xs text-ink-3 mb-1.5">查看的候选缩略图</p>
              <div class="flex flex-wrap gap-2">
                <button
                  v-for="pid in step.inspected_photo_ids"
                  :key="`${step.seq}-insp-${pid}`"
                  type="button"
                  class="relative w-14 h-14 rounded-md overflow-hidden border border-line hover:border-accent"
                  @click="previewPhotoId = pid"
                >
                  <img :src="photoThumbUrl(pid)" :alt="`#${pid}`" loading="lazy" class="w-full h-full object-cover" />
                  <span class="absolute inset-x-0 bottom-0 bg-black/65 px-1 text-[9px] text-ink tabular-nums">#{{ pid }}</span>
                </button>
              </div>
            </div>

            <!-- Step Error -->
            <div v-if="step.error" class="rounded-lg bg-danger-soft px-3 py-2 text-xs text-danger-ink font-mono select-text break-all">
              {{ step.error }}
            </div>

            <!-- LLM Step Info -->
            <template v-if="step.kind === 'llm' || step.kind === 'vision'">
              <div class="flex flex-wrap gap-2 text-[11px] text-ink-3 tabular-nums">
                <span v-if="step.finish_reason">结束原因：{{ step.finish_reason }}</span>
                <span v-if="step.msg_count">消息数：{{ step.msg_count }}</span>
                <span v-if="step.tool_count">可用工具：{{ step.tool_count }}</span>
                <span v-if="step.total_tokens">Token：{{ step.prompt_tokens }} + {{ step.completion_tokens }} = {{ step.total_tokens }}</span>
              </div>

              <div v-if="step.reasoning" class="rounded-lg bg-raised border border-line p-2.5">
                <p class="text-[11px] text-ink-3 mb-1">思考摘要</p>
                <pre class="text-xs text-ink-2 whitespace-pre-wrap break-words font-sans select-text">{{ step.reasoning }}</pre>
              </div>

              <div v-if="step.tool_calls && step.tool_calls.length > 0" class="space-y-2">
                <p class="text-[11px] text-ink-3">计划调用的工具（{{ step.tool_calls.length }}）</p>
                <div
                  v-for="(tc, idx) in step.tool_calls"
                  :key="`${step.seq}-tc-${idx}`"
                  class="rounded-lg bg-raised border border-line p-2.5"
                >
                  <div class="flex items-center justify-between gap-2 mb-1">
                    <span class="text-xs font-medium text-accent-strong">{{ tc.name }}</span>
                    <button
                      type="button"
                      class="text-[11px] text-ink-3 hover:text-ink"
                      @click="copyText(`tc-${step.seq}-${idx}`, prettyJSON(tc.arguments))"
                    >
                      {{ copiedKey === `tc-${step.seq}-${idx}` ? '已复制' : '复制' }}
                    </button>
                  </div>
                  <pre class="text-xs text-ink-2 font-mono whitespace-pre-wrap break-all select-text overflow-x-auto">{{ prettyJSON(tc.arguments) }}</pre>
                </div>
              </div>

              <div v-if="step.content && !visionMap[step.seq]" class="rounded-lg bg-raised border border-line p-2.5">
                <div class="flex items-center justify-between mb-1">
                  <span class="text-[11px] text-ink-3">模型输出内容</span>
                  <button
                    type="button"
                    class="text-[11px] text-ink-3 hover:text-ink"
                    @click="copyText(`content-${step.seq}`, step.content || '')"
                  >
                    {{ copiedKey === `content-${step.seq}` ? '已复制' : '复制' }}
                  </button>
                </div>
                <pre class="text-xs text-ink-2 whitespace-pre-wrap break-words font-sans select-text">{{ step.content }}</pre>
              </div>
            </template>

            <!-- Tool Step Info -->
            <template v-else>
              <div v-if="step.arguments" class="rounded-lg bg-raised border border-line p-2.5">
                <div class="flex items-center justify-between mb-1">
                  <span class="text-[11px] text-ink-3">工具入参</span>
                  <button
                    type="button"
                    class="text-[11px] text-ink-3 hover:text-ink"
                    @click="copyText(`args-${step.seq}`, prettyJSON(step.arguments))"
                  >
                    {{ copiedKey === `args-${step.seq}` ? '已复制' : '复制' }}
                  </button>
                </div>
                <pre class="text-xs text-ink-2 font-mono whitespace-pre-wrap break-all select-text overflow-x-auto">{{ prettyJSON(step.arguments) }}</pre>
              </div>

              <div v-if="step.result" class="rounded-lg bg-raised border border-line p-2.5">
                <div class="flex items-center justify-between mb-1">
                  <span class="text-[11px] text-ink-3">
                    返回结果<span v-if="step.result_bytes">（{{ step.result_bytes }} 字节）</span>
                  </span>
                  <button
                    type="button"
                    class="text-[11px] text-ink-3 hover:text-ink"
                    @click="copyText(`res-${step.seq}`, prettyJSON(step.result))"
                  >
                    {{ copiedKey === `res-${step.seq}` ? '已复制' : '复制' }}
                  </button>
                </div>
                <pre class="max-h-72 overflow-auto text-xs text-ink-2 font-mono whitespace-pre-wrap break-all select-text">{{ prettyJSON(step.result) }}</pre>
              </div>
            </template>
          </div>
        </div>
      </div>
    </section>

    <!-- Photo Preview Modal -->
    <AppModal
      :open="previewPhotoId !== null"
      :title="previewPhotoId ? `照片 #${previewPhotoId}` : ''"
      :wide="true"
      @close="previewPhotoId = null"
    >
      <div v-if="previewPhotoId !== null" class="flex flex-col items-center gap-3">
        <img
          :src="photoThumbUrl(previewPhotoId)"
          :alt="`照片 #${previewPhotoId}`"
          class="max-h-[65svh] w-auto rounded-lg object-contain bg-surface"
        />
        <div class="flex items-center gap-3 text-xs text-ink-3">
          <span class="tabular-nums">photo_id = {{ previewPhotoId }}</span>
          <a
            :href="photoOriginalUrl(previewPhotoId)"
            target="_blank"
            rel="noopener"
            class="text-accent-strong hover:underline"
          >
            打开原图 ↗
          </a>
        </div>
      </div>
    </AppModal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import AppModal from '@/components/AppModal.vue'
import {
  formatConvLabel,
  formatDuration,
  formatTokens,
  formatTraceTime,
  parseVisionInspection,
  photoOriginalUrl,
  photoThumbUrl,
  prettyJSON,
  traceUniqueKey,
  waterfallBarStyle,
  type AgentTraceRecord,
  type AgentTraceStep,
  type VisionInspectionResult,
} from '@/api/agentTraces'

const props = defineProps<{
  trace: AgentTraceRecord
}>()

const expandedMap = ref<Record<number, boolean>>({})
const highlightedSeq = ref<number | null>(null)
const previewPhotoId = ref<number | null>(null)
const copiedKey = ref('')

// Expand vision & inspect_photos steps automatically when switching traces so insights pop out cleanly.
watch(
  () => traceUniqueKey(props.trace),
  () => {
    const initial: Record<number, boolean> = {}
    for (const st of props.trace.steps || []) {
      if (st.kind === 'vision' || st.name === 'inspect_photos' || st.status === 'error') {
        initial[st.seq] = true
      }
    }
    expandedMap.value = initial
    highlightedSeq.value = null
  },
  { immediate: true },
)

const traceTotalMs = computed(() => {
  let maxEnd = props.trace.duration_ms || 1
  for (const st of props.trace.steps || []) {
    const end = (st.start_offset_ms || 0) + (st.duration_ms || 0)
    if (end > maxEnd) maxEnd = end
  }
  return Math.max(maxEnd, 1)
})

const modelSteps = computed(() =>
  (props.trace.steps || []).filter((st) => st.kind === 'llm' || st.kind === 'vision'),
)

const maxStepTokens = computed(() => {
  let max = 1
  for (const st of modelSteps.value) {
    if ((st.total_tokens || 0) > max) max = st.total_tokens || 0
  }
  return max
})

const visionMap = computed<Record<number, VisionInspectionResult | null>>(() => {
  const out: Record<number, VisionInspectionResult | null> = {}
  for (const st of props.trace.steps || []) {
    out[st.seq] = parseVisionInspection(st)
  }
  return out
})

const allExpanded = computed(() => {
  const steps = props.trace.steps || []
  return steps.length > 0 && steps.every((s) => !!expandedMap.value[s.seq])
})

function isExpanded(seq: number): boolean {
  return !!expandedMap.value[seq]
}

function toggleStep(seq: number) {
  expandedMap.value = { ...expandedMap.value, [seq]: !expandedMap.value[seq] }
}

function toggleAll() {
  const next = !allExpanded.value
  const map: Record<number, boolean> = {}
  for (const st of props.trace.steps || []) {
    map[st.seq] = next
  }
  expandedMap.value = map
}

async function focusStep(seq: number) {
  expandedMap.value = { ...expandedMap.value, [seq]: true }
  highlightedSeq.value = seq
  await nextTick()
  document.getElementById(`trace-step-${seq}`)?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
}

function tokenBarWidth(val: number): string {
  if (!val || maxStepTokens.value <= 0) return '0%'
  return `${Math.min(100, (val / maxStepTokens.value) * 100).toFixed(2)}%`
}

function stepTitle(st: AgentTraceStep): string {
  if (st.kind === 'vision') return '多模态识图'
  if (st.kind === 'llm') return st.name || 'LLM 推理'
  return st.name
}

function stepKindLabel(st: AgentTraceStep): string {
  if (st.kind === 'vision') return '多模态识图'
  if (st.kind === 'llm') return 'LLM'
  return '工具'
}

function stepDotClass(st: AgentTraceStep): string {
  if (st.status === 'error') return 'bg-danger'
  if (st.kind === 'vision') return 'bg-[#9E86D8]'
  if (st.kind === 'llm') return 'bg-[#C98862]'
  return 'bg-[#85B08A]'
}

function stepBarClass(st: AgentTraceStep): string {
  if (st.status === 'error') return 'bg-danger'
  if (st.kind === 'vision') return 'bg-[#9E86D8]'
  if (st.kind === 'llm') return 'bg-[#C98862]'
  return 'bg-[#85B08A]'
}

function stepBadgeClass(st: AgentTraceStep): string {
  if (st.kind === 'vision') return 'bg-[#9E86D8]/20 text-[#C7B5F2]'
  if (st.kind === 'llm') return 'bg-accent-soft text-accent-strong'
  return 'bg-success/15 text-success'
}

function matchLabel(m: string): string {
  if (m === 'high') return '高匹配'
  if (m === 'medium') return '中匹配'
  if (m === 'low') return '低匹配'
  return m
}

function matchBadgeClass(m: string): string {
  if (m === 'high') return 'bg-success/15 text-success'
  if (m === 'medium') return 'bg-accent-soft text-accent-strong'
  return 'bg-danger-soft text-danger-ink'
}

async function copyText(key: string, text: string) {
  if (!text || !navigator.clipboard?.writeText) return
  try {
    await navigator.clipboard.writeText(text)
    copiedKey.value = key
    window.setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
    }, 1500)
  } catch {
    // Ignore clipboard rejection in non-HTTPS dev contexts.
  }
}
</script>
