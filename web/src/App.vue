<script setup>
import { computed, defineAsyncComponent, nextTick, onMounted, onUnmounted, provide, ref, watch } from "vue";
import { useToast } from "@nuxt/ui/composables";

import {
  S,
  closeTabOnly,
  editLastQueued,
  hasInspector,
  hit,
  init,
  openFile,
  openTerminal,
  projectByID,
  reopenClosedTab,
  selectAdjacentSidebarRow,
  selectAdjacentTab,
  saveActiveFile,
  selectProjectAt,
  selectTaskAt,
  startCurrentTask,
  useErrors,
} from "./store";
import UpdateNotice from "./components/UpdateNotice.vue";
import SideBar from "./components/SideBar.vue";
import MainPanel from "./components/MainPanel.vue";
import InspectorPanel from "./components/InspectorPanel.vue";
import Splitter from "./components/Splitter.vue";
import { MOBILE_QUERY } from "./ui";
import { MACOS } from "./platform";
import { checkRemote, profiles, switchAdjacentProfile } from "./profiles";
import { onRemoteSignIn, remoteID, storage } from "./api";
import { readTour, saveTour } from "./quick-start-state";
import { mobileApp } from "./mobile-app";

/* Everything below is reached by a click or a chord, never by the first
   paint, so its code is fetched from its own chunk the moment it is first
   needed instead of being parsed on the way in. The chunks are built into
   the binary beside the main one, so this is still a read off the local
   server and never a network call. */
const AddProjectModal = defineAsyncComponent(() => import("./components/AddProjectModal.vue"));
const AnalyticsPage = defineAsyncComponent(() => import("./components/AnalyticsPage.vue"));
const analytics = ref(false);
const SettingsModal = defineAsyncComponent(() => import("./components/SettingsModal.vue"));
const CommandPaletteModal = defineAsyncComponent(() => import("./components/CommandPaletteModal.vue"));
const GoToFileModal = defineAsyncComponent(() => import("./components/GoToFileModal.vue"));
const UnsavedModal = defineAsyncComponent(() => import("./components/UnsavedModal.vue"));
const ChoiceMismatchModal = defineAsyncComponent(() => import("./components/ChoiceMismatchModal.vue"));
const NewWorktreeModal = defineAsyncComponent(() => import("./components/NewWorktreeModal.vue"));
const QuickStartTour = defineAsyncComponent(() => import("./components/QuickStartTour.vue"));
const tour = ref({ open: false, step: "welcome" });
function startTour() {
  settings.value = false;
  tour.value = { open: true, step: "welcome" };
}
watch(tour, (value) => saveTour(storage, value), { deep: true });

const expanded = ref(false);
provide("expanded", expanded);
watch([() => S.activeTab, () => S.activeProjectID], () => {
  // The next image of a folder takes the place of the last, expanded or not.
  if (S.stepped?.id === S.activeTab) return;
  S.stepped = null;
  expanded.value = false;
});

const addProject = ref(false);
// The add-project dialog can keep a clone going after it is minimized, so it
// stays mounted after its first use. The other dialogs have no work to keep
// alive and mount only while open.
const addProjectLoaded = ref(false);
const settings = ref(false);
const settingsSection = ref("general");
const commandPalette = ref(false);
const remoteConnect = ref(false);
const RemoteConnectModal = defineAsyncComponent(() => import("./components/RemoteConnectModal.vue"));
const RemoteProfileDialog = defineAsyncComponent(() => import("./components/RemoteProfileDialog.vue"));
onRemoteSignIn(() => checkRemote(remoteID, true));
const goToFile = ref(false);
const sideBar = ref(null);
const mainPanel = ref(null);
const mobileSideBar = ref(null);
const media = window.matchMedia(MOBILE_QUERY);
const mobile = ref(media.matches);
const projectsOpen = ref(false);
const workspaceOpen = ref(false);
const viewportHeight = ref();
const activeProject = computed(() => projectByID(S.activeProjectID));
const drawerUI = {
  content: "mobile-drawer w-[calc(100%-2rem)] max-w-sm",
  header: "min-h-14 p-3",
  body: "flex min-h-0 flex-col overflow-hidden p-0 sm:p-0",
  close: "static ml-auto size-11 justify-center",
};

function closePanels() {
  projectsOpen.value = false;
  workspaceOpen.value = false;
}

// Visual viewport height also follows the software keyboard on Safari. The
// measurement is published on the document element as well, because popovers
// and modals are teleported out of the shell and cannot inherit it from there.
function resizeViewport() {
  const viewport = window.visualViewport;
  viewportHeight.value = mobile.value && viewport?.scale === 1 ? `${viewport.height}px` : undefined;
  const root = document.documentElement.style;
  if (viewportHeight.value) root.setProperty("--mobile-height", viewportHeight.value);
  else root.removeProperty("--mobile-height");
}

function changeLayout() {
  mobile.value = media.matches;
  closePanels();
  resizeViewport();
}

async function showWorkspace() {
  closePanels();
  await nextTick();
  workspaceOpen.value = mobile.value;
}

async function showSidebar(which, path = "") {
  if (mobile.value) {
    workspaceOpen.value = false;
    projectsOpen.value = true;
    await nextTick();
  }
  const panel = mobile.value ? mobileSideBar.value : sideBar.value;
  if (which === "tree") await panel?.showTree(path);
  else if (which === "rename") panel?.editCurrent();
  else panel?.showProjects();
}

/* A file action in the right workspace can land on the left Tree even when it
   is hidden. Reveal the row before opening its working-tree tab in the centre. */
async function showFileInTree(path) {
  await showSidebar("tree", path);
  return openFile(path);
}
provide("showInTree", (path) => showSidebar("tree", path));

// File selections from Tree or Changed also return to the main view.
watch([() => S.activeTab, () => S.activeProjectID], closePanels);
// init() populates the sidebar, the open tabs and everything in them; a slow
// launch — a lot of restored tabs, a cold disk — would otherwise sit there
// looking empty rather than working. Delayed so a launch under a second,
// the common case, never flashes it.
const bootSpinner = ref(false);

/* Settings opens on the requested section. Nested model pickers use the
   provided callback to go straight to Models from their favourites heading. */
function openSettings(id) {
  closePanels();
  settingsSection.value = id;
  settings.value = true;
}
provide("openSettings", openSettings);

function openAddProject() {
  closePanels();
  addProjectLoaded.value = true;
  addProject.value = true;
}

useErrors(useToast());

/* The chords come from Settings, so this reads as a list of actions rather
   than of keys; shortcuts.js does the comparing. Alt+1 … Alt+9 and
   Alt+A … Alt+H are families rather than single chords and stay here. The key
   is read from the physical code: on some layouts Alt and a digit produce a
   different character. */
function onKey(e) {
  // Emit a native quit request so the desktop shell can mark the close as
  // intentional before Wails runs the close-to-tray hook. This is an
  // app-window shortcut, not a global registration; browsers have no
  // injected runtime and keep their own platform quit behaviour.
  const quitModifier = MACOS ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey;
  if (e.code === "KeyQ" && quitModifier && !e.altKey && !e.shiftKey) {
    if (!window.runtime?.EventsEmit) return;
    e.preventDefault();
    if (!e.repeat) window.runtime.EventsEmit("agenttik:quit");
    return;
  }
  for (const [action, offset] of [["profile.next", 1], ["profile.prev", -1]]) {
    if (hit(e, action)) {
      e.preventDefault();
      if (!e.repeat) switchAdjacentProfile(offset);
      return;
    }
  }
  if (hit(e, "page.find")) return run(e, () => mainPanel.value?.find());
  if (hit(e, "task.prev")) return run(e, () => selectAdjacentSidebarRow(-1));
  if (hit(e, "task.next")) return run(e, () => selectAdjacentSidebarRow(1));
  if (hit(e, "tab.prev")) return run(e, () => selectAdjacentTab(-1));
  if (hit(e, "tab.next")) return run(e, () => selectAdjacentTab(1));
  if (hit(e, "task.new")) return run(e, startCurrentTask);
  if (hit(e, "task.rename")) return run(e, () => showSidebar("rename"));
  if (hit(e, "tab.reopen")) return run(e, reopenClosedTab);
  if (hit(e, "file.goto")) return run(e, () => (goToFile.value = true));
  if (hit(e, "goto")) return run(e, () => (commandPalette.value = true));
  if (hit(e, "panel.tree")) return run(e, () => showSidebar("tree"));
  if (hit(e, "panel.projects")) return run(e, () => showSidebar("projects"));
  if (hit(e, "terminal.new")) {
    // Each press starts a real shell in the current project's folder, so a
    // held chord must not start thirty of them.
    e.preventDefault();
    if (!e.repeat) openTerminal();
    return;
  }
  if (hit(e, "file.save")) {
    // The editor handles its own save; this is the same chord with the caret
    // anywhere else on a file tab.
    if (S.tab?.kind === "file") run(e, saveActiveFile);
    return;
  }
  if (hit(e, "prompt.editLast")) {
    // The queue belongs to the conversation in front, so the chord reaches it
    // from the prompt box and from the transcript alike — and is left alone
    // over a file, where Ctrl+E is the editor's to answer.
    if (S.detail && S.tab?.kind !== "file") run(e, editLastQueued);
    return;
  }
  if (hit(e, "tab.close")) {
    // Ctrl+W closes the tab in front, not the task that owns a file.
    // Always consume the chord so it never closes the browser tab, and do
    // not let a held key walk through the rest of the strip.
    e.preventDefault();
    if (!e.repeat) closeTabOnly(S.tab?.id);
    return;
  }

  if (!e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const digit = /^(?:Digit|Numpad)([1-9])$/.exec(e.code);
  if (digit) return run(e, () => selectTaskAt(Number(digit[1])));
  // A … H are the first eight projects, in sidebar order. The letter is
  // always consumed but acts once: pressing it on the project already showing
  // folds its tasks, and a held key would only flap them.
  const letter = /^Key([A-H])$/.exec(e.code);
  if (letter) {
    e.preventDefault();
    if (!e.repeat) selectProjectAt(letter[1].charCodeAt(0) - 65);
  }
}

function run(e, action) {
  e.preventDefault();
  action();
}

onMounted(() => {
  mobileApp()?.watch();
  // The remote this window shows did not answer; its dialog reloads once it does.
  if (!profiles.connecting?.current) {
    const showSpinner = setTimeout(() => (bootSpinner.value = true), 1000);
    init().finally(() => {
      clearTimeout(showSpinner);
      bootSpinner.value = false;
      tour.value = readTour(storage);
    });
  }
  window.addEventListener("keydown", onKey);
  media.addEventListener("change", changeLayout);
  window.visualViewport?.addEventListener("resize", resizeViewport);
  resizeViewport();
});
onUnmounted(() => {
  window.removeEventListener("keydown", onKey);
  media.removeEventListener("change", changeLayout);
  window.visualViewport?.removeEventListener("resize", resizeViewport);
});
</script>

<template>
  <UApp>
    <UpdateNotice />
    <div
      class="app-shell grid h-full bg-default text-default text-sm"
      :style="{
        '--mobile-height': viewportHeight,
        gridTemplateRows: mobile && !expanded ? 'auto minmax(0,1fr)' : undefined,
        gridTemplateColumns: mobile || expanded ? 'minmax(0,1fr)' : hasInspector()
          ? `${S.layout.left}px 1px minmax(0,1fr) 1px ${S.layout.right}px`
          : `${S.layout.left}px 1px minmax(0,1fr)`,
      }"
    >
      <header v-if="mobile" v-show="!expanded" class="mobile-header flex min-w-0 items-center gap-2 border-b border-default bg-muted p-2">
        <USlideover v-model:open="projectsOpen" side="left" title="Projects and tasks" :ui="drawerUI" :content="{ style: { height: viewportHeight } }">
          <UButton
            icon="i-lucide-menu"
            color="neutral"
            variant="ghost"
            class="size-11 shrink-0 justify-center"
            aria-label="Projects and tasks"
          />
          <template #body>
            <SideBar
              ref="mobileSideBar"
              class="mobile-sidebar flex-1"
              @navigate="closePanels"
              @workspace="showWorkspace"
              @add-project="openAddProject"
              @setup="openSettings('general')"
              @shortcuts="openSettings('shortcuts')"
      @remote="remoteConnect = true"
      @analytics="analytics = true"
            />
          </template>
        </USlideover>
        <div class="min-w-0 flex-1">
          <p class="text-[10px] text-dimmed">{{ activeProject ? 'Project' : 'Workspace' }}</p>
          <p class="truncate font-semibold text-highlighted">{{ activeProject?.name || 'agenttik' }}</p>
        </div>
        <UButton
          v-if="activeProject"
          icon="i-lucide-plus"
          label="New task"
          class="min-h-11 shrink-0"
          @click="startCurrentTask()"
        />
        <UButton v-else icon="i-lucide-folder-plus" label="Add project" class="min-h-11 shrink-0" @click="openAddProject" />
        <USlideover v-if="activeProject && hasInspector()" v-model:open="workspaceOpen" title="Workspace" :ui="drawerUI" :content="{ style: { height: viewportHeight } }">
          <UButton
            icon="i-lucide-panels-top-left"
            color="neutral"
            variant="ghost"
            class="size-11 shrink-0 justify-center"
            aria-label="Workspace"
          />
          <template #body>
            <InspectorPanel class="mobile-inspector flex-1" @show-in-tree="showFileInTree" />
          </template>
        </USlideover>
      </header>
      <SideBar
        v-if="!mobile"
        v-show="!expanded"
        ref="sideBar"
        @add-project="openAddProject"
        @setup="openSettings('general')"
        @shortcuts="openSettings('shortcuts')"
      @remote="remoteConnect = true"
      @analytics="analytics = true"
      />
      <Splitter v-if="!mobile" v-show="!expanded" side="left" />
      <MainPanel ref="mainPanel" @start-tour="startTour" />
      <template v-if="!mobile && hasInspector()">
        <Splitter v-show="!expanded" side="right" />
        <InspectorPanel v-show="!expanded" @show-in-tree="showFileInTree" />
      </template>
    </div>

    <div
      v-if="bootSpinner"
      class="fixed inset-0 z-50 flex items-center justify-center bg-default"
      aria-label="Loading"
    >
      <UIcon name="i-lucide-loader-circle" class="size-6 animate-spin text-muted" />
    </div>

    <UnsavedModal v-if="S.closing" />
    <ChoiceMismatchModal v-if="S.mismatch" />
    <NewWorktreeModal v-if="S.newWorktree" />
    <AddProjectModal v-if="addProjectLoaded" v-model:open="addProject" :tour-active="tour.open" />
    <SettingsModal v-if="settings" v-model:open="settings" v-model:section="settingsSection" :tour-active="tour.open" @start-tour="startTour" />
    <QuickStartTour v-if="tour.open" v-model:step="tour.step" :setup-open="settings || addProject" :mobile="mobile" @close="tour.open = false" />
    <GoToFileModal v-if="goToFile" v-model:open="goToFile" />
    <RemoteConnectModal v-if="remoteConnect" v-model:open="remoteConnect" />
    <RemoteProfileDialog v-if="profiles.connecting?.state && profiles.connecting.state.status !== 'ok'" />
    <AnalyticsPage v-if="analytics" v-model:open="analytics" />
    <CommandPaletteModal
      v-if="commandPalette"
      v-model:open="commandPalette"
      @projects="showSidebar('projects')"
      @tree="showSidebar('tree')"
      @add-project="openAddProject"
      @settings="openSettings('general')"
      @shortcuts="openSettings('shortcuts')"
      @remote="remoteConnect = true"
      @analytics="analytics = true"
    />
  </UApp>
</template>
