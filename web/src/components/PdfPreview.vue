<script setup>
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from "vue";
import { getDocument, GlobalWorkerOptions } from "pdfjs-dist/legacy/build/pdf.mjs";
import workerURL from "pdfjs-dist/legacy/build/pdf.worker.min.mjs?url";

GlobalWorkerOptions.workerSrc = workerURL;

const props = defineProps({ src: { type: String, required: true } });
const pane = ref(null);
const canvas = ref(null);
const pdf = shallowRef(null);
const page = ref(1);
const zoom = ref(0);
const width = ref(0);
const ready = ref(false);
const error = ref("");
const fitWidth = computed(() => zoom.value ? 0 : width.value);
const controller = new AbortController();
let loadingTask;
let observer;

onMounted(async () => {
  observer = new ResizeObserver(([entry]) => { width.value = entry.contentRect.width; });
  observer.observe(pane.value);
  try {
    const response = await fetch(props.src, { signal: controller.signal });
    if (!response.ok) {
      const problem = await response.json().catch(() => null);
      throw new Error(problem?.error || `HTTP ${response.status}`);
    }
    const data = await response.arrayBuffer();
    if (controller.signal.aborted) return;
    const resources = import.meta.env.DEV ? "/node_modules/pdfjs-dist/" : "/pdfjs/";
    loadingTask = getDocument({
      data,
      cMapUrl: resources + "cmaps/",
      iccUrl: resources + "iccs/",
      standardFontDataUrl: resources + "standard_fonts/",
      wasmUrl: resources + "wasm/",
      canvasMaxAreaInBytes: 32_000_000,
    });
    const document = await loadingTask.promise;
    if (!controller.signal.aborted) pdf.value = document;
  } catch (e) {
    if (!controller.signal.aborted) error.value = `Cannot open PDF. ${e.message}`;
  }
});

onUnmounted(() => {
  observer?.disconnect();
  controller.abort();
  loadingTask?.destroy().catch(() => {});
});

watch([pdf, page, zoom, fitWidth], async ([document, number, level, paneWidth], _, onCleanup) => {
  if (!document || (!level && !paneWidth)) return;
  let stale = false;
  let render;
  let pdfPage;
  onCleanup(() => {
    stale = true;
    render?.cancel();
  });
  ready.value = false;
  error.value = "";
  try {
    pdfPage = await document.getPage(number);
    if (stale) return;
    const original = pdfPage.getViewport({ scale: 1 });
    const viewport = pdfPage.getViewport({ scale: level ? level / 100 : paneWidth / original.width });
    // Keep a single canvas within WebKit's size and memory limits.
    const density = Math.min(window.devicePixelRatio || 1, 4096 / Math.max(viewport.width, viewport.height),
      Math.sqrt(8_000_000 / (viewport.width * viewport.height)));
    const surface = canvas.value;
    surface.width = Math.max(1, Math.floor(viewport.width * density));
    surface.height = Math.max(1, Math.floor(viewport.height * density));
    surface.style.width = `${viewport.width}px`;
    surface.style.height = `${viewport.height}px`;
    render = pdfPage.render({ canvas: surface, viewport, transform: [density, 0, 0, density, 0, 0] });
    await render.promise;
    if (!stale) ready.value = true;
  } catch (e) {
    if (!stale) error.value = `Cannot render page ${number}. ${e.message}`;
  } finally {
    pdfPage?.cleanup();
  }
});

function movePage(delta) {
  page.value += delta;
  pane.value.scrollTo(0, 0);
}
</script>

<template>
  <div class="flex h-full flex-col" aria-label="PDF viewer" role="region">
    <div v-if="pdf" class="flex shrink-0 flex-wrap items-center justify-center gap-2 border-b border-default px-3 py-1">
      <UButton icon="i-lucide-chevron-left" size="xs" color="neutral" variant="ghost"
        aria-label="Previous PDF page" :disabled="page === 1" @click="movePage(-1)" />
      <span class="text-xs tabular-nums" aria-live="polite">{{ page }} / {{ pdf.numPages }}</span>
      <UButton icon="i-lucide-chevron-right" size="xs" color="neutral" variant="ghost"
        aria-label="Next PDF page" :disabled="page === pdf.numPages" @click="movePage(1)" />
      <select v-model.number="zoom" class="rounded-sm border border-default bg-default px-1 py-0.5 text-xs" aria-label="PDF zoom">
        <option :value="0">Fit width</option>
        <option v-for="level in [50, 75, 100, 125, 150, 200]" :key="level" :value="level">{{ level }}%</option>
      </select>
    </div>
    <div ref="pane" class="min-h-0 flex-1 overflow-auto bg-elevated px-4 py-3 [scrollbar-gutter:stable]">
      <p v-if="error" role="alert" class="px-3 py-2 text-warning">{{ error }}</p>
      <p v-else-if="!ready" role="status" class="px-3 py-2 text-center text-dimmed">Loading PDF…</p>
      <canvas v-show="ready" ref="canvas" class="mx-auto block max-w-none shadow-sm" role="img" :aria-label="`PDF page ${page}`" />
    </div>
  </div>
</template>
