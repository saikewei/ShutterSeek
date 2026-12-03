<template>
  <!-- Auth / invite pages render standalone on every device -->
  <router-view v-if="chromeless" />

  <!-- Mobile browsing uses document scrolling for iOS browser chrome.
       Creation editors keep the shell fixed and scroll their transcript.
       The top bar is sticky and the tab bar is fixed. -->
  <div v-else-if="isMobileShell" class="min-h-svh bg-canvas text-ink"
    :class="{ 'creation-mobile-shell': creationWorkspaceActive }"
    :style="creationWorkspaceActive ? { height: editorViewport.height + 'px', top: editorViewport.top + 'px' } : undefined"
    :data-editor-keyboard="creationWorkspaceActive && editorKeyboardOpen ? 'true' : undefined">
    <MobileTopBar v-show="!creationWorkspaceActive || !editorKeyboardOpen" ref="topBar" />

    <main :class="{ 'creation-mobile-main': creationWorkspaceActive }"
      :style="{ paddingBottom: creationWorkspaceActive && editorKeyboardOpen ? '0px' : 'calc(var(--ss-tabbar-h) + env(safe-area-inset-bottom))' }">
      <router-view v-slot="{ Component }">
        <Transition name="page" mode="out-in">
          <component :is="Component" />
        </Transition>
      </router-view>
    </main>

    <MobileTabBar v-if="!creationWorkspaceActive || !editorKeyboardOpen" />
  </div>

  <!-- Desktop shell -->
  <div v-else class="flex h-screen supports-[height:100dvh]:h-dvh overflow-hidden bg-canvas text-ink">
    <!-- Sidebar -->
    <nav class="w-48 shrink-0 bg-raised border-r border-line flex flex-col">
      <div class="px-4 pt-5 pb-4">
        <h1 class="font-display text-base font-medium tracking-wide text-ink">ShutterSeek</h1>
        <p class="text-[9px] tracking-[0.2em] uppercase text-ink-3 mt-1">Private Archive</p>
      </div>
      <div v-if="isAdmin" class="px-3 pb-2">
        <router-link
          to="/upload"
          class="btn-primary w-full px-3 py-2 text-sm gap-1.5"
          :class="$route.path === '/upload' ? 'ring-2 ring-accent/60' : ''"
        >
          <svg class="w-4 h-4" fill="none" viewBox="0 0 24 24" stroke-width="1.8" stroke="currentColor">
            <path stroke-linecap="round" stroke-linejoin="round" d="M12 16.5V4.5m0 0L7.5 9M12 4.5 16.5 9M4.5 19.5h15" />
          </svg>
          上传照片
        </router-link>
      </div>
      <div class="flex-1 py-2">
        <router-link
          to="/"
          class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
          :class="$route.path === '/' ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
        >
          <span v-if="$route.path === '/'" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
          全部照片
        </router-link>
        <router-link
          to="/albums"
          class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
          :class="$route.path.startsWith('/albums') ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
        >
          <span v-if="$route.path.startsWith('/albums')" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
          相册
        </router-link>
        <router-link
          to="/search"
          class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
          :class="$route.path === '/search' ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
        >
          <span v-if="$route.path === '/search'" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
          搜索
        </router-link>
        <router-link
          v-if="creationsEnabled"
          to="/creations"
          class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
          :class="creationsActive ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
          :aria-current="creationsActive ? 'page' : undefined"
        >
          <span v-if="creationsActive" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent" aria-hidden="true"></span>
          AI 创作
        </router-link>
        <template v-if="isAdmin">
          <div class="border-t border-line my-2 mx-4"></div>
          <router-link
            to="/admin"
            class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
            :class="adminHomeActive ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
          >
            <span v-if="adminHomeActive" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
            管理
          </router-link>
          <router-link
            to="/admin/invites"
            class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
            :class="$route.path === '/admin/invites' ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
          >
            <span v-if="$route.path === '/admin/invites'" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
            邀请
          </router-link>
          <router-link
            to="/admin/agent-logs"
            class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
            :class="$route.path === '/admin/agent-logs' ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
          >
            <span v-if="$route.path === '/admin/agent-logs'" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
            Agent 日志
          </router-link>
          <router-link
            to="/admin/logs"
            class="relative block px-4 py-2 text-sm transition-colors duration-150 rounded-r-md"
            :class="$route.path === '/admin/logs' ? 'text-ink font-semibold bg-accent-soft' : 'text-ink-2 hover:text-ink hover:bg-white/5'"
          >
            <span v-if="$route.path === '/admin/logs'" class="absolute left-0 top-1.5 bottom-1.5 w-[2.5px] rounded-full bg-accent"></span>
            日志
          </router-link>
        </template>
      </div>
      <div class="px-4 py-3 border-t border-line flex items-center justify-between">
        <span class="text-xs text-ink-3">{{ authState.user?.username }}</span>
        <button @click="doLogout" class="text-xs text-ink-3 hover:text-ink-2 transition-colors duration-150">退出</button>
      </div>
    </nav>

    <!-- Main content -->
    <main data-scroll-host class="flex-1 min-w-0 min-h-0 overscroll-none" :class="creationWorkspaceActive ? 'overflow-hidden' : 'overflow-auto'">
      <router-view />
    </main>
  </div>
</template>

<script setup lang="ts">
import { creationsEnabled } from "@/stores/creations"
import { computed, onMounted, onUnmounted, provide, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { authState, isAdmin, clearUser } from '@/stores/auth'
import { isMobileShell } from '@/stores/device'
import { topOffsetKey, useElementHeight } from '@/lib/chrome'
import { logout } from '@/api/auth'
import MobileTopBar from '@/components/mobile/MobileTopBar.vue'
import MobileTabBar from '@/components/mobile/MobileTabBar.vue'

const route = useRoute()
const router = useRouter()
const creationsActive = computed(() => route.path === '/creations' || route.path.startsWith('/creations/'))
const creationWorkspaceActive = computed(() => creationsActive.value && !!route.params.id)
const editorViewport = ref({ height: window.innerHeight, top: 0 })
const editorInputFocused = ref(false)
const editorFocusHeight = ref(window.innerHeight)
const editorKeyboardResized = ref(false)
// Some browsers resize both viewports for the keyboard, making a height ratio insufficient.
const editorKeyboardOpen = computed(() =>
  editorInputFocused.value && (!editorKeyboardResized.value || editorViewport.value.height < editorFocusHeight.value * 0.8) ||
  editorViewport.value.height < window.innerHeight * 0.8
)
function updateEditorFocus() {
  const element = document.activeElement
  const focused = element instanceof HTMLElement && (
    element.isContentEditable ||
    element instanceof HTMLTextAreaElement && !element.disabled && !element.readOnly ||
    element instanceof HTMLInputElement && !element.disabled && !element.readOnly &&
      ['text', 'search', 'email', 'url', 'tel', 'number', 'password'].includes(element.type)
  )
  if (focused && !editorInputFocused.value) {
    editorFocusHeight.value = Math.max(window.innerHeight, editorViewport.value.height)
    editorKeyboardResized.value = false
  }
  editorInputFocused.value = focused
}
function onEditorFocusOut() { queueMicrotask(updateEditorFocus) }
function updateEditorViewport() {
  const viewport = window.visualViewport
  editorViewport.value = { height: viewport?.height || window.innerHeight, top: viewport?.offsetTop || 0 }
  if (editorInputFocused.value && editorViewport.value.height < editorFocusHeight.value * 0.8) {
    editorKeyboardResized.value = true
  }
}
onMounted(() => {
  updateEditorViewport()
  document.addEventListener('focusin', updateEditorFocus)
  document.addEventListener('focusout', onEditorFocusOut)
  window.addEventListener('resize', updateEditorViewport)
  window.visualViewport?.addEventListener('resize', updateEditorViewport)
  window.visualViewport?.addEventListener('scroll', updateEditorViewport)
})
onUnmounted(() => {
  document.removeEventListener('focusin', updateEditorFocus)
  document.removeEventListener('focusout', onEditorFocusOut)
  window.removeEventListener('resize', updateEditorViewport)
  window.visualViewport?.removeEventListener('resize', updateEditorViewport)
  window.visualViewport?.removeEventListener('scroll', updateEditorViewport)
})


// Login / invite pages render without any app chrome.
const chromeless = computed(() => !!route.meta.chromeless)

// The dashboard and the status page share one sidebar entry.
const adminHomeActive = computed(
  () => route.path === '/admin' || route.path === '/admin/status',
)

// Height of the sticky top bar, published so pages and the photo grid can
// stack their own sticky headers underneath it. Zero on the desktop shell,
// where no top bar exists.
const topBar = ref<{ $el?: unknown } | null>(null)
const topBarH = useElementHeight(() => {
  const el = topBar.value?.$el
  return el instanceof HTMLElement ? el : null
})
provide(topOffsetKey, () => topBarH.value)

async function doLogout() {
  try { await logout() } catch { /* ignore */ }
  clearUser()
  router.push('/login')
}
</script>

<style>
/* Editors keep panels fixed; browsing routes retain document scrolling. */
.creation-mobile-shell { position: fixed; inset-inline: 0; min-height: 0; display: flex; flex-direction: column; overflow: hidden; }
.creation-mobile-main { flex: 1; min-height: 0; overflow: hidden; }
.creation-mobile-shell > header { flex-shrink: 0; }
.creation-mobile-shell[data-editor-keyboard="true"] .creation-page > header,
.creation-mobile-shell[data-editor-keyboard="true"] .panel-switch { display: none; }
</style>
