<script setup>
import { computed, defineAsyncComponent, nextTick, ref, watch } from "vue";

import { S, createSchedule, contextWindow, enqueue, enterDoes, fail, hit, limitsKey, modeChoices, openScreen, openTerminal, projectByID, refreshSubscriptionLimits, screenOffered, send, setModel, setTaskMode, setTaskPermission, providerOf, stopTurn } from "../store";
import { ago, tokens } from "../api";
import { stopsTurn } from "../background-tasks";
import Chord from "./Chord.vue";
import ContextPane from "./ContextPane.vue";
import ModelSelection from "./ModelSelection.vue";
import MicrophoneButton from "./MicrophoneButton.vue";
import { dictation, dictationLabel } from "../dictation";
import { useTextHistory } from "../text-history";
import { isMobile } from "../ui";
import { clipboardImages, promptImages, promptText, readClipboardImages, uploadImage, withImages } from "../prompt-images";

/* Everything below is reached by a click or a chord, never by the first
   paint, so its code is fetched from its own chunk the moment it is first
   needed instead of being parsed on the way in. The chunks are built into
   the binary beside the main one, so this is still a read off the local
   server and never a network call. */
const ScheduleModal = defineAsyncComponent(() => import("./ScheduleModal.vue"));

/* The unsent prompt belongs to the conversation, not to this bar: one bar
   serves every session, so text kept here would follow you between tabs. */
const emit = defineEmits(["navigate-message"]);

const text = computed({
  get: () => promptText(S.owner?.draft),
  set: (v) => {
    if (S.owner) S.owner.draft = withImages(v, promptImages(S.owner.draft));
  },
});
const history = useTextHistory(text, (value) => (text.value = value));
const prompt = ref(null);
const queueOpen = ref(false);
const scheduling = ref(false);
/* Stop answers after a round trip, which over a remote link is long enough
   to look ignored and be pressed again. */
const stopping = ref(false);
async function stop() {
  if (stopping.value) return;
  stopping.value = true;
  try {
    await stopTurn();
  } finally {
    stopping.value = false;
  }
}
const images = computed(() => promptImages(S.owner?.draft));
const empty = computed(() => !text.value.trim());
const uploading = computed(() => !!S.owner?.imageUploads);

async function onPaste(e) {
  let files = clipboardImages(e.clipboardData);
  const owner = S.owner;
  if (!owner) return;
  const readClipboard = !files.length && !e.clipboardData?.types?.length && navigator.clipboard?.read;
  if (!files.length && !readClipboard) return;
  e.preventDefault();
  const pastedText = e.clipboardData.getData("text/plain");
  if (pastedText) {
    const box = e.target;
    text.value = text.value.slice(0, box.selectionStart) + pastedText + text.value.slice(box.selectionEnd);
  }
  owner.imageUploads = (owner.imageUploads || 0) + 1;
  try {
    if (readClipboard) files = await readClipboardImages(navigator.clipboard);
    for (const file of files) {
      const image = await uploadImage(file);
      owner.draft = withImages(promptText(owner.draft), [...promptImages(owner.draft), image]);
    }
  } catch (error) {
    fail(error);
  } finally {
    owner.imageUploads -= 1;
  }
}

function removeImage(index) {
  S.owner.draft = withImages(text.value, images.value.filter((_, i) => i !== index));
}

/* On a phone the bar folds to one line over a conversation, so the replies
   keep the screen. A new task opens it whole; typing, a draft or the expand
   button open it too. The class only has an effect below the mobile
   breakpoint. See specs/055-mobile-layout.md. */
const fresh = computed(() => !S.detail?.messages?.length);
const compact = ref(false);
watch(() => S.detail?.session?.id, () => (compact.value = !fresh.value && empty.value), { immediate: true });
watch(empty, (isEmpty) => { if (!isEmpty) compact.value = false; });

function minimize() {
  compact.value = true;
  prompt.value?.textareaRef?.blur();
}

function expand() {
  compact.value = false;
  prompt.value?.textareaRef?.focus();
}

/* New sessions can be made while another prompt bar is still mounted, so an
   explicit focus request is more reliable than the component's autofocus.
   A phone only takes it for a new, empty task: anywhere else the keyboard
   would cover the conversation being opened. */
watch(
  () => S.promptFocus,
  async () => {
    await nextTick();
    if (isMobile() && !(fresh.value && empty.value)) return;
    prompt.value?.textareaRef?.focus();
  },
);

function chooseModel(choice) {
  setModel(choice.provider, choice.model, choice.effort, choice.accountID);
}

/* The mode the task opens with, offered until its first prompt is accepted:
   it goes in with that prompt and cannot change after. Once it has, the select
   stays to say which mode the task is in, disabled, named by the title the
   task copied rather than by a link that may point elsewhere now. A task that
   started with no mode has nothing to name, so it loses the select. Neither
   shows while the library holds no mode but the project's own: that one is
   the default, and there is nothing else to pick or to tell apart from it.
   See specs/101-modes.md. */
const unstarted = computed(() => {
  const d = S.detail;
  return !!d && !d.messages?.length && !d.turns?.length && !d.queued?.length && !d.session.project_prompt;
});
const startedMode = computed(() => (unstarted.value ? "" : S.detail?.session.mode_title || ""));
const otherModes = computed(() => {
  const project = projectByID(S.detail?.session.project_id);
  return S.modes.some((m) => m.id !== project?.mode_id);
});
const taskModes = computed(() =>
  startedMode.value ? [{ label: startedMode.value, value: 0 }] : modeChoices(S.detail?.session.project_id),
);

const savingPermission = ref(false);
const toolPermissions = [
  { label: "Read only", value: "plan" },
  { label: "Edit project files", value: "workspace" },
  { label: "Full access", value: "full" },
];
async function choosePermission(permission) {
  savingPermission.value = true;
  try { await setTaskPermission(permission); } catch (error) { fail(error); }
  finally { savingPermission.value = false; }
}

const contextUsed = computed(() => S.detail?.stats.context_tokens || 0);
const contextTotal = computed(() => contextWindow(S.detail?.session, S.detail?.stats));
const contextPct = computed(() => contextTotal.value ? Math.min(100, Math.round((contextUsed.value / contextTotal.value) * 100)) : 0);
/* Some API catalogues name no window, so there is a count but no percentage. */
const contextLabel = computed(() => !contextUsed.value ? "Main context not reported"
  : contextTotal.value ? `Main context ${contextPct.value}%`
  : `Main context ${tokens(contextUsed.value)} tokens, window unknown`);
const contextTone = computed(() => contextPct.value >= 90 ? "var(--color-red-500)" : contextPct.value >= 70 ? "var(--color-amber-500)" : "var(--ui-primary)");

/* One pair of thresholds for every allowance reading, the ring's own: amber
   from 70%, red from 90%. The bar carries it and so does the figure, so a
   bucket near its ceiling reads as one thing rather than a number to compare
   against a colour. */
const barTone = (percent) => (percent >= 90 ? "bg-error" : percent >= 70 ? "bg-warning" : "bg-primary");
const textTone = (percent) => (percent >= 90 ? "text-error" : percent >= 70 ? "text-warning" : "text-highlighted");

/* One bar per window the provider reports, across every bucket it sends:
   Codex packs its two windows into one bucket, Claude Code sends one bucket
   per window, and a plan can meter more than two. */
const subscriptionLimits = computed(
  () =>
    S.subscriptionLimits[
      limitsKey(S.detail?.session?.provider, S.detail?.session?.account_id)
    ] || [],
);
const subscriptionWindows = computed(() =>
  subscriptionLimits.value.flatMap((limit) =>
    [limit.primary, limit.secondary]
      .filter(Boolean)
      .map((window, index) => ({ ...window, label: allowanceLabel(window, index) })),
  ),
);
const planType = computed(() => subscriptionLimits.value.find((limit) => limit.plan_type)?.plan_type || "");
const reachedType = computed(() => subscriptionLimits.value.find((limit) => limit.reached_type)?.reached_type || "");

/* A provider that names its own buckets wins; one that only sizes them gets
   the duration turned into a name. */
function allowanceLabel(window, index) {
  if (window.label) return window.label;
  const minutes = window.window_duration_mins;
  if (minutes >= 6 * 24 * 60) return "Weekly";
  if (minutes >= 60 && minutes % 60 === 0) return `${minutes / 60}-hour`;
  return index === 0 ? "Hourly" : "Allowance";
}

/* A reset is hours or days away, so the year is noise that pushed the line
   onto a third row; it is only drawn when the reset really is in another
   one. */
function resetAt(seconds) {
  const at = new Date(seconds * 1000);
  return new Intl.DateTimeFormat(undefined, {
    month: "short",
    day: "numeric",
    year: at.getFullYear() === new Date().getFullYear() ? undefined : "numeric",
    hour: "numeric",
    minute: "2-digit",
  }).format(at);
}

/* The reset date says when; this says how long, which is the number a 5-hour
   bucket is actually watched for. Days drop to the hour the same way resetAt
   drops the year: precision nobody reads a week out. Already-passed reads as
   nothing rather than a negative duration. */
function remaining(seconds) {
  const ms = seconds * 1000 - Date.now();
  if (ms <= 0) return "";
  const minutes = Math.round(ms / 60000);
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor((minutes % 1440) / 60);
  if (days) return `${days}d ${hours}h remaining`;
  if (hours) return `${hours}h ${minutes % 60}min remaining`;
  return `${minutes}min remaining`;
}

/* An asked reading is current and carries no stamp. A remembered one — the
   bucket Claude Code named mid-turn — can be older than the panel it is shown
   in, so saying when it was taken is the honest alternative to presenting a
   stale figure as current. */
const reportedAgo = computed(() => {
  const stamps = subscriptionLimits.value.map((limit) => limit.reported_at).filter(Boolean);
  return stamps.length ? ago(Math.max(...stamps)) : "";
});

/* The bars answer for the model in the box, so the reading is taken again
   when the conversation changes, when the provider does, and when the model
   does — a provider can meter a single model on a window of its own
   (Claude Code's per-model weekly), so a different model is a different
   allowance, not just a different label. A provider that answers nothing
   keeps no bars. */
watch(
  [
    () => S.detail?.session?.id,
    () => S.detail?.session?.provider,
    () => S.detail?.session?.account_id,
    () => S.detail?.session?.model,
  ],
  ([, provider, account]) => {
    if (provider) refreshSubscriptionLimits(provider, account).catch(() => {});
  },
  { immediate: true },
);

/* send clears the draft itself, and only when it really sends. */
function submit() {
  if (empty.value || uploading.value) return;
  send(S.owner?.draft || "");
  if (isMobile()) minimize();
}

function onPromptInput(e) {
  history.input(e);
}

function enqueuePrompt() {
  if (empty.value || uploading.value) return;
  enqueue(S.owner?.draft || "");
  if (isMobile()) minimize();
}

/* Send and enqueue are bindings, so the box answers whatever Settings says.
   Anything Enter is not bound to falls through to the textarea, which makes
   the newline — including plain Enter, if send has been moved off it. */
function onPromptKey(e) {
  if (hit(e, "prompt.enqueue")) {
    e.preventDefault();
    enqueuePrompt();
    return;
  }
  if (hit(e, "prompt.send")) {
    e.preventDefault();
    submit();
    return;
  }
  history.keydown(e);
}

/* The fourth hint is only true while something is waiting, so it arrives with
   the queue rather than standing there naming a chord that does nothing. */
const queuedCount = computed(
  () => (S.detail?.queued?.length || 0) + (S.detail?.pendingQueued?.length || 0),
);

const hints = computed(() => [
  { chord: S.keys["prompt.send"][0], what: stopsTurn(S.detail) ? "to force send" : "to send" },
  { chord: S.keys["prompt.enqueue"][0], what: "to enqueue" },
  { chord: S.keys["prompt.newline"][0], what: "for a newline" },
  ...(queuedCount.value
    ? [{ chord: S.keys["prompt.editLast"][0], what: "to edit the last queued" }]
    : []),
]);

/* The button does what Enter does, so its label, icon and disabled state
   track the keybinding. The menu beside it is the Send menu (specs/012,
   specs/028, specs/062): Send, Enqueue, Schedule and Pinned task, in that order, so it never
   reshuffles when Settings moves Enter between Send and Enqueue. */
const actions = computed(() => ({
  /* A running turn is stopped to make room for the prompt, unless it has
     started background tasks and takes prompts meanwhile (specs/083). */
  send: { label: stopsTurn(S.detail) ? "Force send" : "Send", icon: "i-lucide-send", run: submit, disabled: empty.value || uploading.value },
  enqueue: { label: "Enqueue", icon: "i-lucide-clock", run: enqueuePrompt, disabled: empty.value || uploading.value },
  /* Schedule keeps the prompt rather than sending it: the dialog asks how
     often and how many times, and every run after that is a session of its
     own. See specs/028-scheduled-jobs.md. */
  schedule: { label: "Schedule…", icon: "i-lucide-repeat", run: () => (scheduling.value = true), disabled: empty.value || uploading.value },
  pin: { label: "Pinned task", icon: "i-lucide-pin", run: () => createSchedule({ every: "pinned", remaining: 0 }), disabled: empty.value || uploading.value },
}));
const primary = computed(() => actions.value[enterDoes() === "enqueue" ? "enqueue" : "send"]);
const menu = computed(() => [actions.value.send, actions.value.enqueue, actions.value.schedule, actions.value.pin]);

/* The menu closes itself: whichever action was chosen has just been used. */
function runMenuAction(action) {
  queueOpen.value = false;
  if (!action.disabled) action.run();
}
</script>

<template>
  <form class="prompt-bar shrink-0 p-3" :class="{ 'prompt-compact': compact }" @submit.prevent="primary.run()">
    <div class="relative mx-auto max-w-[860px] pr-8">
      <div
        class="rounded-[var(--ui-radius-lg,10px)] bg-default p-2 shadow-xs inset-ring inset-ring-accented focus-within:inset-ring-2 focus-within:inset-ring-primary"
      >
        <div class="flex items-start">
          <UTextarea
            ref="prompt"
            v-model="text"
            :rows="3"
            variant="none"
            placeholder="Ask the agent…"
            class="min-w-0 flex-1"
            :ui="{ base: 'resize-y' }"
            @focus="compact = false"
            @input="onPromptInput"
            @keydown="onPromptKey"
            @paste="onPaste"
          />
          <UButton
            v-if="compact && S.detail.running"
            color="neutral"
            variant="outline"
            label="Stop"
            class="prompt-toggle md:hidden"
            :loading="stopping"
            @click="stop"
          />
          <UButton
            v-if="compact || !fresh"
            type="button"
            :icon="compact ? 'i-lucide-chevron-up' : 'i-lucide-chevron-down'"
            color="neutral"
            variant="ghost"
            class="prompt-toggle md:hidden"
            :aria-label="compact ? 'Expand prompt' : 'Minimize prompt'"
            :title="compact ? 'Expand prompt' : 'Minimize prompt'"
            @click="compact ? expand() : minimize()"
          />
        </div>
        <div v-if="images.length || uploading" class="prompt-extra flex flex-wrap gap-2 p-2" aria-label="Attached images">
          <div v-for="(image, i) in images" :key="i" class="relative">
            <a :href="image.url" target="_blank" rel="noopener"><img :src="image.url" :alt="`Attached image ${i + 1}`" class="h-20 w-24 rounded object-contain" /></a>
            <UButton type="button" size="xs" color="neutral" icon="i-lucide-x" :aria-label="`Remove image ${i + 1}`" class="absolute top-0 right-0" @click="removeImage(i)" />
          </div>
          <span v-if="uploading" role="status" class="text-sm text-muted">Saving images…</span>
        </div>
        <div v-if="providerOf(S.detail.session.provider)?.kind === 'api'" class="prompt-extra mb-2 flex flex-wrap items-center gap-2 px-2 text-xs text-muted">
          <span>Tool access</span>
          <USelect :model-value="S.detail.session.permission" :items="toolPermissions" size="xs" aria-label="Tool access"
            :disabled="S.detail.running || savingPermission" @update:model-value="choosePermission" />
          <span class="text-dimmed">{{ S.detail.session.permission === 'full' ? 'Commands run on the Agenttik host.' : 'Full access enables shell and Python.' }}</span>
        </div>
        <div class="prompt-controls flex items-center gap-1.5">
          <MicrophoneButton />
          <div class="prompt-model-controls contents">
            <ModelSelection
              :provider="S.detail.session.provider"
              :account-id="S.detail.session.account_id || 0"
              :model="S.detail.session.model"
              :effort="S.detail.session.effort || ''"
              show-favourite
              class="prompt-model"
              @change="chooseModel"
            />
            <USelect
              v-if="otherModes && (startedMode || unstarted)"
              :model-value="startedMode ? 0 : S.detail.session.mode_id || 0"
              :items="taskModes"
              :disabled="!!startedMode"
              size="xs"
              variant="ghost"
              icon="i-lucide-bookmark"
              class="prompt-mode max-w-40"
              aria-label="Task mode"
              :title="startedMode ? `This task runs in the ${startedMode} mode` : 'Mode this task opens with'"
              @update:model-value="setTaskMode"
            />
          </div>
          <span v-if="dictation.phase !== 'idle'" role="status" class="min-w-0 truncate text-xs text-muted">{{ dictationLabel }}</span>
          <span class="flex-1 max-md:hidden" />
          <div class="prompt-action-controls contents">
            <UPopover :content="{ side: 'top', sideOffset: 8 }">
              <button
                type="button"
                class="usage-summary"
                :aria-label="contextLabel + ' and subscription usage'"
                :title="contextLabel"
              >
                <span
                  class="context-ring"
                  :style="{ '--context-pct': contextPct + '%', '--context-tone': contextTone }"
                >
                  <span class="context-ring-value">{{ contextUsed && contextTotal ? contextPct + '%' : '—' }}</span>
                </span>
                <span v-if="subscriptionWindows.length" class="subscription-limits">
                  <span v-for="(window, i) in subscriptionWindows" :key="window.label + i" class="subscription-limit-track">
                    <span
                      class="subscription-limit-fill"
                      :class="barTone(window.used_percent)"
                      :style="{ width: Math.min(100, window.used_percent) + '%' }"
                    />
                  </span>
                </span>
              </button>
              <template #content>
                <div class="usage-details flex divide-x divide-default">
                  <ContextPane />
                  <!-- One window per row: its name and figure on a line, its bar
                       under them, its reset under that. A name is a plan's to
                       choose and can be long, so it truncates with the whole of
                       it on the hover; putting the reset on its own line is what
                       keeps the three from fighting over one. -->
                  <div v-if="subscriptionWindows.length" class="w-64 p-3">
                    <p class="m-0 text-xs font-medium text-muted">
                      {{ planType ? planType + ' subscription' : 'Subscription allowance' }}
                    </p>
                    <!-- Which account these bars are the allowance of, drawn only
                         when the provider has more than one to confuse it with. -->
                    <p v-if="accountAlias" class="m-0 text-[11px] text-dimmed">{{ accountAlias }}</p>
                    <ul class="mt-2 mb-0 list-none space-y-2.5 p-0">
                      <li v-for="(window, i) in subscriptionWindows" :key="window.label + i">
                        <div class="flex items-baseline justify-between gap-2 text-xs">
                          <span class="truncate text-muted" :title="window.label">{{ window.label }}</span>
                          <span class="shrink-0 font-medium tabular-nums" :class="textTone(window.used_percent)">
                            {{ Math.round(window.used_percent) }}%
                          </span>
                        </div>
                        <span class="mt-1 block h-1.5 overflow-hidden rounded-full bg-accented">
                          <span
                            class="block h-full rounded-full"
                            :class="barTone(window.used_percent)"
                            :style="{ width: Math.min(100, window.used_percent) + '%' }"
                          />
                        </span>
                        <p class="mt-1 mb-0 text-[11px] text-dimmed tabular-nums">
                          {{ window.resets_at
                            ? 'resets ' + resetAt(window.resets_at) + (remaining(window.resets_at) ? ' · ' + remaining(window.resets_at) : '')
                            : 'reset time not reported' }}
                        </p>
                      </li>
                    </ul>
                    <dl v-if="reachedType || reportedAgo" class="mt-3 mb-0 border-t border-default pt-1">
                      <div v-if="reachedType" class="flex justify-between gap-2.5 py-0.5 text-xs">
                        <dt class="shrink-0 text-muted">Status</dt>
                        <dd class="m-0 truncate text-highlighted">{{ reachedType }}</dd>
                      </div>
                      <div v-if="reportedAgo" class="flex justify-between gap-2.5 py-0.5 text-xs">
                        <dt class="shrink-0 text-muted">Reported</dt>
                        <dd class="m-0 truncate text-highlighted tabular-nums">{{ reportedAgo }}</dd>
                      </div>
                    </dl>
                  </div>
                </div>
              </template>
            </UPopover>
            <!-- No "running" label here: the header badge above the transcript
                 already carries the state, with its own dot. -->
            <UButton
              v-if="S.detail.running"
              color="neutral"
              variant="outline"
              size="sm"
              label="Stop"
              :loading="stopping"
              @click="stop"
            />
            <UFieldGroup size="sm">
              <UButton type="submit" :disabled="primary.disabled" :label="primary.label" :trailing-icon="primary.icon" />
              <UPopover v-model:open="queueOpen" :ui="{ content: 'z-[110]' }">
                <UButton type="button" :disabled="empty || uploading" icon="i-lucide-chevron-down" aria-label="More prompt actions" />
                <template #content>
                  <div class="p-1">
                    <UButton
                      v-for="action in menu"
                      :key="action.label"
                      type="button"
                      color="neutral"
                      variant="ghost"
                      block
                      class="justify-start"
                      :disabled="action.disabled"
                      :label="action.label"
                      :trailing-icon="action.icon"
                      @click="runMenuAction(action)"
                    />
                  </div>
                </template>
              </UPopover>
            </UFieldGroup>
          </div>
        </div>
      </div>
      <div class="absolute right-0 top-1/2 flex -translate-y-1/2 flex-col" aria-label="Message navigation">
        <UButton type="button" icon="i-lucide-arrow-up" color="neutral" variant="ghost" size="xs"
          aria-label="Previous human message" title="Previous human message"
          :disabled="!S.detail?.messages?.some(message => message.role === 'user')"
          @click="emit('navigate-message', -1)" />
        <UButton type="button" icon="i-lucide-arrow-down" color="neutral" variant="ghost" size="xs"
          aria-label="Next human message or latest answer" title="Next human message or latest answer"
          :disabled="!S.detail?.messages?.length"
          @click="emit('navigate-message', 1)" />
      </div>
    </div>
    <ScheduleModal v-if="scheduling" v-model:open="scheduling" />
    <!-- The chords the box answers to, and at the other end of their line the
         one thing here that is not about the box: a shell in the project's
         folder. It sits with the hints because that line is already the
         quiet one under the prompt, and a terminal is not a prompt action —
         putting it in the Send menu would say it was. Hidden on a phone, like
         the other controls a pointer is assumed for. See specs/073. -->
    <div class="mx-auto mt-1.5 flex max-w-[860px] items-center gap-2 px-1 max-md:hidden">
      <p class="m-0 flex flex-1 flex-wrap items-center gap-x-1.5 text-xs text-dimmed">
        <template v-for="(hint, i) in hints" :key="hint.what">
          <span v-if="i">·</span>
          <Chord :chord="hint.chord" />
          <span>{{ hint.what }}</span>
        </template>
      </p>
      <!-- The screen of the machine this window is connected to; never drawn
           on that machine itself. See specs/096-screen.md. -->
      <UButton
        v-if="screenOffered()"
        type="button"
        icon="i-lucide-monitor"
        color="neutral"
        variant="ghost"
        size="xs"
        label="Screen"
        class="shrink-0"
        title="View and control this machine's screen"
        aria-label="View and control this machine's screen"
        @click="openScreen()"
      />
      <UButton
        type="button"
        icon="i-lucide-square-terminal"
        color="neutral"
        variant="ghost"
        size="xs"
        label="Terminal"
        class="shrink-0"
        title="Open a terminal in the project folder"
        aria-label="Open a terminal in the project folder"
        @click="openTerminal()"
      />
    </div>
  </form>
</template>
