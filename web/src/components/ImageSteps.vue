<script setup>
/* The arrows over a previewed image, to the previous and next one in its
   folder. They show while the pointer is over the preview, and always on a
   touch screen, which has no pointer to bring them out. Pointing at an arrow
   shows the image it leads to; that thumbnail is only read then. */
import { computed, onMounted, onUnmounted, ref, watch } from "vue";

import { api } from "../api";
import { imageSteps, isImage, rawURL, S, stepImage } from "../store";

const sides = computed(() => [
  { by: -1, path: imageSteps.value?.prev, label: "Previous image", icon: "i-lucide-chevron-left", at: "left-4" },
  { by: 1, path: imageSteps.value?.next, label: "Next image", icon: "i-lucide-chevron-right", at: "right-4" },
].filter((side) => side.path));

const pointed = ref(0);
const peek = ref("");
const peekPath = computed(() => sides.value.find((side) => side.by === pointed.value)?.path || "");
watch(peekPath, async (path, _, onCleanup) => {
  let stale = false;
  onCleanup(() => { stale = true; });
  peek.value = "";
  if (!path) return;
  if (isImage(path)) {
    peek.value = rawURL({ ...S.tab, path });
    return;
  }
  // The raw endpoint does not serve an SVG; its text is drawn instead.
  try {
    const file = await api("GET", `/api/projects/${S.tab.projectID}/file?path=${encodeURIComponent(path)}`);
    if (!stale) peek.value = "data:image/svg+xml;charset=utf-8," + encodeURIComponent(file.content);
  } catch {
    // The name alone still says where the arrow leads.
  }
});

function point(event, by) {
  if (event.pointerType !== "touch") pointed.value = by;
}

/* The arrow keys work wherever focus is, except where they already mean
   something: a field, or whatever has handled them by now. */
function onKey(e) {
  const by = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
  if (!by || !imageSteps.value || e.defaultPrevented || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
  const t = e.target;
  if (t instanceof HTMLElement && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
  if (document.querySelector("[data-dismissable-layer]")) return;
  e.preventDefault();
  stepImage(by);
}
onMounted(() => window.addEventListener("keydown", onKey));
onUnmounted(() => window.removeEventListener("keydown", onKey));
</script>

<template>
  <div
    v-for="side in sides"
    :key="side.by"
    class="absolute top-1/2 -translate-y-1/2 opacity-0 transition-opacity group-hover/steps:opacity-100 focus-within:opacity-100 [@media(hover:none)]:opacity-100"
    :class="side.at"
  >
    <button
      type="button"
      class="grid size-10 place-items-center rounded-full border border-default bg-elevated/90 text-highlighted shadow-lg hover:border-primary hover:bg-primary hover:text-inverted"
      :aria-label="side.label"
      @click="stepImage(side.by)"
      @pointerenter="point($event, side.by)"
      @pointerleave="pointed = 0"
    >
      <UIcon :name="side.icon" class="block size-5" />
    </button>
    <div
      v-if="pointed === side.by"
      class="pointer-events-none absolute top-full mt-2 w-36 rounded-[var(--ui-radius)] border border-default bg-elevated/95 p-1.5 text-xs shadow-lg"
      :class="side.by < 0 ? 'left-0' : 'right-0'"
    >
      <div class="flex h-20 items-center justify-center">
        <img v-if="peek" :src="peek" alt="" class="max-h-full max-w-full object-contain" @error="peek = ''" />
      </div>
      <span class="mt-1 block truncate">{{ side.path.split("/").pop() }}</span>
    </div>
  </div>
</template>
