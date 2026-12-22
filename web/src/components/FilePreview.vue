<script setup>
/* What a file renders as, edits included: the preview reads the tab's current
   text, so it follows the editor rather than the disk.

   Markdown goes through the transcript's own renderer, which emits a fixed
   list of tags and escapes everything else. HTML cannot be rendered that way
   — it *is* markup — so it goes in a sandboxed iframe that runs its scripts
   but has no same-origin access and no top-level navigation: charts and
   toggles work, the app's API and storage stay out of reach. A base URL
   serves local images, stylesheets, scripts and data files through the
   preview endpoint, behind a token for this one root.

   An SVG is markup too, and an <img> draws the same boundary for less work:
   a document there cannot run a script or fetch anything. Its source is the
   tab's own text, so an SVG being edited redraws on the keystroke — which is
   why the file keeps its editor and this is a second view of it rather than a
   replacement.

   Raster images and fonts have no text to follow: their bytes come from the
   raw endpoint, as do the rows of a table too large for the file endpoint. FontPreview registers a face only while it is displayed.
   Videos and sounds stream from their own endpoint, in ranges, through
   VideoPreview.

   Any other text is shown as it reads in the editor, coloured, but as a page
   rather than a field: nothing to type into, and selecting it is copying. */
import { computed, defineAsyncComponent, ref, watch } from "vue";
import { profileID, remoteID } from "../api";
import { htmlPreviewDocument, htmlPreviewURL } from "../html-preview";
import { highlight, langOf } from "../highlight";
import { largeFile } from "../file-editor";

import MarkdownContent from "./MarkdownContent.vue";
import { fail, htmlPreviewToken, imageSteps, isAudio, isFont, isImage, isPDF, isVideo, rawURL, S } from "../store";
import FontPreview from "./FontPreview.vue";
import ImageFrame from "./ImageFrame.vue";
import ImageSteps from "./ImageSteps.vue";
import VideoPreview from "./VideoPreview.vue";
import CsvPreview from "./CsvPreview.vue";
import HtmlFrame from "./HtmlFrame.vue";

const PdfPreview = defineAsyncComponent(() => import("./PdfPreview.vue"));

const props = defineProps({ tab: { type: Object, required: true } });
const emit = defineEmits(["dimensions"]);

const text = computed(() => props.tab.edited ?? props.tab.content ?? "");
const isHTML = computed(() => /\.html?$/i.test(props.tab.path));
const isSVG = computed(() => /\.svg$/i.test(props.tab.path));
const image = computed(() => isImage(props.tab.path));
const token = ref("");
let asked = 0;
watch(() => isHTML.value && [props.tab.projectID, props.tab.path], async (scope) => {
  const ask = ++asked;
  token.value = "";
  if (!scope) return;
  try {
    const value = await htmlPreviewToken(...scope);
    if (ask === asked) token.value = value;
  } catch (e) {
    fail(e);
  }
}, { immediate: true });
const annotating = ref(false);
const html = computed(() => isHTML.value && token.value ? htmlPreviewDocument(text.value,
  new URL(htmlPreviewURL(props.tab, { remote: remoteID, profile: profileID, token: token.value }), window.location.href).href) : "");

/* A data URL keeps the markup exact without a base64 round trip, and costs
   one encode per keystroke on a file small enough to be drawn as a picture. */
const markdown = computed(() => /\.(md|markdown)$/i.test(props.tab.path));
// A file too large to colour in the editor is not coloured here either.
const code = computed(() => markdown.value ? "" : highlight(text.value, largeFile(text.value) ? "" : langOf(props.tab.path)));

const svg = computed(() => "data:image/svg+xml;charset=utf-8," + encodeURIComponent(text.value));
const fileURL = computed(() => {
  const { tab } = props;
  const rev = tab.commit && /^deleted file mode /m.test(tab.diff || "") ? tab.commit + "^" : tab.commit;
  return rawURL(tab, rev);
});
// A table cut off at the file endpoint's 2 MiB reads more from the raw one.
// Such a tab is read-only, so there are no edits for the table to follow.
const tableURL = computed(() => props.tab.partial ? fileURL.value : "");
</script>

<template>
  <div v-if="isHTML" class="relative h-full w-full">
    <HtmlFrame v-model:annotating="annotating" :html="html" :title="tab.path" :path="tab.path" />
    <!-- Comments go to the task this file was opened from. -->
    <UButton
      v-if="S.owner?.kind === 'session'"
      class="absolute top-2 right-3 shadow"
      size="xs"
      :color="annotating ? 'primary' : 'neutral'"
      :variant="annotating ? 'solid' : 'outline'"
      icon="i-lucide-message-square-plus"
      :label="annotating ? 'Click an element' : 'Comment'"
      :aria-pressed="annotating"
      title="Click an element of the page to comment on it in the task's prompt"
      @click="annotating = !annotating"
    />
  </div>

  <div v-else-if="isSVG || image" class="group/steps relative flex h-full min-h-0 px-5 py-4">
    <ImageFrame
      :src="isSVG ? svg : rawURL(tab)"
      :fit="isSVG"
      zoomable
      :missing="isSVG ? 'This is not an SVG a browser can draw.' : undefined"
      @dimensions="emit('dimensions', $event)"
    >
      <span v-if="imageSteps" title="Images in this folder">{{ imageSteps.position }} / {{ imageSteps.count }}</span>
    </ImageFrame>
    <ImageSteps />
  </div>

  <FontPreview v-else-if="isFont(tab.path)" :src="rawURL(tab)" />

  <VideoPreview v-else-if="isVideo(tab.path) || isAudio(tab.path)" :tab="tab" @dimensions="emit('dimensions', $event)" />

  <PdfPreview v-else-if="isPDF(tab.path)" :src="fileURL" :key="fileURL" />

  <CsvPreview v-else-if="/\.(csv|tsv)$/i.test(tab.path)" :key="tab.id" :text="text" :src="tableURL" />

  <MarkdownContent v-else-if="markdown" class="markdown w-full px-8 py-5" :text="text" :base-path="tab.path" />

  <pre v-else class="m-0 px-5 py-4 font-mono text-xs leading-[1.55] whitespace-pre-wrap break-words text-highlighted [tab-size:2]"><code v-html="code"></code></pre>
</template>
