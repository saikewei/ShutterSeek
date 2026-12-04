import { ref, watch } from 'vue'
import { api } from '@/api/client'
import { authState } from '@/stores/auth'

export const facesEnabled = ref(false)

watch(() => authState.user, async (user, _previous, cleanup) => {
  facesEnabled.value = false
  if (user?.role !== 'admin') return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  try {
    const { data } = await api.get('/admin/faces/capabilities', { signal: controller.signal })
    if (!controller.signal.aborted) facesEnabled.value = data.enabled === true
  } catch { /* The feature stays hidden if capabilities are unavailable. */ }
}, { immediate: true })
