import { isAxiosError } from 'axios'
import { api } from './client'

const base = '/admin/faces'

export interface FaceRun {
  id: number
  status: 'scanning' | 'clustering' | 'paused' | 'completed' | 'failed'
  resume_status: string
  total: number
  done: number
  detected: number
  failures: number
  seconds: number
  created_at: string
  error?: string
}
export interface FaceStatus { public_total: number; online: boolean; run: FaceRun | null }
export interface FaceCard { id: number; name?: string; cover: number; count: number }
export interface FaceBox {
  id: number
  photo_id: number
  x: number; y: number; w: number; h: number
  person_id: number
  name: string
}
export interface FaceFailure { photo_id: number; error: string }
export interface PeoplePhoto { id: number; thumbnail_url: string; taken_at: string }
export interface FaceEdit {
  action: 'confirm' | 'ignore' | 'remove' | 'merge'
  face_ids?: number[]
  run?: number
  group?: number
  target_group?: number
  person_id?: number
  expected_person?: number
  name?: string
}

export const faceCropURL = (id: number) => '/api/v1/admin/faces/crops/' + id
export const photoThumbURL = (id: number) => '/api/v1/thumbnails/' + id + '.webp'

export function faceError(error: unknown) {
  if (isAxiosError(error) && typeof error.response?.data?.error === 'string') return error.response.data.error
  return '操作失败，请稍后重试'
}

export async function faceStatus() {
  return (await api.get<FaceStatus>(base + '/status')).data
}

export async function startFaceRun(options: { retry_run?: number; cluster_only?: boolean } = {}) {
  await api.post(base + '/runs', options)
}

export async function controlFaceRun(id: number, action: 'pause' | 'resume') {
  await api.post(base + '/runs/' + id + '/control', { action })
}

export async function failedFacePhotos(id: number, after = 0) {
  return (await api.get<FaceFailure[]>(base + '/runs/' + id + '/failures', { params: { after } })).data ?? []
}

export async function faceCards(kind: 'groups' | 'people', after = 0) {
  return (await api.get<{ run: number; items: FaceCard[] }>(base + '/cards', { params: { kind, after } })).data
}

export async function faceBoxes(kind: 'group' | 'photo' | 'person', id: number, run = 0, after = 0) {
  return (await api.get<FaceBox[]>(base + '/boxes', { params: { kind, id, run, after } })).data ?? []
}

export async function reviewFaces(edit: FaceEdit) {
  return (await api.post<{ edit_id: number }>(base + '/review', edit)).data.edit_id
}

export async function undoFaceReview(id: number) {
  await api.post(base + '/undo/' + id)
}

export async function patchPerson(id: number, values: { name?: string; cover?: number }) {
  await api.patch(base + '/people/' + id, values)
}

export async function peoplePhotos(params: { people: string; from?: string; to?: string; album_id?: number; cursor?: string }) {
  return (await api.get<{ items: PeoplePhoto[]; next_cursor: string }>(base + '/photos', { params })).data
}
