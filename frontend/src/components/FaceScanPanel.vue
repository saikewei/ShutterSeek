<template>
  <section class="rounded-2xl border border-line bg-raised p-4 sm:p-6">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 class="font-display text-xl text-ink">公开照片扫描</h2>
        <p class="mt-1 text-sm text-ink-3">{{ status ? num(status.public_total) + ' 张公开照片' : '正在读取任务' }} · 1080 缩略图</p>
      </div>
      <span v-if="run" class="rounded-full border border-line px-3 py-1 text-sm text-ink-2">{{ phases[run.status] }}</span>
    </div>
    <p v-if="status && !status.online" role="status" class="mt-3 text-sm text-ink-3">推理服务未连接，已有分组仍可整理。</p>
    <div v-if="run" class="mt-5">
      <progress v-if="run.total > 0 && (run.status === 'scanning' || run.status === 'paused' && run.resume_status === 'scanning')"
        :value="run.done" :max="run.total" class="w-full h-2 accent-accent" aria-label="已处理照片" />
      <progress v-if="run.status === 'clustering'" class="w-full h-2 accent-accent" aria-label="正在整理人物分组" />
      <p class="mt-2 text-sm text-ink tabular-nums">{{ num(run.done) }} / {{ num(run.total) }} 张 · {{ num(run.detected) }} 张脸</p>
      <p v-if="eta" class="mt-1 text-xs text-ink-3">{{ eta }}</p>
      <p v-if="run.error" role="alert" class="mt-2 text-sm text-danger-ink">{{ run.error }}</p>
    </div>
    <div class="flex flex-wrap items-center gap-2 mt-4">
      <button v-if="!active" type="button" class="action primary" :disabled="busy || !status?.online || !status.public_total" @click="ask('scan')">
        {{ run ? '扫描新增公开照片' : '扫描全部公开照片' }}
      </button>
      <button v-if="!active && run" type="button" class="action" :disabled="busy || !status?.online" @click="ask('cluster')">重新聚类</button>
      <button v-if="run && active" type="button" class="action" :disabled="busy || (run.status === 'paused' && !status?.online)" @click="control">
        {{ run.status === 'paused' ? '继续扫描' : '暂停' }}
      </button>
      <button v-if="run?.status === 'completed'" type="button" class="action" @click="$emit('organize')">去整理人物</button>
      <button v-if="run?.failures" type="button" class="action" @click="showFailures">{{ num(run.failures) }} 张处理失败</button>
    </div>
    <p v-if="error" role="alert" class="mt-3 text-sm text-danger-ink">{{ error }}</p>
    <AppModal :open="!!pending" title="启动识别任务" @close="pending = ''">
      <p class="text-sm text-ink-2">{{ confirmText }}</p>
      <template #footer><button class="action primary" type="button" :disabled="busy" @click="start">启动任务</button></template>
    </AppModal>
    <AppModal :open="failuresOpen" title="处理失败的照片" @close="failuresOpen = false">
      <div v-for="item in failures" :key="item.photo_id" class="flex items-center gap-3 py-2 border-b border-line">
        <img :src="photoThumbURL(item.photo_id)" class="w-12 h-10 rounded object-cover" alt="" />
        <p class="text-sm text-ink-2">{{ item.error }}</p>
      </div>
      <button v-if="failures.length && failures.length % 50 === 0" class="action mt-3" type="button" @click="fetchFailures(true)">加载更多</button>
      <p v-if="!failures.length" class="text-sm text-ink-3">当前没有可查看的失败照片。</p>
      <template #footer>
        <button class="action primary" type="button" :disabled="active || !status?.online || busy" @click="ask('retry')">只重试失败照片</button>
      </template>
    </AppModal>
  </section>
</template>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import AppModal from './AppModal.vue'
import { controlFaceRun, faceError, faceStatus, failedFacePhotos, photoThumbURL, startFaceRun, type FaceFailure, type FaceStatus } from '@/api/faces'

defineEmits<{ organize: [] }>()
const status = ref<FaceStatus>()
const error = ref('')
const busy = ref(false)
const pending = ref<'' | 'scan' | 'retry' | 'cluster'>('')
const failuresOpen = ref(false)
const failures = ref<FaceFailure[]>([])
const run = computed(() => status.value?.run)
const active = computed(() => run.value && ['scanning', 'clustering', 'paused'].includes(run.value.status))
const phases = { scanning: '检测与提取特征', clustering: '正在整理人物分组', paused: '已暂停', completed: '结果可查看', failed: '任务失败' }
const num = (value: number) => value.toLocaleString('zh-CN')
const eta = computed(() => {
  const task = run.value
  if (!task || task.status !== 'scanning' || task.done < 30 || !task.seconds) return ''
  const mins = Math.max(1, Math.ceil((task.total - task.done) * task.seconds / task.done / 60))
  return mins >= 60 ? '按当前速度约剩 ' + Math.floor(mins / 60) + ' 小时 ' + mins % 60 + ' 分钟' : '按当前速度约剩 ' + mins + ' 分钟'
})
const confirmText = computed(() => ({
  scan: '扫描当前公开图库中尚未处理的照片，完成后将生成可审核的人物分组。',
  retry: '重新处理当前任务中检测失败且仍公开的照片。',
  cluster: '使用已有的人脸特征重新生成待整理分组。手动合并过的候选组可能被重新拆分，已登记人物和确认标注会保留。',
  '': '',
})[pending.value])

let timer: ReturnType<typeof setTimeout>
let mounted = false
let polling = false
async function refresh() {
  if (polling) return
  polling = true
  try { status.value = await faceStatus() }
  catch (e) { error.value = faceError(e) }
  finally { polling = false }
}

async function poll() {
  if (!document.hidden) await refresh()
  if (mounted) timer = setTimeout(poll, active.value ? 3000 : 6000)
}

function ask(action: 'scan' | 'retry' | 'cluster') {
  failuresOpen.value = false
  pending.value = action
}

async function start() {
  const action = pending.value
  if (!action || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await startFaceRun(action === 'cluster' ? { cluster_only: true } : action === 'retry' ? { retry_run: run.value?.id } : {})
    pending.value = ''
    await refresh()
  } catch (e) { error.value = faceError(e); pending.value = '' }
  finally { busy.value = false }
}

async function control() {
  if (!run.value || busy.value) return
  busy.value = true
  error.value = ''
  try { await controlFaceRun(run.value.id, run.value.status === 'paused' ? 'resume' : 'pause'); await refresh() }
  catch (e) { error.value = faceError(e) }
  finally { busy.value = false }
}

async function fetchFailures(append = false) {
  if (!run.value) return
  try {
    const items = await failedFacePhotos(run.value.id, append ? failures.value[failures.value.length - 1]?.photo_id : 0)
    failures.value = append ? [...failures.value, ...items] : items
  } catch (e) { error.value = faceError(e) }
}

function showFailures() {
  failuresOpen.value = true
  failures.value = []
  void fetchFailures()
}

onMounted(() => { mounted = true; void poll() })
onUnmounted(() => { mounted = false; clearTimeout(timer) })
</script>

<style scoped>
@reference "../style.css";
.action { @apply rounded-lg border border-line bg-canvas px-3 py-2 text-sm text-ink disabled:opacity-40; }
.primary { @apply border-transparent bg-accent text-white; }
</style>
