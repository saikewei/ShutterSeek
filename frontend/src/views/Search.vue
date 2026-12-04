<template>
  <div class="bg-canvas text-ink">
    <!-- Search bar, pinned below whatever chrome the shell already has. The
         page itself relies on document scrolling so iOS collapses its own
         address bar while the results move. -->
    <div
      class="sticky z-30 px-4 py-3 border-b border-line bg-raised/95 backdrop-blur"
      :style="{ top: topOffset + 'px' }"
    >
      <div class="flex items-center gap-2">
        <input
          v-model="query"
          class="input flex-1 min-w-0"
          placeholder="输入描述，搜索你的照片"
          :disabled="status === 'loading'"
          @keydown.enter="doSearch"
        />
        <button
          class="shrink-0 rounded-lg bg-accent text-[#1C1208] px-4 py-2 text-sm font-semibold hover:bg-accent-strong transition-colors disabled:opacity-50"
          :disabled="status === 'loading' || !query.trim()"
          @click="doSearch"
        >{{ status === 'loading' ? '搜索中…' : '搜索' }}</button>
      </div>
      <RouterLink v-if="facesEnabled" to="/admin/people?tab=search" class="inline-block mt-2 text-sm text-accent">按人物查找</RouterLink>
      <div v-if="albumID" class="mt-2 flex items-center gap-2 text-xs text-ink-2">
        <span class="chip-ghost px-2 py-1">当前范围：{{ albumTitle(albumID) }}</span>
        <button class="text-ink-3 hover:text-ink transition-colors" @click="clearAlbum">× 清除</button>
      </div>
    </div>

    <!-- Results -->
    <div>
      <div v-if="status === 'idle'" class="flex flex-col items-center justify-center py-24">
        <p class="text-base text-ink-2">输入描述，搜索你的照片</p>
        <p class="mt-1 text-sm text-ink-3">如：海边、猫、雪景</p>
      </div>

      <div v-else-if="status === 'loading'" class="flex items-center justify-center py-24">
        <div class="animate-spin h-6 w-6 border-2 border-line-strong border-t-accent rounded-full"></div>
      </div>

      <div v-else-if="status === 'error'" class="p-4">
        <div class="rounded-lg bg-danger-soft border border-danger/30 text-danger-ink px-4 py-3 text-sm">{{ errorMsg }}</div>
        <button v-if="canRetry" class="mt-3 text-sm text-ink-2 underline" @click="doSearch">重试</button>
      </div>

      <div v-else-if="items.length === 0" class="flex items-center justify-center py-24 text-sm text-ink-3">
        未找到匹配的照片，换个词试试
      </div>

      <PhotoGrid
        v-else
        :fetch-fn="wrapFetch"
        :album-titles="albumTitles"
        single-page
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, inject, watch, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { fetchSearch, type SearchPhotoItem, type SearchResponse } from '@/api/search'
import { fetchAlbums } from '@/api/albums'
import PhotoGrid from '@/components/PhotoGrid.vue'
import { facesEnabled } from "@/stores/faces"
import { topOffsetKey } from '@/lib/chrome'

const route = useRoute()
const router = useRouter()

// Sticks below whatever chrome the shell pinned (the mobile top bar).
const topOffset = computed(inject(topOffsetKey, () => 0))

const query = ref('')
const activeQuery = ref('')
const albumID = ref(0)
const items = ref<SearchPhotoItem[]>([])
const total = ref(0)
const status = ref<'idle' | 'loading' | 'success' | 'error'>('idle')
const errorMsg = ref('')
const canRetry = ref(false)
const albumTitles = ref<Record<number, string>>({})
let controller: AbortController | null = null

function albumTitle(id: number): string {
  return albumTitles.value[id] || `相册 ${id}`
}

// Initialise from the URL. Skipped when q already equals activeQuery and the
// album is unchanged, so our own router.replace() cannot re-trigger a search.
function readURL() {
  const q = typeof route.query.q === 'string' ? route.query.q : ''
  const a = Number(route.query.album_id) || 0
  query.value = q
  const changed = q !== '' && (q !== activeQuery.value || albumID.value !== a)
  albumID.value = a
  if (changed) doSearch()
}

function syncURL() {
  const q: Record<string, string> = {}
  if (activeQuery.value) q.q = activeQuery.value
  if (albumID.value) q.album_id = String(albumID.value)
  router.replace({ path: '/search', query: q })
}

async function doSearch() {
  const q = query.value.trim()
  if (!q) return
  controller?.abort()
  controller = new AbortController()
  activeQuery.value = q
  status.value = 'loading'
  canRetry.value = false
  syncURL()
  try {
    const data = await fetchSearch(
      { q, album_id: albumID.value || undefined, limit: 200 },
      controller.signal,
    )
    items.value = data.items
    total.value = data.total
    status.value = 'success'
  } catch (e: any) {
    if (e?.name === 'CanceledError' || e?.code === 'ERR_CANCELED') return
    if (e?.response?.status === 403) {
      errorMsg.value = '无权访问该相册'
    } else if (e?.response?.status === 503) {
      errorMsg.value = '搜索服务不可用，请稍后重试'
      canRetry.value = true
    } else {
      errorMsg.value = '搜索失败，请稍后重试'
    }
    status.value = 'error'
  }
}

function clearAlbum() {
  albumID.value = 0
  if (activeQuery.value) doSearch()
}

// Adapter for PhotoGrid's fetchFn signature: search is single-page, so it
// reports an empty cursor.
function wrapFetch(
  params: { limit: number; cursor?: string },
  signal?: AbortSignal,
): Promise<SearchResponse & { next_cursor: string }> {
  return fetchSearch(
    { q: activeQuery.value, album_id: albumID.value || undefined, limit: params.limit },
    signal,
  ).then((data) => ({ ...data, next_cursor: '' }))
}

watch(() => route.query, readURL)

onMounted(async () => {
  try {
    const data = await fetchAlbums()
    const map: Record<number, string> = {}
    for (const a of data.items) map[a.id] = a.title
    albumTitles.value = map
  } catch {
    // Missing album titles do not affect searching
  }
  readURL()
})
</script>
