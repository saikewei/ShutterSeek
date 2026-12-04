<template>
  <main class="mx-auto max-w-6xl p-3 sm:p-6">
    <header class="mb-4">
      <RouterLink to="/admin" class="text-xs text-ink-3 hover:text-ink">‹ 管理台</RouterLink>
      <h1 class="mt-1 font-display text-2xl text-ink">人物管理</h1>
    </header>
    <nav class="flex flex-wrap gap-2 mb-4" aria-label="人物管理">
      <button type="button" class="action" :class="{ current: tab === 'people' }" :aria-pressed="tab === 'people'" @click="setTab('people')">整理人物</button>
      <button type="button" class="action" :class="{ current: tab === 'scan' }" :aria-pressed="tab === 'scan'" @click="setTab('scan')">识别任务</button>
    </nav>
    <p v-if="error" role="alert" class="rounded-lg border border-line px-3 py-2 text-sm text-danger-ink mb-3">
      {{ error }}
      <button type="button" class="ml-2 underline" @click="refresh">刷新</button>
    </p>
    <div v-if="undoID" role="status" class="mb-3 flex items-center gap-2 rounded-lg border border-line bg-raised p-3 text-sm text-ink-2">
      <span>人物标注已更新</span>
      <button type="button" class="action quiet" :disabled="saving" @click="undo">撤销</button>
    </div>
    <FaceScanPanel v-if="tab === 'scan'" @organize="setTab('people')" />
    <div v-else class="grid gap-4" :class="detail ? 'sm:grid-cols-[15rem_minmax(0,1fr)]' : ''">
      <section class="min-w-0" :class="{ 'hidden sm:block': detail }">
        <div class="rounded-xl bg-raised border border-line p-3 sm:p-4">
          <div class="flex gap-2 mb-3">
            <button type="button" class="action quiet" :class="{ current: kind === 'groups' }" :aria-pressed="kind === 'groups'" @click="switchKind('groups')">待整理</button>
            <button type="button" class="action quiet" :class="{ current: kind === 'people' }" :aria-pressed="kind === 'people'" @click="switchKind('people')">已登记</button>
          </div>
          <input v-if="kind === 'people'" v-model.trim="personFilter" type="search" aria-label="按姓名筛选" placeholder="按姓名筛选"
            class="field mb-3 w-full" />
          <p v-if="loading" class="text-sm text-ink-3">正在读取人物</p>
          <p v-else-if="!visibleCards.length" class="text-sm text-ink-3">
            {{ kind === 'groups' ? '暂无待整理分组。扫描公开照片后可在这里审核。' : '暂无匹配的已登记人物。' }}
          </p>
          <div class="grid gap-2" :class="detail ? 'grid-cols-2' : 'grid-cols-2 min-[500px]:grid-cols-3 lg:grid-cols-5'">
            <button v-for="card in visibleCards" :key="card.id" type="button"
              class="rounded-xl border p-2 text-left min-w-0 hover:bg-canvas transition-colors"
              :class="detail?.id === card.id ? 'border-accent bg-canvas' : 'border-line'"
              @click="openCard(card)">
              <img :src="faceCropURL(card.cover)" loading="lazy" class="aspect-square w-full object-cover rounded-lg bg-canvas" alt="" />
              <span class="block truncate mt-2 text-sm text-ink">{{ card.name || '未命名分组' }}</span>
              <span class="block text-xs text-ink-3">{{ card.count }} 张照片</span>
            </button>
          </div>
          <button v-if="moreCards && (kind === 'groups' || !personFilter)" class="action mt-3" type="button" @click="loadCards(true)">加载更多</button>
        </div>
      </section>
      <section v-if="detail" class="min-w-0">
        <div class="rounded-xl bg-raised border border-line p-3 sm:p-4">
          <div class="flex flex-wrap items-center gap-2 mb-3">
            <button type="button" class="action quiet shrink-0" @click="closeDetail">‹ 返回</button>
            <h2 class="font-display text-lg text-ink">{{ detail.name || '未命名分组' }}</h2>
            <span class="text-xs text-ink-3">{{ detail.count }} 张照片</span>
            <button v-if="kind === 'people'" type="button" class="action quiet ml-auto" @click="openEdit('rename')">改名</button>
          </div>
          <div v-if="kind === 'people'" class="mb-3">
            <div class="flex gap-2 flex-wrap mb-3">
              <button type="button" class="action quiet" :class="{ current: !personReview }" @click="personReview = false; loadPhotos()">浏览照片</button>
              <button type="button" class="action quiet" :class="{ current: personReview }" @click="personReview = true; loadBoxes()">管理标注</button>
            </div>
            <form v-if="!personReview" class="flex items-end flex-wrap gap-2" @submit.prevent="loadPhotos()">
              <label class="filter">同时出现
                <select v-model.number="together" class="field">
                  <option :value="0">选择另一人</option>
                  <option v-for="person in people.filter(p => p.id !== detail?.id)" :key="person.id" :value="person.id">{{ person.name }}</option>
                </select>
              </label>
              <label class="filter">相册
                <select v-model.number="album" class="field">
                  <option :value="0">所有公开相册</option>
                  <option v-for="item in albums" :key="item.id" :value="item.id">{{ item.title }}</option>
                </select>
              </label>
              <label class="filter">开始日期<input v-model="from" class="field" type="date" /></label>
              <label class="filter">结束日期<input v-model="to" class="field" type="date" /></label>
              <button class="action" type="submit">筛选照片</button>
            </form>
          </div>
          <div v-if="kind === 'people' && !personReview">
            <p v-if="!photos.length" class="text-sm text-ink-3">当前筛选下没有照片。</p>
            <div class="grid grid-cols-2 min-[500px]:grid-cols-3 lg:grid-cols-4 gap-2">
              <button v-for="photo in photos" :key="photo.id" type="button" class="rounded-lg overflow-hidden text-left border border-line"
                @click="photoDialog = { photo: photo.id }">
                <img :src="photo.thumbnail_url" loading="lazy" class="w-full aspect-[4/3] object-cover bg-canvas" alt="" />
                <span class="block px-2 py-1 text-xs text-ink-3">{{ photo.taken_at ? photo.taken_at.slice(0, 10) : '日期未知' }}</span>
              </button>
            </div>
            <button v-if="photoCursor" type="button" class="action mt-3" @click="loadPhotos(true)">加载更多照片</button>
          </div>
          <template v-else>
            <p v-if="!boxes.length" class="text-sm text-ink-3">没有可审核的人脸。</p>
            <div class="grid grid-cols-2 min-[480px]:grid-cols-3 lg:grid-cols-5 gap-2">
              <article v-for="face in boxes" :key="face.id" class="min-w-0 rounded-xl border p-2"
                :class="selected.includes(face.id) ? 'border-accent bg-canvas' : 'border-line'">
                <button type="button" class="w-full" :aria-label="'查看脸框和照片'" @click="photoDialog = { photo: face.photo_id, focus: face.id }">
                  <img :src="faceCropURL(face.id)" alt="人脸裁片" loading="lazy" class="w-full aspect-square object-cover rounded-lg bg-canvas" />
                </button>
                <label class="flex items-center gap-2 min-h-9 text-sm text-ink-2">
                  <input type="checkbox" :checked="selected.includes(face.id)" class="accent-accent" @change="toggle(face.id)" />
                  选择
                </label>
              </article>
            </div>
            <button v-if="moreBoxes" class="action mt-3" type="button" @click="loadBoxes(true)">加载更多</button>
            <div class="sticky bottom-[calc(var(--ss-tabbar-h,0px)+env(safe-area-inset-bottom))] sm:bottom-0 z-10 mt-3 rounded-xl border border-line bg-raised p-2 flex flex-wrap items-center gap-2 shadow-md">
              <span class="px-1 text-xs text-ink-3">已选 {{ selected.length }} 张脸</span>
              <button class="action quiet" type="button" @click="selectPage">全选已加载</button>
              <button v-if="selected.length" class="action quiet" type="button" @click="selected = []">清空</button>
              <button class="action primary" type="button" :disabled="!selected.length" @click="openEdit('confirm')">
                {{ kind === 'groups' ? '登记人物' : '更正人物' }}
              </button>
              <button class="action" type="button" :disabled="!selected.length" @click="openEdit('remove')">
                {{ kind === 'groups' ? '移出分组' : '解除标注' }}
              </button>
              <button v-if="kind === 'groups'" class="action quiet" type="button" :disabled="!selected.length" @click="openEdit('ignore')">忽略</button>
              <button v-if="kind === 'groups'" class="action" type="button" :disabled="cards.length < 2" @click="openEdit('merge')">合并分组</button>
              <button v-if="kind === 'people'" class="action" type="button" :disabled="selected.length !== 1 || saving" @click="cover">设为封面</button>
            </div>
          </template>
        </div>
      </section>
    </div>
    <FacePhotoDialog v-if="photoDialog" :photo="photoDialog.photo" :focus="photoDialog.focus" @close="photoDialog = null" @changed="fromPhoto" />
    <AppModal :open="!!editMode" :title="editTitle" @close="editMode = ''">
      <form v-if="editMode" id="face-edit" class="grid gap-3" @submit.prevent="save()">
        <label v-if="editMode === 'confirm'" class="filter">人物
          <select v-model.number="target" class="field">
            <option :value="0">登记为新人物</option>
            <option v-for="person in people" :key="person.id" :value="person.id">{{ person.name }}</option>
          </select>
        </label>
        <label v-if="editMode === 'rename' || editMode === 'confirm' && target === 0" class="filter">姓名
          <input v-model.trim="name" class="field" maxlength="60" required />
        </label>
        <label v-if="editMode === 'merge'" class="filter">合并到
          <select v-model.number="target" class="field" required>
            <option :value="0" disabled>选择另一个分组</option>
            <option v-for="card in cards.filter(card => card.id !== detail?.id)" :key="card.id" :value="card.id">候选组 {{ card.id }} · {{ card.count }} 张照片</option>
          </select>
          <span v-if="target" class="text-xs text-ink-3">将 {{ detail?.count }} 张照片中的候选与所选分组合并，合并后仍可审核。</span>
        </label>
        <p v-if="editMode === 'remove' || editMode === 'ignore'" class="text-sm text-ink-2">应用到所选的 {{ selected.length }} 张脸。</p>
        <p v-if="error" role="alert" class="text-sm text-danger-ink">{{ error }}</p>
      </form>
      <template #footer>
        <button class="action primary" type="submit" form="face-edit" :disabled="saving || (editMode === 'merge' && !target)">确认</button>
      </template>
    </AppModal>
  </main>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import AppModal from '@/components/AppModal.vue'
import FacePhotoDialog from '@/components/FacePhotoDialog.vue'
import FaceScanPanel from '@/components/FaceScanPanel.vue'
import { faceBoxes, faceCards, faceCropURL, faceError, patchPerson, peoplePhotos, reviewFaces, undoFaceReview, type FaceBox, type FaceCard, type PeoplePhoto } from '@/api/faces'
import { fetchAlbums, type Album } from '@/api/albums'
import { scrollHostToTop } from '@/lib/scrollHost'

const route = useRoute()
const tab = ref<'people' | 'scan'>(route.query.tab === 'scan' ? 'scan' : 'people')
const kind = ref<'groups' | 'people'>(route.query.tab === 'search' ? 'people' : 'groups')
const cards = ref<FaceCard[]>([])
const people = ref<FaceCard[]>([])
const albums = ref<Album[]>([])
const boxes = ref<FaceBox[]>([])
const photos = ref<PeoplePhoto[]>([])
const detail = ref<FaceCard>()
const error = ref('')
const loading = ref(false)
const run = ref(0)
const moreCards = ref(false)
const moreBoxes = ref(false)
const personFilter = ref('')
const visibleCards = computed(() => {
  if (kind.value === 'groups') return [...cards.value].sort((a, b) => b.count - a.count)
  if (!personFilter.value) return cards.value
  return people.value.filter(person => person.name?.includes(personFilter.value))
})
const personReview = ref(false)
const photoCursor = ref('')
const album = ref(0)
const together = ref(0)
const from = ref('')
const to = ref('')
const selected = ref<number[]>([])
const photoDialog = ref<{ photo: number; focus?: number } | null>(null)
const editMode = ref<'' | 'confirm' | 'remove' | 'ignore' | 'merge' | 'rename'>('')
const editTitle = computed(() => ({ confirm: '登记人物', remove: kind.value === 'groups' ? '移出分组' : '解除标注', ignore: '忽略人脸', merge: '合并分组', rename: '修改人物姓名', '': '' })[editMode.value])
const name = ref('')
const target = ref(0)
const undoID = ref(0)
const saving = ref(false)
let cardRequest = 0
let detailRequest = 0

function setTab(value: 'people' | 'scan') {
  tab.value = value
  error.value = ''
  if (value === 'people') void refresh()
}

function closeDetail() {
  detail.value = undefined
  detailRequest++
  selected.value = []
  scrollHostToTop(false)
}

function switchKind(value: 'groups' | 'people') {
  if (value === kind.value) return
  kind.value = value
  closeDetail()
  cards.value = []
  void loadCards()
}

async function loadCards(append = false) {
  const request = ++cardRequest
  const prev = append ? cards.value[cards.value.length - 1]?.id : 0
  loading.value = true
  try {
    const result = await faceCards(kind.value, prev)
    if (request !== cardRequest) return
    const changed = kind.value === 'groups' && run.value && run.value !== result.run
    if (changed) closeDetail()
    run.value = result.run
    cards.value = append && !changed ? [...cards.value, ...result.items] : result.items
    moreCards.value = result.items.length === 60
    const updated = cards.value.find(card => card.id === detail.value?.id)
    if (updated) detail.value = updated
  } catch (e) { if (request === cardRequest) error.value = faceError(e) }
  finally { if (request === cardRequest) loading.value = false }
}

async function loadPeople() {
  try {
    const all: FaceCard[] = []
    let after = 0
    while (true) {
      const { items } = await faceCards('people', after)
      all.push(...items)
      const last = items[items.length - 1]
      if (items.length < 60 || !last) break
      after = last.id
    }
    people.value = all
  } catch (e) { error.value = faceError(e) }
}

function openCard(card: FaceCard) {
  detail.value = card
  boxes.value = []
  photos.value = []
  selected.value = []
  personReview.value = false
  together.value = 0
  if (kind.value === 'people') void loadPhotos()
  else void loadBoxes()
  scrollHostToTop(false)
}

async function loadBoxes(append = false) {
  if (!detail.value) return
  const request = ++detailRequest
  try {
    const page = await faceBoxes(kind.value === 'groups' ? 'group' : 'person', detail.value.id, run.value, append ? boxes.value[boxes.value.length - 1]?.id : 0)
    if (request !== detailRequest) return
    boxes.value = append ? [...boxes.value, ...page] : page
    moreBoxes.value = page.length === 72
    if (!append) selected.value = []
  } catch (e) { if (request === detailRequest) error.value = faceError(e) }
}

async function loadPhotos(append = false) {
  if (!detail.value) return
  const request = ++detailRequest
  try {
    const page = await peoplePhotos({
      people: [detail.value.id, together.value].filter(Boolean).join(','),
      from: from.value || undefined, to: to.value || undefined,
      album_id: album.value || undefined, cursor: append ? photoCursor.value : undefined,
    })
    if (request !== detailRequest) return
    photos.value = append ? [...photos.value, ...page.items] : page.items
    photoCursor.value = page.next_cursor
  } catch (e) { if (request === detailRequest) error.value = faceError(e) }
}

async function refresh() {
  error.value = ''
  await Promise.all([loadCards(), loadPeople()])
  if (detail.value) {
    if (kind.value === 'groups' || personReview.value) await loadBoxes()
    else await loadPhotos()
  }
}

function toggle(id: number) {
  if (selected.value.includes(id)) selected.value = selected.value.filter(item => item !== id)
  else if (selected.value.length < 250) selected.value = [...selected.value, id]
}

function selectPage() {
  selected.value = [...new Set([...selected.value, ...boxes.value.map(face => face.id)])].slice(0, 250)
}

function openEdit(action: NonNullable<typeof editMode.value>) {
  error.value = ''
  target.value = 0
  name.value = action === 'rename' ? detail.value?.name ?? '' : ''
  editMode.value = action
}

async function save() {
  if (!detail.value || !editMode.value || saving.value) return
  saving.value = true
  error.value = ''
  try {
    const mode = editMode.value
    if (mode === 'rename') await patchPerson(detail.value.id, { name: name.value })
    else undoID.value = await reviewFaces({
      action: mode, face_ids: selected.value,
      ...(kind.value === 'groups' ? { run: run.value, group: detail.value.id } : { expected_person: detail.value.id }),
      ...(mode === 'confirm' ? target.value ? { person_id: target.value } : { name: name.value } : {}),
      ...(mode === 'merge' ? { target_group: target.value } : {}),
    })
    if (mode === 'merge') closeDetail()
    editMode.value = ''
    await refresh()
  } catch (e) { error.value = faceError(e) }
  finally { saving.value = false }
}

async function cover() {
  if (!detail.value || !selected.value[0]) return
  saving.value = true
  try { await patchPerson(detail.value.id, { cover: selected.value[0] }); await refresh() }
  catch (e) { error.value = faceError(e) }
  finally { saving.value = false }
}

async function undo() {
  saving.value = true
  try { await undoFaceReview(undoID.value); undoID.value = 0; await refresh() }
  catch (e) { error.value = faceError(e) }
  finally { saving.value = false }
}

function fromPhoto(edit: number) {
  undoID.value = edit
  void refresh()
}

onMounted(() => {
  if (tab.value === 'people') void refresh()
  void fetchAlbums().then(result => { albums.value = result.items.filter(album => album.is_public) }).catch(e => { error.value = faceError(e) })
})
</script>

<style scoped>
@reference "../../style.css";
.action { @apply rounded-lg border border-line bg-canvas px-3 py-2 text-sm text-ink disabled:opacity-40; }
.quiet { @apply border-transparent text-ink-2; }
.current { @apply border-accent text-ink; }
.primary { @apply border-transparent bg-accent text-white; }
.field { @apply rounded-lg border border-line bg-canvas p-2 text-sm text-ink; }
.filter { @apply grid gap-1 text-xs text-ink-3; }
</style>
