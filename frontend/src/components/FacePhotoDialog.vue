<template>
  <AppModal :open="true" wide title="照片中的人物" @close="$emit('close')">
    <div class="relative w-fit mx-auto leading-none">
      <img :src="photoThumbURL(photo)" class="block max-h-[48svh] max-w-full w-auto h-auto rounded-lg" alt="包含待标注人脸的照片" />
      <button v-for="face in faces" :key="face.id" type="button"
        class="absolute rounded-sm border-2 focus-visible:outline-2 focus-visible:outline-white"
        :class="active?.id === face.id ? 'border-amber-300 bg-amber-200/15' : 'border-white/70'"
        :style="{ left: face.x * 100 + '%', top: face.y * 100 + '%', width: face.w * 100 + '%', height: face.h * 100 + '%' }"
        :aria-label="face.name || '选择人脸'" :aria-pressed="active?.id === face.id" @click="choose(face)" />
    </div>
    <p v-if="loading" class="mt-4 text-sm text-ink-3">正在读取人脸</p>
    <p v-else-if="!faces.length && !error" class="mt-4 text-sm text-ink-3">这张照片暂无人脸记录。扫描公开照片后可在这里标注。</p>
    <div v-if="faces.length" class="flex flex-wrap gap-2 mt-4">
      <button v-for="face in faces" :key="face.id" type="button"
        class="flex items-center gap-2 border rounded-lg p-1 pr-2 text-xs"
        :class="active?.id === face.id ? 'border-accent text-ink' : 'border-line text-ink-3'"
        :aria-pressed="active?.id === face.id" @click="choose(face)">
        <img :src="faceCropURL(face.id)" class="w-9 h-9 object-cover rounded" alt="" />
        {{ face.name || '待标注' }}
      </button>
    </div>
    <button v-if="more" class="mt-3 text-sm text-accent" type="button" @click="load(true)">加载更多人脸</button>
    <form v-if="active" class="mt-4 flex flex-wrap items-end gap-2" @submit.prevent="save()">
      <label class="grid gap-1 text-xs text-ink-3">
        人物
        <select v-model.number="person" class="rounded-lg bg-canvas border border-line p-2 text-sm text-ink">
          <option :value="0">登记为新人物</option>
          <option v-for="p in people" :key="p.id" :value="p.id">{{ p.name }}</option>
        </select>
      </label>
      <label v-if="!person" class="grid gap-1 text-xs text-ink-3">
        姓名
        <input v-model.trim="name" class="rounded-lg bg-canvas border border-line p-2 text-sm text-ink" maxlength="60" required />
      </label>
      <button type="submit" :disabled="saving" class="rounded-lg bg-accent px-3 py-2 text-sm text-white disabled:opacity-40">确认标注</button>
      <button v-if="active.person_id" type="button" :disabled="saving" class="px-2 py-2 text-sm text-ink-3" @click="save(true)">解除标注</button>
    </form>
    <p v-if="error" role="alert" class="mt-3 text-sm text-danger-ink">{{ error }}</p>
    <p v-if="saved" role="status" class="mt-3 text-sm text-ink-3">人物标注已更新</p>
  </AppModal>
</template>

<script setup lang="ts">
import { onMounted, ref } from 'vue'
import AppModal from './AppModal.vue'
import { faceBoxes, faceCards, faceCropURL, faceError, photoThumbURL, reviewFaces, type FaceBox, type FaceCard } from '@/api/faces'

const props = defineProps<{ photo: number; focus?: number }>()
const emit = defineEmits<{ close: []; changed: [edit: number] }>()
const faces = ref<FaceBox[]>([])
const people = ref<FaceCard[]>([])
const active = ref<FaceBox>()
const person = ref(0)
const name = ref('')
const loading = ref(true)
const more = ref(false)
const saving = ref(false)
const saved = ref(false)
const error = ref('')

function choose(face: FaceBox) {
  active.value = face
  person.value = face.person_id
  name.value = ''
}

async function load(append = false) {
  try {
    const page = await faceBoxes('photo', props.photo, 0, append ? faces.value[faces.value.length - 1]?.id : 0)
    faces.value = append ? [...faces.value, ...page] : page
    more.value = page.length === 72
    const focused = page.find(face => face.id === (active.value?.id ?? props.focus))
    if (focused) choose(focused)
  } catch (e) { error.value = faceError(e) }
  finally { loading.value = false }
}

async function loadPeople() {
  try {
    let after = 0
    const all: FaceCard[] = []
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

async function save(remove = false) {
  if (!active.value || saving.value) return
  saved.value = false
  error.value = ''
  saving.value = true
  try {
    const edit = await reviewFaces({
      action: remove ? 'remove' : 'confirm',
      face_ids: [active.value.id],
      expected_person: active.value.person_id,
      ...(!remove && (person.value ? { person_id: person.value } : { name: name.value })),
    })
    emit('changed', edit)
    await Promise.all([load(), loadPeople()])
    saved.value = true
  } catch (e) { error.value = faceError(e) }
  finally { saving.value = false }
}

onMounted(() => { void load(); void loadPeople() })
</script>
