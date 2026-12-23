/* agenttik state. One reactive object, the actions that change it, and the
   SSE connection that keeps it current. Components read S and call these;
   none of them touch the DOM.

   Everything open is a tab in S.tabs: a session (transcript and prompt bar),
   a project (its sessions) or a file. One leading project-or-session context
   tab is reused per project; independent views stay open. S.detail and
   S.project are derived from whichever tab is in front.

   The strip only shows one project at a time — S.strip is S.tabs narrowed to
   S.activeProjectID — so switching project switches the whole centre to that
   project's work. */

import { computed, markRaw, nextTick, reactive, ref, watch } from "vue";
import { projectQueueAction } from "./project-queue.js";
import { DEFAULT_SCHEDULE, scheduleRecurrence } from "./schedules.js";
import { createTaskSounds, TASK_SOUNDS_KEY } from "./task-sounds.js";
import { trackTaskAttention, reconcileTaskCompletions, syncTaskAttention } from "./task-attention.js";
import { choiceOf, endLive as endLiveRow, otherChoice, stopsTurn, takeFollowUp, wakesAgent } from "./background-tasks.js";
import { coversRead, drawLive, missesProse, replaceTranscript } from "./live-prose.js";
import { recordError } from "./diagnostics.js";
import { allProjects, findProject, rootProject, worktreeRows } from "./worktrees.js";
import { writeClipboard } from "./clipboard.js";
import { api, apiURL, storage, clientStorage, diagnosticStorage, instanceKey, isRemoteConnection, setFlatScope } from "./api";
import { isFlatView } from "./profiles.js";
import { debounce } from "./debounce";
import { imageNeighbours } from "./image-steps.js";
import { ACCENTS, DEFAULT_COLORS, NEUTRALS, applyColors } from "./theme";
import { ACTIONS, matches } from "./shortcuts";
import { platformChord, primaryChord } from "./platform";
import { initSmartSearch, setSmartSearch } from "./smart-search.js";
import { compactModelLabel as compact } from "./model-labels.js";
import { openEventStream } from "./eventStream.js";
import { htmlPreviewRoot } from "./html-preview.js";
import { promptImages, promptText, withImages } from "./prompt-images.js";
import { uploadDrop } from "./upload.js";

export { DEFAULT_SCHEDULE, EVERY, WEEKDAYS, intervalMinutes, atMinute, scheduleForm, scheduleLabel } from "./schedules.js";

/* Sidebar widths are the user's, so they are kept across reloads. */
const LAYOUT_KEY = "agenttik.layout";
const LAST_USED_KEY = "agenttik.lastUsedByProject";
const OPEN_TABS_KEY = "agenttik.openTabs";
const FILE_MODE_KEY = "agenttik.fileMode";
const DIFF_CONTEXT_KEY = "agenttik.diffContext";
const DIFF_VIEW_KEY = "agenttik.diffView";
const COLORS_KEY = "agenttik.colors";
const KEYS_KEY = "agenttik.client.keys";
const WINDOW_KEY = "agenttik.window";
const TASK_PAGE_KEY = "agenttik.taskPageSize";
const SCHEDULE_KEY = "agenttik.schedule";
const FOLD_KEY = "agenttik.foldOthers";
const LINE_NUMBERS_KEY = "agenttik.lineNumbers";
const FILL_COLUMN_KEY = "agenttik.fillColumn";
const UNREAD_KEY = "agenttik.unreadTasks";
const COMPLETED_KEY = "agenttik.completedTasks";
const LAYOUT_LIMITS = { left: [180, 520], right: [200, 620] };

/* The letters Alt reaches a project with. The first eight rows of the
   sidebar get one, so dragging a project changes its letter. */
export const PROJECT_KEYS = "ABCDEFGH";

/* Alt+1 … Alt+9 reach the first nine tasks in the selected project's
   sidebar order. */
export const TAB_CHORDS = 9;

/* How many tasks a project page draws at once. 25 is a page worth reading
   without scrolling past what was asked for; the rest are a click away. The
   choice is remembered, like the Sessions window below, because it is a
   preference rather than a question asked again on every project. */
export const TASK_PAGE_SIZES = [10, 25, 50, 100];

/* How far back the Sessions list reaches, and the order the picker offers.
   The first is the default: the usual question is what is running now, not
   what ran last week. The values are the ones /api/sessions takes, and the
   list is also what a remembered choice is checked against. */
export const TASK_WINDOWS = [
  { label: "Last hour", value: "1h" },
  { label: "Last day", value: "1d" },
  { label: "Last 3 days", value: "3d" },
  { label: "Last week", value: "7d" },
  { label: "Last month", value: "1mo" },
  { label: "All", value: "all" },
];

export const S = reactive({
  providers: [],
  stars: [],
  hiddenModelChoices: [],
  projects: [],
  // Archived projects: read when Settings opens, which is the only place
  // they are shown. See specs/041-project-archiving.md.
  archivedProjects: [],
  // Hidden projects: loaded when the sidebar's restore menu opens, or when a
  // project change arrives after that menu has been used. See specs/061.
  hiddenProjects: [],
  hiddenProjectsLoaded: false,
  actionModels: [],
  orchestrator: null, // shared settings, loaded when Settings opens
  // The mode library, by title: standing prompts a project or a task opens
  // its conversations with. See specs/101-modes.md.
  modes: [],
  settingsMode: 0, // the mode Settings → Modes opens on, set by the project page
  // The machine's screen: whether there is one to show this window, and
  // whether sharing is on. See specs/096-screen.md.
  screen: null,
  subscriptionLimits: {}, // "provider:account" -> its latest allowance buckets
  // Whether this desktop window's server is also exposed for a browser to
  // reach, read when Settings opens like the archived projects beside it.
  // available is false on a web launch, which already is the server. See
  // specs/043-exposed-server.md.
  instanceInfo: { name: "", version: "" },
  serverConfig: { available: false, enabled: false, host: "", port: 0, listening: false,
    auth_enabled: false, totp_enabled: true, has_password: false, totp_secret: "", totp_uri: "", tunnel: null },
  /* sessionID -> unsent prompt, for a conversation with no tab of its own.
     A project has one context slot, so opening anything else in it drops the
     session tab the text was typed into; the text is the user's and outlives
     that tab. */
  drafts: {},
  // Open threads by session id, and the thread being started: the passage
  // picked from a message, waiting for its question. See specs/092-threads.md.
  threads: {},
  threadDraft: null,
  // [projectID, repository] -> commit text, independent of the open pane/tab.
  commitDrafts: {},
  unreadTasks: {},
  /* sessionID -> tool calls its running turn waits on the user to allow.
     Server state: read whole when the stream opens, then kept by events, so
     every window shows the same ones. See specs/082-tool-approvals.md. */
  approvals: {},
  sessions: [],
  schedules: [], // repeating prompts, drawn above the sessions in both lists
  tabs: [], // every open view, of every project
  closedTabs: {}, // project id -> most recently closed tabs and archived sessions
  activeTab: "",
  stepped: null, // { id, from, path } of the last step between images, while its tab is in front
  activeProjectID: null, // the project the strip and the sidebar show
  /* The projects whose tasks are folded away in the sidebar. Held here rather
     than in the sidebar because Alt and the project's letter reaches it. */
  collapsedProjects: new Set(),
  collapsedWorktrees: new Set(), // the same for the worktree rows inside one
  // Whether selecting a project folds every other one away. On unless it has
  // been turned off, so a window nobody has answered for shows one project's
  // tasks rather than eight projects' at once. From Settings, and unlike the
  // fold state above it is remembered.
  foldOthers: true,
  // The file editor's gutter, and the width Alt+Q fills a paragraph to.
  // Both from General, remembered in this browser.
  lineNumbers: true,
  fillColumn: 80,
  fileMode: "edit", // default for file links without a line number
  diffContext: "changes",
  diffView: "unified", // "unified" or "split", likewise
  closing: null, // a close waiting on what to do with unsaved edits
  mismatch: null, // a prompt waiting on whether to go into a turn on another model
  promptFocus: 0,
  queuedEdit: 0, // counter the transcript watches, to open its last queued prompt
  taskStatsOpen: false,
  inspector: { panes: ["changed", "logs"], active: "changed" },
  /* The project whose working tree the right panel shows while it is not the
     current one: a worktree being looked at. 0 follows the view in front.
     worktrees is the current repository's folders, empty while it has just
     the one. newWorktree is what the New worktree dialog is open for. See
     specs/104-worktrees.md. */
  look: 0,
  worktrees: [],
  newWorktree: null, // { projectID, sessionID } of the task to move in, if any
  branchPicker: false, // whether the Commits branch list is open
  changed: [],
  repositories: [],
  repository: "",
  log: { branch: "", head: "", commits: [], branches: [] },
  logFilter: "",
  logGraph: false,
  logOpen: "", // the commit whose file list is expanded
  logFiles: {}, // commit hash -> what it touched, fetched the first time it opens
  // Every path in the project, and the subset git ignores. The Tree draws
  // both, the ignored ones grey. treeDirs are the folders holding no file,
  // which a listing of paths cannot imply on its own. treeTruncated says the
  // folder holds more than one listing carries, and this is only part of it.
  tree: [],
  treeIgnored: [],
  treeDirs: [],
  treeTruncated: false,
  treeFilter: "",
  query: "", // sidebar session filter
  window: TASK_WINDOWS[0].value,
  taskPageSize: 25,
  lastUsed: null,
  layout: { left: 272, right: 312 },
  colors: { ...DEFAULT_COLORS }, // the accent and the grey, from Settings
  keys: defaultKeys(), // action id -> the chords bound to it, from Settings

  get tab() {
    return this.tabs.find((t) => t.id === this.activeTab) || null;
  },
  /* strip is what the tab bar draws: the active project's tabs, in the order
     they were dragged into. Everything else stays open and live, it is just
     not on screen. */
  get strip() {
    return this.tabs.filter((t) => projectOfTab(t) === this.activeProjectID);
  },
  /* A file belongs to the view that opened it, so reading one keeps the
     prompt bar and the right-hand panel it came from. */
  get owner() {
    const t = this.tab;
    if (!t) return null;
    return t.kind === "file" ? this.tabs.find((x) => x.id === t.owner) || null : t;
  },
  get detail() {
    return this.owner?.kind === "session" ? this.owner.detail : null;
  },
  get project() {
    return this.owner?.kind === "project" ? this.owner.data : null;
  },
});

/* The toast handle comes from App.vue's setup, because useToast needs the app
   context that only a component has. */
let toast = null;
export function useErrors(handle) {
  toast = handle;
}

export function fail(err) {
  recordError(err, { source: "notification" }, diagnosticStorage);
  console.error(err);
  const description = err?.message || String(err);
  if (toast) toast.add({ title: "Something went wrong", description, color: "error" });
}

/* notice is fail's calm twin: what was asked for cannot happen yet, and
   nothing is broken. It says what comes first instead of reporting an error. */
export function notice(title, description) {
  if (toast) toast.add({ title, description, color: "info" });
}

/* ------------------------------------------------------------- providers */

export async function loadProviders() {
  // Three answers that do not depend on each other, and the providers one can
  // cost a CLI probe, so they are asked for together.
  const [providers, stars, hiddenModelChoices] = await Promise.all([
    api("GET", "/api/providers"),
    api("GET", "/api/stars"),
    api("GET", "/api/model-visibility"),
  ]);
  S.providers = providers;
  S.stars = stars;
  S.hiddenModelChoices = hiddenModelChoices;
}

export function providerOf(name) {
  return S.providers.find((p) => p.name === name);
}

/* ---------------------------------------------------------- subscriptions */

/* A provider can be signed in to more than one subscription — a company
   account and a personal one — and every place that offers a model says
   which subscription it would run on. The server always sends at least one
   account, the machine's own CLI login, so nothing here has to special-case
   a provider that has none. See specs/050-subscription-accounts.md. */

export function accountsOf(name) {
  return providerOf(name)?.accounts || [];
}

export function accountOf(name, id) {
  return accountsOf(name).find((a) => a.id === (id || 0));
}

/* accountLabel is what a subscription is called beside a model. The machine's
   own login on a provider with nothing else configured is not worth naming:
   there is no second one to tell it apart from.

   A task pointing at a subscription that has been removed is always named,
   though, however few are left — that task will refuse to start, and the
   label is where it says why. */
export function accountLabel(name, id) {
  const accounts = accountsOf(name);
  const account = accountOf(name, id);
  if (!account) return id ? "removed subscription" : "";
  return accounts.length < 2 ? "" : account.alias;
}

/* Every model control names the subscription, including System. The shorter
   accountLabel above remains for places where a lone System label is noise. */
export function modelAccountLabel(name, id) {
  const provider = providerOf(name);
  if (provider?.kind === "api") return provider.display_name;
  return accountOf(name, id)?.alias || (id ? "removed subscription" : "System");
}

/* The subscription a new task on this provider starts on. */
export function defaultAccountOf(name) {
  const provider = providerOf(name);
  const accounts = accountsOf(name).filter((a) => !provider?.multi_account || a.signed_in);
  return (accounts.find((a) => a.is_default) || accounts[0] || { id: 0 }).id;
}

export function isModelChoiceEnabled(provider, accountID, model) {
  const p = providerOf(provider);
  return !!p?.available && (!p.multi_account || !!accountOf(provider, accountID)?.signed_in) &&
    p.models.some((m) => m.id === model);
}

/* modelGroupLabel names one subscription of one provider — the heading every
   model row sits under, and the prefix a favourite carries. An API connection
   is its own heading: its alias and its service name are the same word. */
export function modelGroupLabel(name, id) {
  const provider = providerOf(name);
  if (!provider) return modelAccountLabel(name, id);
  if (provider.kind === "api") return provider.display_name;
  return `${accountOf(name, id)?.alias || (id ? "removed subscription" : "System")} · ${provider.display_name}`;
}

/* Model rows and buttons drop a vendor prefix the connection already names —
   see model-labels.js. */
export function compactModelLabel(name, label) {
  return compact(providerOf(name)?.display_name || "", label);
}

/* modelLabelOf is how one model is named beside its group or subscription. */
export function modelLabelOf(name, model) {
  const found = providerOf(name)?.models.find((candidate) => candidate.id === model);
  return compactModelLabel(name, found?.label || model);
}

/* modelPickerGroups is the group list every model control draws — the prompt
   bar's, a queued prompt's, a job's. One group per provider and
   subscription, so which account a model would run on is visible where the
   model is chosen, and searchable with it. A provider with a single
   subscription keeps its plain name, which is every provider until a second
   one is configured.

   A row says only the model: its group already names the subscription and the
   provider, and repeating them is what makes a long API model name overflow.
   The fuzzy field still carries both, so searching a provider finds its models
   without their rows spelling it out.

   Values are `model:<provider>:<account>:<model>`, read back by
   parseModelChoice, so all three controls speak one format. */
export function modelPickerGroups({ includeHidden = false } = {}) {
  return S.providers.filter((p) => p.available && p.models.length).flatMap((p) => {
    const accounts = p.accounts?.length ? p.accounts : [{ id: 0, alias: "" }];
    return accounts.filter((account) => (!p.multi_account || account.signed_in) && (includeHidden || !isModelChoiceHidden(p.name, account.id))).map((account) => ({
      id: `${p.name}:${account.id}`,
      label: modelGroupLabel(p.name, account.id),
      provider: p,
      account,
      items: p.models.filter((m) => includeHidden || !isModelChoiceHidden(p.name, account.id, m.id)).map((m) => ({
        label: compactModelLabel(p.name, m.label),
        search: `${account.alias || "System"} · ${p.display_name} · ${p.name} · ${m.label} · ${m.id}`,
        value: `model:${p.name}:${account.id}:${m.id}`,
        disabled: !p.available,
        model: m,
      })),
    }));
  });
}

/* parseModelChoice reads one picked entry back. The model id keeps whatever
   is left, so an id with a colon in it survives the round trip. */
export function parseModelChoice(value) {
  const parts = String(value).split(":");
  return {
    provider: parts[1],
    accountID: Number(parts[2]) || 0,
    model: parts.slice(3).join(":"),
  };
}

/* effortsFor is the levels one model accepts, falling back to the
   provider-wide list for a model that names none. */
export function effortsFor(provider, model) {
  const p = providerOf(provider);
  return p?.models.find((m) => m.id === model)?.efforts || p?.efforts || [];
}

export function isModelChoiceHidden(provider, accountID, model = "") {
  return S.hiddenModelChoices.some(
    (choice) => choice.provider === provider && choice.account_id === (accountID || 0) && choice.model === model,
  );
}

export function isModelChoiceVisible(provider, accountID, model) {
  return isModelChoiceEnabled(provider, accountID, model) && !isModelChoiceHidden(provider, accountID) && !isModelChoiceHidden(provider, accountID, model);
}

export async function setModelChoiceHidden(provider, accountID, model, hidden) {
  await api("PUT", "/api/model-visibility", {
    provider, account_id: accountID || 0, model: model || "", hidden,
  });
  const same = (choice) => choice.provider === provider &&
    choice.account_id === (accountID || 0) && choice.model === (model || "");
  S.hiddenModelChoices = hidden
    ? [...S.hiddenModelChoices.filter((choice) => !same(choice)), {
        provider, account_id: accountID || 0, model: model || "",
      }]
    : S.hiddenModelChoices.filter((choice) => !same(choice));
}

/* addAccount, renameAccount and removeAccount are Settings' own; each
   re-reads the providers afterwards because the account list lives on them
   and the pickers read it from there. */
export async function addAccount(provider, alias, home) {
  await api("POST", `/api/providers/${encodeURIComponent(provider)}/accounts`, { alias, home });
  await loadProviders();
}

export async function updateAccount(provider, id, patch) {
  await api("PATCH", `/api/providers/${encodeURIComponent(provider)}/accounts/${id}`, patch);
  await loadProviders();
}

export async function removeAccount(provider, id) {
  await api("DELETE", `/api/providers/${encodeURIComponent(provider)}/accounts/${id}`);
  await loadProviders();
}

export async function accountUsage(provider, id) {
  return api("GET", `/api/providers/${encodeURIComponent(provider)}/accounts/${id}/usage`);
}

export async function setDefaultAccount(provider, id) {
  await api("PUT", `/api/providers/${encodeURIComponent(provider)}/account`, { account_id: id });
  await loadProviders();
}

/* signInAccount hands the CLI's own login to a terminal on the machine the
   CLIs are installed on, and returns the command either way — a machine with
   no terminal to open, or a browser reading this from another one, is told
   what to run instead. The account list is re-read afterwards, so a login
   that finished while the dialog was open shows as signed in. */
export async function signInAccount(provider, id) {
  const result = await api(
    "POST",
    `/api/providers/${encodeURIComponent(provider)}/accounts/${id}/login`,
    {},
  );
  await loadProviders();
  return result;
}

/* --------------------------------------------------------- server exposure */

/* Read when Settings opens, like loadArchivedProjects: it does not change
   while the dialog is shut, and nothing else needs it. */
export async function loadServerConfig() {
  S.serverConfig = await api("GET", "/api/server");
}

/* setServerConfig sends the whole setting every time — enabled, host and
   port together — because turning the server on with a fresh address and
   pointing a running one at a new address are the same request. patch is
   applied over the current value, so a caller changing one field does not
   have to know the other two. A rejected change (a bad address, a port
   already taken) leaves S.serverConfig, and so the form, exactly as it was. */
export async function setServerConfig(patch) {
  const body = { enabled: S.serverConfig.enabled, host: S.serverConfig.host, port: S.serverConfig.port, ...patch };
  try {
    S.serverConfig = await api("PUT", "/api/server", body);
  } catch (e) {
    fail(e);
  }
}

/* setServerAuth sets the lock in front of that exposed server: whether it is
   asked for, the password, and the authenticator seed. A blank password or
   seed means "leave that one alone", so changing one does not mean resending
   the other — and the password is never sent back down to be resent with.

   Any change that goes through ends every browser session already open, this
   one included when Settings is being read over the exposed server itself.
   Errors are thrown rather than swallowed: the caller draws them next to the
   field that caused them, since "the password is too short" belongs under the
   password box and not in a corner. */
export async function setServerAuth(patch) {
  S.serverConfig = await api("PUT", "/api/server/auth", {
    enabled: S.serverConfig.auth_enabled,
    password: "",
    totp_secret: "",
    ...patch,
  });
}

/* resetServerTOTP rolls a fresh random seed, for a seed that has been seen by
   the wrong person. Whatever was paired against the old one stops working at
   once, so the pane re-draws its QR straight after. */
export async function resetServerTOTP() {
  S.serverConfig = await api("POST", "/api/server/auth/totp", {});
}

/* setServerTunnel turns the public trycloudflare.com address on or off; renew
   asks for a new address instead of the last one. It answers before the
   tunnel is up, so the pane polls GET /api/server until it is. */
export async function setServerTunnel(patch) {
  try {
    S.serverConfig = await api("PUT", "/api/server/tunnel", { enabled: !!S.serverConfig.tunnel?.enabled, ...patch });
  } catch (e) {
    fail(e);
  }
}

/* contextWindow is how many tokens the session's model holds, which the
   prompt bar's gauge measures the live context against. 0 means unknown.

   The window the provider reported for the last turn wins: the same model
   alias runs in a 200k or a 1M variant, so the per-model figure is only what
   to show until a turn says otherwise. */
export function contextWindow(session, stats) {
  if (stats?.context_window) return stats.context_window;
  if (!session) return 0;
  const model = providerOf(session.provider)?.models.find((m) => m.id === session.model);
  return model?.context_window || 0;
}

// Subscription allowances are provider-reported account limits, not guesses
// from token totals. Codex and Claude Code both answer a local query — the
// latter through its own /usage — and the server falls back to the newest
// reading a turn volunteered if the query fails. A provider that does neither
// returns no buckets.
//
// Asking costs a CLI process — Claude Code spends about two seconds on its
// own /usage — so a burst of model changes shares the one read in flight
// rather than spawning one each. Every window comes back on any of them.
//
// Keyed by provider and subscription both: two subscriptions of one provider
// have two allowances, and a work account's bars shown against a personal one
// would be worse than no bars at all.
const limitReads = {};
export function limitsKey(provider, accountID) {
  return `${provider}:${accountID || 0}`;
}
export function refreshSubscriptionLimits(provider, accountID) {
  if (!provider) return Promise.resolve();
  const key = limitsKey(provider, accountID);
  if (limitReads[key]) return limitReads[key];
  const read = api(
    "GET",
    `/api/providers/${encodeURIComponent(provider)}/subscription-limits?account=${accountID || 0}`,
  )
    .then((limits) => {
      S.subscriptionLimits[key] = limits;
    })
    .finally(() => {
      delete limitReads[key];
    });
  limitReads[key] = read;
  return read;
}
export function isStarred(provider, accountID, model, effort) {
  return S.stars.some(
    (s) => s.provider === provider && s.account_id === (accountID || 0) &&
      s.model === model && (s.effort || "") === (effort || ""),
  );
}

/* toggleStar flips one combination and keeps S.stars in step without
   re-fetching the list. */
export async function toggleStar(provider, accountID, model, effort) {
  const account = accountID || 0;
  const on = isStarred(provider, account, model, effort);
  await api(on ? "DELETE" : "POST", "/api/stars", {
    provider, account_id: account, model, effort,
  });
  S.stars = on
    ? S.stars.filter(
        (s) => !(s.provider === provider && s.account_id === account &&
          s.model === model && (s.effort || "") === (effort || "")),
      )
    : [...S.stars, { provider, account_id: account, model, effort,
        position: S.stars.length + 1, created_at: Date.now() }];
}

export async function reorderStars(stars) {
  await api("PUT", "/api/stars/order", stars.map((star) => ({
    provider: star.provider, account_id: star.account_id || 0,
    model: star.model, effort: star.effort || "",
  })));
  S.stars = stars.map((star, index) => ({ ...star, position: index + 1 }));
}

export const taskSounds = createTaskSounds(storage);
document.addEventListener("pointerdown", taskSounds.unlock);
document.addEventListener("keydown", taskSounds.unlock);

const attentionVisible = ref(!document.hidden);
const completedTasks = {};
let attentionLoaded = false;
document.addEventListener("visibilitychange", () => { attentionVisible.value = !document.hidden; });
/* Task IDs are UUIDs, so one copy of the read state serves a task's profile
   window and the flat view alike. See specs/074-task-attention.md. */
function saveTaskAttention() {
  try {
    clientStorage.setItem(UNREAD_KEY, JSON.stringify(S.unreadTasks));
    clientStorage.setItem(COMPLETED_KEY, JSON.stringify(completedTasks));
  } catch { /* memory still works */ }
}
function savedTurns(from, key, valid) {
  const turns = {};
  try {
    for (const [id, turn] of Object.entries(JSON.parse(from.getItem(key) || "{}") || {})) {
      if (Number.isSafeInteger(turn) && valid(turn)) turns[id] = turn;
    }
  } catch { /* Ignore invalid saved state. */ }
  return turns;
}
const savedUnread = (from) => savedTurns(from, UNREAD_KEY, (turn) => turn > 0 || turn === -1);
const savedCompleted = (from) => savedTurns(from, COMPLETED_KEY, (turn) => turn >= 0);
function readTaskAttention() {
  syncTaskAttention(S.unreadTasks, savedUnread(clientStorage));
  syncTaskAttention(completedTasks, savedCompleted(clientStorage));
}
/* Read state was once kept per profile, Default's under the key still in use.
   Each profile's copy joins the shared one the first time it opens. The flat
   view's copy is dropped: it never saw what was read in a profile. */
function adoptProfileAttention() {
  if (instanceKey(UNREAD_KEY) === UNREAD_KEY) return;
  if (!isFlatView) {
    Object.assign(S.unreadTasks, savedUnread(storage));
    for (const [id, turn] of Object.entries(savedCompleted(storage))) {
      completedTasks[id] = Math.max(completedTasks[id] || 0, turn);
    }
  }
  try {
    storage.removeItem(UNREAD_KEY);
    storage.removeItem(COMPLETED_KEY);
  } catch { /* the copy stays, and is read again next time */ }
  saveTaskAttention();
}
function loadTaskAttention() {
  if (attentionLoaded) return;
  readTaskAttention();
  adoptProfileAttention();
  attentionLoaded = true;
}
function reconcileProjectAttention() {
  if (reconcileTaskCompletions(S.unreadTasks, completedTasks,
    allProjects(S.projects).flatMap((project) => project.recent_sessions))) saveTaskAttention();
}
export function toggleTaskUnread(id) {
  if (S.unreadTasks[id]) delete S.unreadTasks[id];
  else S.unreadTasks[id] = -1; // Manually unread, including tasks without turns.
  saveTaskAttention();
}
// A transcript the app brings forward by itself, such as a restored tab or
// the neighbour of a closed one, has not been chosen, so it is not read.
let autoSelecting = false;
function selectAutomatically(select) {
  autoSelecting = true;
  try { select(); } finally { autoSelecting = false; }
}
trackTaskAttention(S.unreadTasks,
  () => S.tab?.kind === "session" ? S.tab.sessionID : null,
  () => attentionVisible.value, saveTaskAttention, () => autoSelecting);

/* ------------------------------------------------------------------ tabs */

/* addTab inserts an independent tab unless it is already open, in which case
   it just comes to the front. Project and session views use setContextTab. */
function addTab(tab) {
  if (!S.tabs.some((t) => t.id === tab.id)) insertTab(tab);
  selectTab(tab.id);
  resubscribe();
}


function isContextTab(tab) {
  return tab.kind === "project" || tab.kind === "session" || tab.kind === "schedule";
}

/* A project has one leading context slot. Selecting a project, a session or a
   scheduled job replaces that slot without disturbing files opened from the
   prior view.
   Those files follow the new context so their inspector and Tree context stay
   useful. This also folds old saved layouts with several session tabs into
   the current shape as they are restored. */
function setContextTab(tab) {
  const projectID = projectOfTab(tab);
  const previous = S.tabs.filter(
    (candidate) => isContextTab(candidate) && projectOfTab(candidate) === projectID,
  );
  const previousIDs = new Set(previous.map((candidate) => candidate.id));
  const first = S.tabs.findIndex((candidate) => projectOfTab(candidate) === projectID);

  if (previous.length === 1 && previous[0] === tab && first >= 0 && S.tabs[first] === tab) {
    return selectTab(tab.id);
  }

  const before = S.tabs.slice(0, Math.max(first, 0)).filter((candidate) => previousIDs.has(candidate.id)).length;
  for (const candidate of previous) keepDraft(candidate);
  S.tabs = S.tabs.filter((candidate) => !previousIDs.has(candidate.id));
  const at = first < 0 ? S.tabs.length : first - before;
  S.tabs.splice(at, 0, tab);
  for (const candidate of S.tabs) {
    if (previousIDs.has(candidate.owner)) candidate.owner = tab.id;
  }
  selectTab(tab.id);
  resubscribe();
}

/* An unsent prompt belongs to the conversation. keepDraft hands it to
   S.drafts as the tab goes, and openTask hands it back; closing or archiving
   the conversation is the one thing that throws it away. */
function keepDraft(tab) {
  if (tab.kind !== "session") return;
  if (tab.draft?.trim()) S.drafts[tab.sessionID] = tab.draft;
  else delete S.drafts[tab.sessionID];
}

/* insertTab puts every new tab at the end of its project workspace. Projects
   share one flat array, so the insertion point is immediately after that
   project's last tab rather than necessarily the end of the whole array. */
function insertTab(tab) {
  const id = projectOfTab(tab);
  let at = S.tabs.length;
  S.tabs.forEach((t, i) => {
    if (projectOfTab(t) !== id) return;
    at = i + 1;
  });
  S.tabs.splice(at, 0, tab);
}

/* swapTab puts a new tab where an old one sat, which is what reusing the
   temporary tab looks like: the strip keeps its length and its order, so the
   numbers do not shift under the pointer mid-click. */
function swapTab(id, tab) {
  const at = S.tabs.findIndex((t) => t.id === id);
  if (at < 0) return addTab(tab);
  S.tabs.splice(at, 1, tab);
  selectTab(tab.id);
  resubscribe();
}

/* The sidebar owns a project's complete session order. Project pages and the
   open subset in the tab strip are projections of it, so every drag starts by
   bringing those projections into the same order. Entries absent from a list
   (for example an archived session tab) keep their relative place after the
   ordered sessions. */
function orderBySessionID(items, ids, idOf) {
  const rank = new Map(ids.map((id, i) => [id, i]));
  return items
    .map((item, i) => ({ item, i }))
    .sort(
      (a, b) =>
        (rank.get(idOf(a.item)) ?? Infinity) - (rank.get(idOf(b.item)) ?? Infinity) || a.i - b.i,
    )
    .map(({ item }) => item);
}

function syncProjectSessionOrder(projectID, ids) {
  const project = projectByID(projectID);
  if (project) {
    project.recent_sessions = orderBySessionID(project.recent_sessions, ids, (session) => session.id);
  }
  const projectTab = S.tabs.find((tab) => tab.kind === "project" && tab.projectID === projectID);
  if (projectTab) {
    projectTab.data.sessions = orderBySessionID(projectTab.data.sessions, ids, (session) => session.id);
  }
  const slots = [];
  const sessions = [];
  S.tabs.forEach((tab, i) => {
    if (tab.kind === "session" && projectOfTab(tab) === projectID) {
      slots.push(i);
      sessions.push(tab);
    }
  });
  const orderedTabs = orderBySessionID(sessions, ids, (tab) => tab.sessionID);
  slots.forEach((i, j) => (S.tabs[i] = orderedTabs[j]));
}

/* moveTab is a tab dragged along the strip. Only tabs of the same kind trade
   places, and the numbers follow the strip rather than the strip following
   the numbers. */
export function moveTab(dragID, overID, after) {
  const from = S.tabs.findIndex((t) => t.id === dragID);
  const to = S.tabs.findIndex((t) => t.id === overID);
  if (from < 0 || to < 0 || from === to) return;
  if (S.tabs[from].kind !== S.tabs[to].kind) return;
  if (projectOfTab(S.tabs[from]) !== projectOfTab(S.tabs[to])) return;
  if (S.tabs[from].kind === "session") {
    const projectID = projectOfTab(S.tabs[from]);
    const project = projectByID(projectID);
    if (!project) return;
    const fromSidebar = project.recent_sessions.findIndex((session) => session.id === S.tabs[from].sessionID);
    const toSidebar = project.recent_sessions.findIndex((session) => session.id === S.tabs[to].sessionID);
    if (fromSidebar < 0 || toSidebar < 0) return;
    const boundary = toSidebar + (after ? 1 : 0);
    const index = boundary - (fromSidebar < boundary ? 1 : 0);
    if (fromSidebar === index) return;
    project.recent_sessions.splice(index, 0, ...project.recent_sessions.splice(fromSidebar, 1));
    syncProjectSessionOrder(projectID, project.recent_sessions.map((session) => session.id));
    return true;
  }
  const boundary = to + (after ? 1 : 0);
  const index = boundary - (from < boundary ? 1 : 0);
  if (from === index) return;
  S.tabs.splice(index, 0, ...S.tabs.splice(from, 1));
  return true;
}

/* A session tab drop changes the shared sidebar order before persisting it. */
export function persistTabOrder(id) {
  const tab = S.tabs.find((candidate) => candidate.id === id);
  if (tab?.kind !== "session") return;
  const project = projectByID(projectOfTab(tab));
  if (project) reorderSidebarTasks(project, project.recent_sessions.map((session) => session.id));
}

/* addToPrompt appends to the draft of the task the current tab belongs to,
   so a comment made on a result waits where the next prompt is written.
   Attached images stay attached. */
export function addToPrompt(text) {
  const owner = S.owner;
  if (owner?.kind !== "session") return false;
  const typed = promptText(owner.draft).trimEnd();
  owner.draft = withImages(typed ? `${typed}\n\n${text}` : text, promptImages(owner.draft));
  return true;
}

/* The prompt bar watches this counter. A counter, rather than a Boolean,
   makes each newly created session request focus even when one is already
   active. */
export function focusPrompt() {
  S.promptFocus += 1;
}

/* Picking a task from a list is a prelude to typing in it, so the cursor
   lands in its prompt box rather than on the row that was clicked. The tick
   waits for the bar to be there: arriving from a project page mounts it with
   this very switch, and the watcher only sees requests made after it mounts.
   See specs/025-blank-task-reuse.md for the same ordering when starting one. */
export async function pickTask(id) {
  await openTask(id);
  await nextTick();
  focusPrompt();
}

/* Selecting a tab selects its project with it. Which tab a project comes
   back on is switchProject's rule, not a remembered one. */
export function selectTab(id) {
  const tab = S.tabs.find((t) => t.id === id);
  if (!tab) return;
  S.activeTab = id;
  if (tab.kind === "session") rememberUsed(tab.detail.session);
  const projectID = projectOfTab(tab);
  if (projectID) S.activeProjectID = projectID;
}

/* Alt+1 … Alt+9 selects a session by its top-to-bottom sidebar position and
   leaves the prompt ready for the next message, exactly as clicking it does. */
export function selectTaskAt(n) {
  const session = projectByID(S.activeProjectID)?.recent_sessions[n - 1];
  if (!session) return;
  return pickTask(session.id);
}

/* Which field on the tab in front carries the id of the row it stands for. */
const ROW_ID = { project: "projectID", schedule: "scheduleID", session: "sessionID" };

/* Ctrl+PageUp and Ctrl+PageDown walk every row of the sidebar, top to bottom —
   each project and, under it, that project's scheduled jobs and then its
   tasks — wrapping at both ends rather than staying inside the active
   project. The order is the sidebar's own, jobs above tasks, so the keys walk
   what the eye reads. A project row opens its page, a job row its job and a
   task row the task. The tab in front only supplies where to start. */
export function selectAdjacentSidebarRow(step) {
  const shown = S.projects.flatMap((project) => {
    const { rows } = worktreeRows(project, S.activeProjectID);
    return rows.length ? rows : [project];
  });
  const rows = shown.flatMap((project) => [
    { kind: "project", id: project.id },
    ...project.schedules.filter((s) => s.every !== "pinned").map((schedule) => ({ kind: "schedule", id: schedule.id })),
    ...project.recent_sessions.map((session) => ({ kind: "session", id: session.id })),
  ]);
  if (!rows.length) return;
  const owner = S.owner;
  const isOwner = (row) => row.kind === owner?.kind && row.id === owner[ROW_ID[row.kind]];
  const at = rows.findIndex(isOwner);
  const next = at < 0 ? (step > 0 ? 0 : rows.length - 1) : (at + step + rows.length) % rows.length;
  const row = rows[next];
  if (row.kind === "project") openProject(row.id);
  else if (row.kind === "schedule") openSchedule(row.id);
  else openTask(row.id);
}

/* Ctrl+Tab and Ctrl+Shift+Tab walk every visible tab, wrapping at both ends. */
export function selectAdjacentTab(step) {
  const strip = S.strip;
  const n = strip.length;
  if (!n) return;
  const at = strip.findIndex((tab) => tab.id === S.activeTab);
  selectTab(strip[at < 0 ? (step > 0 ? 0 : n - 1) : (at + step + n) % n].id);
}

/* switchProject is how a project is reached, by Alt+A … Alt+H or a click on
   a row not already selected: the strip becomes that project's, on whatever
   was last left in its context slot — a task, a job or the page itself, since
   opening any of them replaces the one before. A project not visited yet
   lands on the top of its task list, the one Alt+1 reaches, and only a
   project with no tasks shows its page. The cursor goes to the prompt, when
   what comes up has one. */
export async function switchProject(id) {
  S.activeProjectID = id;
  const context = S.tabs.find((t) => isContextTab(t) && projectOfTab(t) === id);
  if (context) selectTab(context.id);
  else {
    // Nothing is in front while the view is fetched: the strip is already
    // this project's, and the tab that was showing belongs to the one left.
    S.activeTab = "";
    const first = projectByID(id)?.recent_sessions[0];
    if (first) await openTask(first.id);
    else await openProject(id);
  }
  await nextTick();
  focusPrompt();
}

/* A click on a project row, or its Command Palette entry: another project is
   switched to, back where it was left; the project already showing opens its
   page, which is the way back to the overview once a task is on top. */
export function pickProject(id) {
  return rootID(S.activeProjectID) === id ? openProject(id) : switchProject(lastFolderOf(id));
}

/* A worktree's own row goes to that folder exactly. */
export function pickWorktree(id) {
  return S.activeProjectID === id ? openProject(id) : switchProject(id);
}

/* A project with worktrees comes back on the one it was left in. */
const lastFolders = new Map();
function lastFolderOf(id) {
  const last = lastFolders.get(id);
  return rootID(last) === id ? last : id;
}
watch(() => S.activeProjectID, (id) => { if (id) lastFolders.set(rootID(id), id); });

/* Alt+A … Alt+H address the first eight projects by where they sit in the
   sidebar, so dragging one changes the letter that reaches it. The letter of
   the project already showing folds its tasks away, and pressing it again
   brings them back: the same chord is how the row is reached and how it is
   opened and shut, so nothing needs the mouse. */
export function selectProjectAt(i) {
  const p = S.projects[i];
  if (!p) return;
  if (rootID(S.activeProjectID) === p.id) toggleProjectTasks(p.id);
  else switchProject(lastFolderOf(p.id));
}

/* The chevron beside a project name, and Alt with its letter a second time. */
export function toggleProjectTasks(id) {
  const collapsed = S.collapsedProjects;
  if (collapsed.has(id)) collapsed.delete(id);
  else collapsed.add(id);
}

export function toggleWorktreeTasks(id) {
  const collapsed = S.collapsedWorktrees;
  if (collapsed.has(id)) collapsed.delete(id);
  else collapsed.add(id);
}

/* One project open at a time, or each keeping its own fold state — the
   General setting. Folding the others is applied on selection rather than
   stored as an extra flag per project, so the chevron and Alt-letter keep
   working on top of it: a project selected and then folded stays folded
   until it is selected again.

   Selection is watched rather than switchProject called from, because a
   project is also reached by Ctrl+PageDown and by Command Palette, which land
   on a task and take its project with them. Nothing selected folds nothing:
   a project being deleted deselects before the next one is chosen. */
export function setFoldOthers(on) {
  if (on === S.foldOthers) return;
  S.foldOthers = on;
  persist(FOLD_KEY, on ? "1" : "0");
  // At once, like the colours: the sidebar is behind the dialog.
  if (on) foldOtherProjects(S.activeProjectID);
}

function foldOtherProjects(id) {
  if (!S.foldOthers || !id) return;
  const collapsed = S.collapsedProjects;
  const root = rootID(id);
  collapsed.clear();
  for (const p of S.projects) if (p.id !== root) collapsed.add(p.id);
}

watch(() => S.activeProjectID, foldOtherProjects);

/* Nothing stored is a window that has never been asked, which keeps the
   default on rather than reading as off — only an answer turns it off. "" is
   how off was written before the default changed, and still reads as off. */
function loadFoldOthers() {
  try {
    const saved = storage.getItem(FOLD_KEY);
    if (saved !== null) S.foldOthers = saved === "1";
  } catch {
    /* keep the default */
  }
}

export function setLineNumbers(on) {
  S.lineNumbers = on;
  persist(LINE_NUMBERS_KEY, on ? "1" : "0");
}

export const FILL_COLUMNS = [20, 400];

export function setFillColumn(columns) {
  const n = Math.round(Number(columns));
  if (!Number.isFinite(n) || n < FILL_COLUMNS[0] || n > FILL_COLUMNS[1]) return false;
  S.fillColumn = n;
  persist(FILL_COLUMN_KEY, String(n));
  return true;
}

function loadEditorPreferences() {
  try {
    const numbers = storage.getItem(LINE_NUMBERS_KEY);
    if (numbers !== null) S.lineNumbers = numbers === "1";
    const columns = storage.getItem(FILL_COLUMN_KEY);
    if (columns !== null) setFillColumn(columns);
  } catch {
    /* keep the defaults */
  }
}

/* closeTab also closes the files opened from the tab, which have nothing to
   belong to once it is gone, and moves to the neighbour in the same project
   rather than back to the first tab. `closeTabOnly` is the keyboard variant:
   it removes just the tab in front, leaving any files it opened in place.
   Closing a tab only removes that view; archiving is a separate action.

   Unsaved edits stop it: closing a file that has been typed into — or a
   conversation holding one — asks first, and resolveClosing comes back here
   once the answer has been carried out. `force` is for a project being
   deleted, which has already been confirmed and takes everything with it. */
/* Ctrl+W closes exactly the tab that is in front. The tab-strip × continues
   to use closeTab, whose cascade is useful when intentionally dismissing a
   whole conversation and its opened files. */
export function closeTabOnly(id) {
  return closeTab(id, true, false, false);
}

export async function closeTab(id, remember = true, force = false, cascade = true) {
  const tab = S.tabs.find((t) => t.id === id);
  if (!tab) return;
  const unsaved = force ? [] : unsavedUnder(id, cascade);
  if (unsaved.length) {
    S.closing = { id, remember, cascade, tabs: unsaved };
    return;
  }
  const projectID = projectOfTab(tab);
  const dependents = cascade ? S.tabs.filter((t) => t.owner === id) : [];
  if (remember) rememberClosedTab(projectID, tab, dependents);
  if (tab.kind === "session") delete S.drafts[tab.sessionID];
  // Its own project's list, not the strip: a project being deleted closes
  // tabs that are not on screen.
  const at = S.tabs.filter((t) => projectOfTab(t) === projectID).findIndex((t) => t.id === id);
  S.tabs = S.tabs.filter((t) => t.id !== id && (!cascade || t.owner !== id));
  // The tab was the shell. A terminal whose tab has gone has nothing left to
  // draw it, so it is ended rather than left running unseen.
  if (tab.kind === "terminal") endTerminal(tab.terminalID);
  if (S.activeTab === id || !S.tabs.some((t) => t.id === S.activeTab)) {
    const left = S.tabs.filter((t) => projectOfTab(t) === projectID);
    const next = left[Math.min(at, left.length - 1)];
    if (next) selectAutomatically(() => selectTab(next.id));
    else {
      S.activeTab = "";
      // Emptying a workspace falls back to its project page, which is where
      // the next conversation is started from. Closing the page itself does
      // not bring it back — that one is deliberate.
      if (tab.kind !== "project" && projectID === S.activeProjectID) {
        // A worktree whose last task went has no row to come back to.
        const project = projectByID(projectID);
        if (project?.parent_project_id && !project.schedules.length &&
          project.recent_sessions.every((session) => session.id === tab.sessionID)) {
          switchProject(project.parent_project_id);
        } else openProject(projectID, true);
      }
    }
  }
  resubscribe();
}

function rememberClosedTab(projectID, tab, dependents = [], archived = false) {
  if (!projectID) return;
  const saved = savedTab(tab);
  // A terminal is a running shell rather than a view of something that is
  // still there, so closing one ends it and Ctrl+Shift+T has nothing to bring
  // back. Remembering a blank entry would stall the stack on it.
  if (!saved) return;
  const closed = S.closedTabs[projectID] || [];
  S.closedTabs[projectID] = [{
    tab: saved,
    dependents: dependents.map(savedTab).filter(Boolean),
    archived,
  }, ...closed];
}

async function openSavedTab(tab) {
  if (!tab) return false;
  if (tab.kind === "project") await openProject(tab.projectID, true);
  else if (tab.kind === "schedule") await openSchedule(tab.scheduleID, true);
  else if (tab.kind === "session") {
    await openTask(tab.sessionID, true);
    const open = S.tabs.find((candidate) => candidate.id === tab.id);
    if (open) open.draft = typeof tab.draft === "string" ? tab.draft : "";
  } else if (tab.kind === "file") {
    const owner = S.tabs.some((open) => open.id === tab.owner) ? tab.owner : "";
    await openFileIn(tab.projectID, owner, tab.path, restoreOpts(tab));
  }
  return S.tabs.some((open) => open.id === tab.id);
}

/* Ctrl+Shift+T walks the closed entries newest-first, scoped to the project
   in front. Archived sessions are reopened by unarchiving; ordinary tab
   closes never change the session itself. */
export async function reopenClosedTab() {
  const closed = S.closedTabs[S.activeProjectID];
  const entry = closed?.[0];
  if (!entry?.tab) return;
  let restored;
  if (entry.archived) {
    restored = await setTaskArchived({ id: entry.tab.sessionID }, false);
    if (restored) {
      restored = await openSavedTab(entry.tab);
      for (const tab of entry.dependents) await openSavedTab(tab);
      selectTab(entry.tab.id);
    }
  } else {
    restored = await openSavedTab(entry.tab);
    if (restored) {
      for (const tab of entry.dependents) await openSavedTab(tab);
      selectTab(entry.tab.id);
    }
  }
  if (restored) closed.shift();
}

/* currentProjectID is the project the right panel works against, whichever
   kind of view is in front — and the selected project when the strip is
   empty, so closing the last tab does not empty the Tree as well. */
/* defaultProjectID is the project to show when nothing else is selected. The
   orchestrator exists from the first launch, so it is skipped: a window with
   no project of the user's own shows the empty workspace instead. */
export function defaultProjectID() {
  return S.projects.find((p) => p.kind !== "orchestrator")?.id || 0;
}

/* projectByID finds a project or one of its worktrees; rootID names the
   project either belongs to. See specs/104-worktrees.md. */
export const projectByID = (id) => findProject(S.projects, id);
export const rootID = (id) => rootProject(S.projects, id)?.id || 0;

export function currentProjectID() {
  if (S.detail) return S.detail.session.project_id;
  if (S.project) return S.project.project.id;
  return S.activeProjectID;
}

/* workspaceProjectID is what the right panel reads: the worktree being
   looked at, or the current project. */
export function workspaceProjectID() {
  return S.look || currentProjectID();
}

/* In the flat view the model picker, Settings and the screen follow the
   profile of the project in front, so moving to a project on another profile
   or machine reads that profile's models and that machine's screen. See
   specs/100-flat-view.md. */
function frontSource() {
  return projectByID(currentProjectID())?.source;
}

if (isFlatView) {
  setFlatScope(currentProjectID);
  watch(() => frontSource()?.id, (now, before) => {
    if (!now || now === before) return;
    loadScreenInfo();
    if (initialized) {
      loadProviders().catch(() => {});
      loadModes().catch(() => {});
    }
  });
}

/* -------------------------------------------------------------- terminals */

/* A terminal is a shell running in the project's folder, drawn in a tab of its
   own. The shell lives in the server for as long as the app does and the tab
   is only a view of it: switching project hides that tab with the rest of the
   project's strip and leaves the shell running, and coming back shows it
   again, in the order the terminals were opened. Which task is in front never
   enters into it — a terminal belongs to the project, not to a conversation.
   See specs/073-terminals.md.

   Terminal tabs are not saved with the rest — savedTab answers null for one —
   because a shell does not outlive the app that started it, and a restored tab
   pointing at a dead one would be a window of nothing. A reloaded window asks
   the server which terminals its project still has instead, which is the same
   question that brings a project's terminals back when it is selected. */

function terminalTab(info) {
  return {
    id: "terminal:" + info.id,
    kind: "terminal",
    terminalID: info.id,
    projectID: info.project_id,
    label: info.title,
    dir: info.dir,
  };
}

/* The button under the prompt. The shell starts in the folder of whichever
   project the view in front belongs to, which is the folder the agent is
   working in. */
export async function openTerminal() {
  const projectID = currentProjectID();
  if (!projectID) return;
  try {
    addTab(terminalTab(await api("POST", `/api/projects/${projectID}/terminals`, {})));
  } catch (error) {
    fail(error);
  }
}

/* endTerminal is the other half of closing a terminal tab: the tab has gone
   from the strip, and this ends the shell it stood for. One the server has
   already forgotten — a shell that exited on its own — is not worth a
   complaint. */
function endTerminal(id) {
  api("DELETE", "/api/terminals/" + id).catch(() => {});
}

/* syncTerminals brings one project's terminal tabs into line with the shells
   the server actually has: it adds a tab for each shell with none, and drops
   any tab whose shell has gone. */
export async function syncTerminals(projectID) {
  if (!projectID) return;
  let open;
  try {
    open = await api("GET", `/api/projects/${projectID}/terminals`);
  } catch {
    return; /* A project that cannot be asked keeps the tabs it has. */
  }
  const live = new Set(open.map((info) => info.id));
  for (const tab of [...S.tabs]) {
    if (tab.kind === "terminal" && tab.projectID === projectID && !live.has(tab.terminalID)) {
      closeTab(tab.id, false);
    }
  }
  /* In the server's order, which is the order they were opened in, so a
     project's terminals come back arranged the way they were left. */
  for (const info of open) {
    if (!S.tabs.some((tab) => tab.id === "terminal:" + info.id)) insertTab(terminalTab(info));
  }
}

/* Asked for one project at a time, as it is selected, rather than for all of
   them at once: a window with eight projects should not spend eight requests
   at launch on shells it is not showing. */
watch(() => S.activeProjectID, syncTerminals);

/* ----------------------------------------------------------------- screen */

/* The Screen tab shows the machine this window is connected to — a remote
   profile, `--remote`, or a browser on another device — and drives its mouse
   and keyboard. It is the machine's, not a project's, so there is one: opening
   it from another project moves it there. Like a terminal it is not saved,
   since it is a live view; the stream runs only while the tab is in front.
   See specs/096-screen.md. */

export async function loadScreenInfo() {
  try {
    S.screen = await api("GET", "/api/screen");
  } catch {
    S.screen = null; // an older server, or none to ask
  }
}

/* The button is offered where it would show another machine: on this one it
   would only show itself. */
export function screenOffered() {
  return !!S.screen && (isRemoteConnection() || !!frontSource()?.remote || S.screen.same_machine === false);
}

export function openScreen() {
  const projectID = currentProjectID();
  if (!projectID) return;
  let tab = S.tabs.find((t) => t.kind === "screen");
  if (tab && tab.projectID !== projectID) {
    S.tabs = S.tabs.filter((t) => t !== tab);
    tab = null;
  }
  addTab(tab || {
    id: "screen",
    kind: "screen",
    projectID,
    label: screenLabel(),
  });
}

function screenLabel() {
  const machine = frontSource()?.remote ? frontSource().machine : S.instanceInfo?.name;
  return machine ? `Screen · ${machine}` : "Screen";
}

export async function setScreenEnabled(enabled) {
  try {
    S.screen = await api("PUT", "/api/screen", { enabled });
  } catch (error) {
    fail(error);
  }
}

/* -------------------------------------------------------------- projects */

/* Several things ask for the project list at once — a turn starting, a tab
   opening, a drag landing — and those answers can come back in any order.
   Only the newest is worth keeping: an older one would take a running task's
   dot off the sidebar, or put a finished one back, until the next event. A
   caller whose read was overtaken waits for the newest, since what it does
   next, such as selecting a project it just added, reads S.projects.

   The stream is reopened from here too, since the sidebar follows the turns
   of every project it draws. */
let projectsRead = 0;
let newestProjectsRead;

export function refreshProjects() {
  newestProjectsRead = readProjects(++projectsRead);
  return newestProjectsRead;
}

async function readProjects(read) {
  const projects = await api("GET", "/api/projects");
  if (read !== projectsRead) return newestProjectsRead;
  // A project that turns up while one project at a time is the rule arrives
  // folded: it is not the selected one, and nothing has opened it yet.
  if (S.foldOthers) {
    const known = new Set(S.projects.map((project) => project.id));
    for (const p of projects) {
      if (!known.has(p.id) && p.id !== S.activeProjectID && !p.worktrees?.some((w) => w.id === S.activeProjectID)) S.collapsedProjects.add(p.id);
    }
  }
  // Changes can come from another window or the orchestrator. Remove views
  // whose project was hidden, archived or deleted there, just as a local
  // action does.
  const visible = new Set(allProjects(projects).map((p) => p.id));
  let detached = false;
  let next = 0;
  for (const p of allProjects(S.projects)) {
    if (visible.has(p.id)) continue;
    if (detachProject(p.id)) {
      detached = true;
      if (visible.has(p.parent_project_id)) next = p.parent_project_id;
    }
  }
  S.projects = projects;
  // The API has identified the storage scope. Restore attention before
  // subscribing, so an early event cannot overwrite the saved baseline.
  loadTaskAttention();
  reconcileProjectAttention();
  if (S.look && !visible.has(S.look)) S.look = 0;
  refreshWorktrees();
  for (const project of allProjects(S.projects)) {
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === project.id);
    if (tab) {
      tab.data.project = project;
      tab.label = project.name;
    }
    syncProjectSessionOrder(project.id, project.recent_sessions.map((session) => session.id));
  }
  resubscribe();
  next ||= defaultProjectID();
  if (detached && !S.activeProjectID && next) await switchProject(next);
}

/* reorderProjects persists the sidebar order after it has already moved under
   the pointer. Re-reading on failure is the one reliable way to undo a drag. */
export async function reorderProjects(ids) {
  try {
    await api("POST", "/api/projects/order", { ids });
    await refreshProjects();
  } catch (e) {
    fail(e);
    refreshProjects().catch(() => {});
  }
}

/* openProject puts the project in a tab: everything still open in it, with
   its totals, files and options on the right. */
export async function openProject(id, silent = false) {
  const open = S.tabs.find((t) => t.id === "project:" + id);
  if (open) return setContextTab(open);
  const show = await loadProjectTab(id, silent);
  if (!show) return;
  show();
  await Promise.all([refreshProjects(), refreshSessions()]).catch(fail);
}

/* loadProjectTab fetches the page and hands back what puts it on the strip,
   or nothing when there is no page to put there. Fetching is split from
   showing so a restored strip can ask for all its tabs at once and still
   rebuild them in the order they were saved in — see restoreOpenTabs. */
async function loadProjectTab(id, silent = false) {
  let project, sessions;
  try {
    [project, sessions] = await Promise.all([
      api("GET", "/api/projects/" + id),
      projectSessions(id),
    ]);
  } catch (e) {
    if (!silent) fail(e);
    return null;
  }
  // A stale open-tab record can outlive a project being hidden in another
  // window. Hidden projects are reachable through the restore menu, not by
  // reopening that old tab behind the sidebar.
  if (project.hidden_at) return null;
  return () => {
    const tab = reactive({
      id: "project:" + id,
      kind: "project",
      label: project.name,
      projectID: id,
      data: { project, sessions, stats: null, metrics: [], schedules: [], revision: 0 },
    });
    setContextTab(tab);

  };
}

/* The project page's own list is what is still open in the project, in the
   order it was dragged into. */
function projectSessions(id) {
  return api("GET", `/api/sessions?window=all&project_id=${id}&include_done=false&limit=0`);
}

/* The project's scheduled jobs, both states in one request: the sidebar shows
   only the open ones, so the page is the only place an archived job can be
   seen or brought back. One request rather than the two the sessions take,
   because jobs are made by hand and a project has a handful, not the hundreds
   a limit could cut. */
function projectSchedules(id) {
  return api("GET", `/api/schedules?window=all&project_id=${id}&include_done=true`);
}

// Secondary panes are read only while visible. A revision invalidates their
// component-local requests when a task event changes the project.
export async function loadProjectPane(tab, pane) {
  const id = tab.projectID;
  if (pane === "stats") {
    const [stats, metrics] = await Promise.all([
      api("GET", `/api/projects/${id}/stats`),
      api("GET", `/api/projects/${id}/metrics`),
    ]);
    return { stats, metrics };
  }
  if (pane === "jobs") return { schedules: await projectSchedules(id) };
  return {};
}

async function reloadProjectTab(tab) {
  tab.data.revision++;
  try {
    tab.data.sessions = await projectSessions(tab.projectID);
  } catch {
    /* a refresh that fails is not worth interrupting anyone over */
  }
}

/* reloadProjects refreshes every open project tab. Debounced because the end
   of a turn arrives on both the session's topic and its project's, and takes
   no argument so two projects cannot collapse into one reload. */
const reloadProjects = debounce(() => {
  for (const t of S.tabs) if (t.kind === "project") reloadProjectTab(t);
}, 150);

/* reloadLists re-reads the two listings a turn moves: the sidebar's projects
   and the Sessions list. Debounced for the same reason reloadProjects is —
   the end of a turn arrives twice, and a busy project ends several at once. */
const reloadLists = debounce(() => {
  refreshProjects().catch(() => {});
  refreshSessions().catch(() => {});
}, 150);

/* reloadBackgroundWork re-reads what draws a running task's background work
   (specs/083): the sidebar's listing, and the task lists of the project tabs
   it happened in. Changes are collected per project, so two projects do not
   collapse into one reload. */
const backgroundProjects = new Set();
const reloadBackgroundWork = debounce(() => {
  refreshProjects().catch(() => {});
  for (const t of S.tabs) if (t.kind === "project" && backgroundProjects.has(t.projectID)) reloadProjectTab(t);
  backgroundProjects.clear();
}, 150);

export async function addProject(path, name) {
  await api("POST", "/api/projects", { path, name });
  await refreshProjects();
  if (!S.activeProjectID && defaultProjectID()) await switchProject(defaultProjectID());
}

export async function removeProject(p) {
  try {
    await api("DELETE", "/api/projects/" + p.id);
    const wasShowing = detachFamily(p);
    await Promise.all([refreshProjects(), refreshSessions()]);
    if (wasShowing && defaultProjectID()) await switchProject(defaultProjectID());
  } catch (e) {
    fail(e);
  }
}

export async function moveProject(p, profileID) {
  if (S.tabs.some((t) => rootID(projectOfTab(t)) === p.id && isDirty(t))) {
    throw new Error("Save or discard this project's file edits before moving it.");
  }
  await api("POST", `/api/profiles/${encodeURIComponent(profileID)}/projects/${p.id}/move`);
  const wasShowing = detachFamily(p);
  await Promise.all([refreshProjects(), refreshSessions()]);
  if (wasShowing && defaultProjectID()) await switchProject(defaultProjectID());
}

/* detachProject takes a project off the screen, and says whether it was the
   selected one. Nothing in the strip can belong to a project that has left
   the sidebar, hidden, deleted or archived. Deselecting comes first, so an
   emptied workspace does not try to reopen its page. Files close unsaved on
   purpose: a project being taken out of the sidebar has no visible place to
   keep them. */
function detachProject(id) {
  const wasShowing = S.activeProjectID === id;
  if (wasShowing) S.activeProjectID = null;
  for (const t of [...S.tabs]) {
    if (projectOfTab(t) === id || t.projectID === id) closeTab(t.id, false, true);
  }
  return wasShowing;
}

// A project's worktrees leave the sidebar with it.
function detachFamily(p) {
  const family = projectByID(p.id) || p;
  return [family, ...(family.worktrees || [])].map((member) => detachProject(member.id)).some(Boolean);
}

/* setProjectArchived puts a project away, or brings it back. Unlike deleting,
   nothing is destroyed: its tasks, its history and its place in the order all
   wait for it. Archiving takes it out of the sidebar, the Go To list and the
   scheduler; Settings is where the archived ones are, and where they come
   back from. */
export async function setProjectArchived(p, archived) {
  try {
    await api("PATCH", "/api/projects/" + p.id, { archived });
    const wasShowing = archived && detachFamily(p);
    await Promise.all([refreshProjects(), refreshSessions(), loadArchivedProjects()]);
    // Restoring the only project there is leaves nothing selected, and the
    // sidebar, the Tree and Ctrl+N all want one.
    const next = archived ? defaultProjectID() : p.id;
    if ((wasShowing || !S.activeProjectID) && next) await switchProject(next);
  } catch (e) {
    fail(e);
  }
}

/* Read when Settings opens rather than with every project list: the archived
   ones do not change while it is shut, and refreshProjects runs on every turn
   that starts or ends. */
export async function loadArchivedProjects() {
  S.archivedProjects = await api("GET", "/api/projects?archived=true");
}

/* The hidden list is small and only exists for the sidebar menu, so it is
   fetched on demand instead of delaying the first paint. Once it has been
   opened, project-change events keep it current for this window. */
export async function loadHiddenProjects() {
  S.hiddenProjects = await api("GET", "/api/projects?hidden=true");
  S.hiddenProjectsLoaded = true;
}

// Share one scan per project across its button and all task menus.
export const projectQueueActions = computed(() => new Map(
  allProjects(S.projects).map((project) => [project.id, projectQueueAction(project)]),
));

export async function setProjectQueuePaused(project, queue_paused) {
  try {
    await api("PATCH", "/api/projects/" + project.id, { queue_paused });
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* setProjectHidden changes visibility without touching the project's tasks,
   history or saved order. Hiding the selected project hands the screen to the
   first visible project; restoring only changes selection when there is no
   project in front. */
export async function setProjectHidden(p, hidden) {
  try {
    await api("PATCH", "/api/projects/" + p.id, { hidden });
    const wasShowing = hidden && detachFamily(p);
    await Promise.all([refreshProjects(), refreshSessions(), loadHiddenProjects()]);
    const next = hidden ? defaultProjectID() : p.id;
    if ((wasShowing || !S.activeProjectID) && next) await switchProject(next);
  } catch (e) {
    fail(e);
  }
}

export async function loadOrchestratorConfig() {
  S.orchestrator = await api("GET", "/api/orchestrator");
}

export async function setOrchestratorEnabled(enabled) {
  try {
    S.orchestrator = await api("PUT", "/api/orchestrator", { enabled });
    await Promise.all([refreshProjects(), refreshSessions(), loadArchivedProjects()]);
    const next = enabled ? S.orchestrator.project_id : defaultProjectID();
    if (!S.activeProjectID && next) await switchProject(next);
  } catch (e) {
    fail(e);
  }
}

export async function resetOrchestratorPrompt() {
  try {
    S.orchestrator = await api("POST", "/api/orchestrator/prompt/reset");
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* Every tab names its project: a file carries one of its own because the view
   it was opened from can be closed while it stays open. That is the project
   whose strip holds the tab. A file of a worktree that is only being looked
   at is read from there, by its projectID, but sits in the strip it was
   opened from, its home. */
function projectOfTab(t) {
  if (t.kind === "session") return t.detail.session.project_id;
  return t.home || t.projectID || null;
}

export async function renameProject(p, name) {
  name = name.trim();
  if (!name || name === p.name) return;
  try {
    const updated = await api("PATCH", "/api/projects/" + p.id, { name });
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === p.id);
    if (tab) {
      tab.data.project = updated;
      tab.label = updated.name;
    }
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* updateProjectPath repoints a project at a new folder, for when the one on
   disk has moved. The Tree and Changed panes read the old folder until told
   otherwise, so a successful move refreshes them like switching projects
   does. */
export async function updateProjectPath(p, path) {
  // The picker hands back a trailing slash so the next keystroke filters
  // inside the folder; a stored path never has one, and without stripping it
  // here re-picking the folder already in use would look like a change.
  path = path.trim().replace(/(?!^)\/+$/, "");
  if (!path || path === p.path) return;
  try {
    const updated = await api("PATCH", "/api/projects/" + p.id, { path });
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === p.id);
    if (tab) tab.data.project = updated;
    await Promise.all([refreshProjects(), refreshInspector()]);
  } catch (e) {
    fail(e);
  }
}

/* setProjectPrompt sets the standing prompt every conversation started in the
   project opens with. Conversations already under way keep the copy they were
   given, so this only reaches the next one — which is why nothing else needs
   refreshing here beyond the lists that draw the project itself. An empty
   prompt is a real value: it is how the injection is turned off. */
export async function setProjectPrompt(p, prompt) {
  prompt = prompt.trim();
  if (prompt === (p.prompt || "")) return;
  try {
    const updated = await api("PATCH", "/api/projects/" + p.id, { prompt });
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === p.id);
    if (tab) tab.data.project = updated;
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* ------------------------------------------------------------------ modes */

/* A mode is a way of working kept apart from any project: a titled standing
   prompt. A project links to one, and it goes ahead of the project's own
   prompt; a task picks its project's, another or none before its first
   prompt. Linked, not copied, so editing a mode reaches every project that
   uses it — and, as with the project prompt, only conversations yet to start.
   See specs/101-modes.md. */
/* A remote older than modes answers with its page instead of a list, which
   api reads as null. Its library is empty, not missing: every view that
   lists modes, the prompt bar's among them, expects a list. */
export async function loadModes() {
  S.modes = (await api("GET", "/api/modes")) || [];
}

export async function createMode(title, body) {
  try {
    const mode = await api("POST", "/api/modes", { title, body });
    await loadModes();
    return mode;
  } catch (e) {
    fail(e);
  }
}

/* fields is { title } or { body }: an editor commits the one it holds. */
export async function updateMode(mode, fields) {
  try {
    await api("PATCH", "/api/modes/" + mode.id, fields);
  } catch (e) {
    fail(e);
  }
  await loadModes().catch(() => {});
}

/* Projects using it are left with none; tasks yet to start and schedules
   fall back to their project's. */
export async function deleteMode(mode) {
  try {
    await api("DELETE", "/api/modes/" + mode.id);
    await Promise.all([loadModes(), refreshProjects()]);
  } catch (e) {
    fail(e);
  }
}

/* 0 unlinks the project from its mode. */
export async function setProjectMode(p, modeID) {
  if (modeID === (p.mode_id || 0)) return;
  try {
    const updated = await api("PATCH", "/api/projects/" + p.id, { mode_id: modeID });
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === p.id);
    if (tab) tab.data.project = updated;
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* saveProjectPromptAsMode makes a project's own prompt a mode other projects
   can link to. The text moves rather than being copied, so the project ends
   up telling its tasks the same as before: the mode, now linked, and nothing
   of its own beside it. */
export async function saveProjectPromptAsMode(p, title) {
  const mode = await createMode(title, p.prompt || "");
  if (!mode) return;
  try {
    const updated = await api("PATCH", "/api/projects/" + p.id, { mode_id: mode.id, prompt: "" });
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === p.id);
    if (tab) tab.data.project = updated;
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* modeChoices is what a task, a pinned prompt or a schedule in the project
   can open with: 0 is the project's mode, so that mode is not offered twice,
   and -1 is none, which only differs from 0 when the project has one. */
export function modeChoices(projectID) {
  const project = projectByID(projectID);
  const own = S.modes.find((m) => m.id === project?.mode_id);
  return [
    { label: own ? `${own.title} (project)` : "No mode", value: 0 },
    ...(own ? [{ label: "No mode", value: -1 }] : []),
    ...S.modes.filter((m) => m !== own).map((m) => ({ label: m.title, value: m.id })),
  ];
}

/* The mode a task opens with, picked in the prompt bar before its first
   prompt: 0 is its project's, -1 none. */
export async function setTaskMode(modeID) {
  const tab = S.owner;
  if (tab?.kind !== "session" || modeID === (tab.detail.session.mode_id || 0)) return;
  try {
    tab.detail.session = await api("PATCH", "/api/sessions/" + tab.sessionID, { mode_id: modeID });
  } catch (e) {
    fail(e);
  }
}

/* setProjectRunMode chooses whether the project's agents run tools on their
   own ("auto") or ask first ("manual"). The next turn picks it up. */
export async function setProjectRunMode(p, runMode) {
  if (runMode === (p.run_mode || "auto")) return;
  try {
    const updated = await api("PATCH", "/api/projects/" + p.id, { run_mode: runMode });
    const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === p.id);
    if (tab) tab.data.project = updated;
    await refreshProjects();
  } catch (e) {
    fail(e);
  }
}

/* openProjectPrompt is where the transcript's injected-prompt chip goes: the
   project page, open on the prompt that was injected rather than on its task
   list. The pane is set on the tab because one ProjectView serves every
   project and reopening an already-open page does not remount it. */
export async function openProjectPrompt(projectID) {
  await openProject(projectID);
  const tab = S.tabs.find((t) => t.kind === "project" && t.projectID === projectID);
  if (tab) tab.pane = "prompt";
}

/* ------------------------------------------------------------- schedules */

/* A schedule is a prompt plus a clock: every time it comes due it starts a
   new session with the same prompt. It is not a session itself — no
   transcript, no turns — which is why it is its own list and its own kind of
   tab. See specs/028-scheduled-jobs.md. */

export function loadScheduleDefaults() {
  try {
    const saved = JSON.parse(storage.getItem(SCHEDULE_KEY));
    return saved ? { ...DEFAULT_SCHEDULE, ...saved } : { ...DEFAULT_SCHEDULE };
  } catch {
    return { ...DEFAULT_SCHEDULE };
  }
}

function rememberScheduleDefaults(form) {
  persist(SCHEDULE_KEY, JSON.stringify(form));
}

export async function refreshSchedules() {
  const params = new URLSearchParams({ window: S.window });
  if (S.query.trim()) params.set("q", S.query.trim());
  S.schedules = await api("GET", "/api/schedules?" + params);
}

/* createSchedule turns the prompt in the box into a repeating one. Everything
   else is already on screen — the project, the model, the effort — so the
   dialog only asked for the recurrence and the number of runs. The schedule
   opens in front, since a clock nobody can see is worth nothing. */
export async function createSchedule(form) {
  const tab = S.owner;
  const prompt = (tab?.kind === "session" ? tab.draft : "").trim();
  if (!tab || tab.kind !== "session" || !prompt) return;
  const s = tab.detail.session;
  // Cleared before the request, as sending and queueing both do.
  tab.draft = "";
  try {
    const created = await api("POST", "/api/schedules", {
      project_id: s.project_id,
      prompt,
      provider: s.provider,
      account_id: s.account_id,
      model: s.model,
      effort: s.effort || "",
      permission: s.permission,
      mode_id: s.mode_id || 0,
      ...scheduleRecurrence(form),
      remaining: form.remaining,
      finish_condition: form.finishCondition || "",
    });
    // The condition belongs to this prompt, so the next dialog opens without it.
    const { finishCondition, ...defaults } = form;
    if (form.every !== "pinned") rememberScheduleDefaults(defaults);
    await Promise.all([refreshProjects(), refreshSchedules()]).catch(() => {});
    openSchedule(created.schedule.id);
  } catch (e) {
    if (!tab.draft) tab.draft = prompt;
    fail(e);
  }
}

/* openSchedule puts a schedule in the project's context slot — the same one a
   project page and a conversation share, so a job read on the way past does
   not leave a tab behind. It shows its prompt, its clock, and every run it has
   spawned or skipped. */
export async function openSchedule(id, silent = false) {
  const tabID = "schedule:" + id;
  const open = S.tabs.find((t) => t.id === tabID);
  if (open) {
    await reloadScheduleTab(open);
    return selectTab(tabID);
  }
  (await loadScheduleTab(id, silent))?.();
}

/* loadScheduleTab reads the job and hands back what puts it on the strip, the
   same way loadProjectTab does. */
async function loadScheduleTab(id, silent = false) {
  let detail;
  try {
    detail = await api("GET", "/api/schedules/" + id);
  } catch (e) {
    if (!silent) fail(e);
    return null;
  }
  return () =>
    setContextTab({
      id: "schedule:" + id,
      kind: "schedule",
      label: detail.schedule.title,
      scheduleID: id,
      projectID: detail.schedule.project_id,
      data: detail,
    });
}

async function reloadScheduleTab(tab) {
  try {
    tab.data = await api("GET", "/api/schedules/" + tab.scheduleID);
    tab.label = tab.data.schedule.title;
  } catch {
    /* a refresh that fails is not worth interrupting anyone over */
  }
}

/* Debounced for the same reason project tabs are: a fire publishes on spawn
   and again when the run ends. */
const reloadSchedules = debounce(() => {
  for (const t of S.tabs) if (t.kind === "schedule") reloadScheduleTab(t);
  refreshProjects().catch(() => {});
  refreshSchedules().catch(() => {});
  // The project page lists the project's jobs, archived ones included, so a
  // schedule that moved moves there too.
  reloadProjects();
  // Finished runs stay open until the user archives them. Refresh their
  // status even when no task tab is watching the run's done event.
  refreshSessions().catch(() => {});
}, 150);

export async function patchSchedule(schedule, body) {
  try {
    const updated = await api("PATCH", "/api/schedules/" + schedule.id, body);
    const tab = S.tabs.find((t) => t.kind === "schedule" && t.scheduleID === schedule.id);
    if (tab) {
      tab.data.schedule = updated;
      tab.label = updated.title;
    }
    await Promise.all([refreshProjects(), refreshSchedules()]).catch(() => {});
    // The sidebar holds the open jobs; the project page holds those and the
    // archived ones, which is where archiving and restoring are done.
    reloadProjects();
    return updated;
  } catch (e) {
    fail(e);
  }
}

/* Paused, nothing is scheduled at all until it is resumed, and resuming
   restarts the cadence from now rather than firing what the pause held back —
   the server books the next run. */
export function setSchedulePaused(schedule, paused) {
  return patchSchedule(schedule, { paused });
}

/* runScheduleNow forces one run right now, from the schedule's own Run menu
   (specs/028-scheduled-jobs.md). It runs even if a previous fire is still
   going and never spends the counter — both the server's doing, not this
   call's — so there is nothing to reconcile here beyond the request itself:
   the schedule_changed event that follows redraws the run it started. */
export function runScheduleNow(schedule, enqueue) {
  return api("POST", `/api/schedules/${schedule.id}/run`, { enqueue }).catch(fail);
}

/* How many runs are left is not a decision made once: -1 is forever, and the
   view can move it up or down whenever. */
export function setScheduleRemaining(schedule, remaining) {
  const n = Math.trunc(Number(remaining));
  if (!Number.isFinite(n) || n === schedule.remaining) return;
  return patchSchedule(schedule, { remaining: n < -1 ? -1 : n });
}

/* Nor is the prompt: a schedule worth keeping is not worth remaking over a
   typo. Runs already spawned are ordinary sessions and keep the text they
   were started with; only future ones follow the new prompt. */
export function setSchedulePrompt(schedule, prompt) {
  prompt = prompt.trim();
  if (!prompt || prompt === schedule.prompt) return;
  return patchSchedule(schedule, { prompt });
}

/* Nor the finish condition. Empty turns it off. */
export function setScheduleFinishCondition(schedule, condition) {
  condition = condition.trim();
  if (condition === (schedule.finish_condition || "")) return;
  return patchSchedule(schedule, { finish_condition: condition });
}

/* Nor the model. Provider, model and effort travel together, since an effort
   belongs to a model and a model to a provider. */
export function setScheduleModel(schedule, provider, model, effort, accountID) {
  const account = accountID === undefined ? schedule.account_id || 0 : accountID;
  if (
    provider === schedule.provider &&
    account === (schedule.account_id || 0) &&
    model === schedule.model &&
    effort === (schedule.effort || "")
  ) {
    return;
  }
  return patchSchedule(schedule, { provider, account_id: account, model, effort });
}

/* Nor the mode its runs open with. See specs/101-modes.md. */
export function setScheduleMode(schedule, modeID) {
  if (modeID === (schedule.mode_id || 0)) return;
  return patchSchedule(schedule, { mode_id: modeID });
}

/* Neither is the clock: a schedule can be moved from every 15 minutes to
   every morning without being made again. Changing the form re-anchors on the
   server, so one switched to weekly today runs on today's weekday. */
export function setScheduleFrequency(schedule, form) {
  const body = scheduleRecurrence(form);
  if (body.every === "weekdays" && !body.weekday_mask) return;
  if (
    body.every === schedule.every &&
    body.interval_minutes === schedule.interval_minutes &&
    body.at_minute === schedule.at_minute &&
    body.day_interval === (schedule.day_interval || 1) &&
    body.weekday_mask === (schedule.weekday_mask || 0)
  ) {
    return;
  }
  return patchSchedule(schedule, body);
}

export function renameSchedule(schedule, title) {
  title = title.trim();
  if (!title || title === schedule.title) return;
  return patchSchedule(schedule, { title });
}

/* Only a paused schedule can be archived: one that was hidden while it kept
   starting sessions is the one state nothing here would explain. Archiving
   pauses on the server too, so a restored schedule comes back paused. */
export async function setScheduleArchived(schedule, archived) {
  const updated = await patchSchedule(schedule, { done: archived });
  if (archived && updated) closeTab("schedule:" + schedule.id, false);
  return updated;
}

export async function removeSchedule(schedule) {
  try {
    await api("DELETE", "/api/schedules/" + schedule.id);
    closeTab("schedule:" + schedule.id, false);
    await Promise.all([refreshProjects(), refreshSchedules()]).catch(() => {});
    reloadProjects();
  } catch (e) {
    fail(e);
  }
}

/* reorderSchedules records the sidebar order, as the session lists do. */
export async function reorderSchedules(projectID, ids) {
  try {
    await api("POST", `/api/projects/${projectID}/schedules/order`, { ids });
    await refreshProjects();
  } catch (e) {
    fail(e);
    refreshProjects().catch(() => {});
  }
}

/* -------------------------------------------------------------- sessions */

export async function refreshSessions() {
  const params = new URLSearchParams({ window: S.window, include_done: "false" });
  if (S.query.trim()) params.set("q", S.query.trim());
  S.sessions = await api("GET", "/api/sessions?" + params);
  syncSessionTabs();
}

/* setWindow moves how far back the list reaches and remembers it, so the
   next launch opens on the same reach rather than back on the default. */
export function setWindow(value) {
  if (value === S.window || !TASK_WINDOWS.some((w) => w.value === value)) return;
  S.window = value;
  persist(WINDOW_KEY, value);
  refreshSessions().catch(() => {});
  refreshSchedules().catch(() => {});
}

/* Open tasks page locally; the visible archive requests the new page size. */
export function setTaskPageSize(size) {
  if (size === S.taskPageSize || !TASK_PAGE_SIZES.includes(size)) return;
  S.taskPageSize = size;
  persist(TASK_PAGE_KEY, size);
}

function loadTaskPageSize() {
  try {
    const saved = Number(storage.getItem(TASK_PAGE_KEY));
    if (TASK_PAGE_SIZES.includes(saved)) S.taskPageSize = saved;
  } catch {
    /* keep the default */
  }
}

/* A window the app no longer offers is dropped rather than sent on, since an
   unknown one is a 400 and an empty Sessions tab. */
function loadWindow() {
  try {
    const saved = storage.getItem(WINDOW_KEY);
    if (TASK_WINDOWS.some((w) => w.value === saved)) S.window = saved;
  } catch {
    /* keep the default */
  }
}

/* The first prompt names a session on the server, so the tab strip takes its
   label from the list rather than guessing at the title rule. */
function syncSessionTabs() {
  for (const tab of S.tabs) {
    if (tab.kind !== "session") continue;
    const fresh = S.sessions.find((s) => s.id === tab.sessionID);
    if (!fresh) continue;
    tab.detail.session = { ...tab.detail.session, ...fresh };
    tab.label = tabLabel(fresh);
  }
}

function tabLabel(session) {
  return session.title?.trim() || "New task";
}

/* New tasks inherit the newest task in their project. Storage preserves its
   choice across reloads and after it leaves the active task list. */
export function loadLastUsed() {
  try {
    S.lastUsed = JSON.parse(storage.getItem(LAST_USED_KEY));
  } catch {
    S.lastUsed = null;
  }
}

function rememberUsed(sess) {
  const previous = S.lastUsed?.[sess.project_id];
  if (previous && previous.created_at > sess.created_at) return;
  S.lastUsed = {
    ...S.lastUsed,
    [sess.project_id]: {
      created_at: sess.created_at,
      provider: sess.provider,
      account_id: sess.account_id || 0,
      model: sess.model,
      effort: sess.effort || "",
      permission: sess.permission,
    },
  };
  try {
    storage.setItem(LAST_USED_KEY, JSON.stringify(S.lastUsed));
  } catch {
    /* private mode, a full quota — not worth failing a session over */
  }
}

/* sessionDefaults skips any choice that no longer works — a CLI uninstalled,
   a model retired — rather than starting a session that cannot run. */
async function sessionDefaults(projectID) {
  const [recent] = await api("GET", `/api/sessions?window=all&project_id=${projectID}&include_done=true&newest=true&limit=1`);
  const saved = S.lastUsed?.[projectID];
  const latest = recent && (!saved || recent.created_at >= saved.created_at) ? recent : saved;
  for (const c of [latest, recent, S.stars[0]]) {
    if (!c) continue;
    const p = providerOf(c.provider);
    if (!isModelChoiceEnabled(c.provider, c.account_id, c.model)) continue;
    return {
      provider: p.name,
      account_id: accountOf(p.name, c.account_id) ? (c.account_id || 0) : defaultAccountOf(p.name),
      model: c.model,
      effort: c.effort || "",
      permission: c.permission || "workspace",
    };
  }
  const p = S.providers.find((x) => x.available && x.models.length && (!x.multi_account || x.accounts?.some((a) => a.signed_in)));
  if (!p) return null;
  return { provider: p.name, account_id: defaultAccountOf(p.name), model: p.models[0].id, effort: "", permission: "workspace" };
}

/* blankSession is an untouched conversation of the project: nothing said,
   nothing queued, nothing typed. A single letter in the box makes one worth
   keeping. The one in front is preferred, then any other tab of the project,
   so which conversation happens to be selected does not decide this. */
function blankSession(projectID) {
  const blank = (t) =>
    t.kind === "session" &&
    projectOfTab(t) === projectID &&
    !t.detail.session.title &&
    !t.detail.messages.length &&
    !t.detail.queued.length &&
    !(t.detail.pendingQueued || []).length &&
    !t.draft.trim();
  const owner = S.owner;
  if (owner && blank(owner)) return owner;
  return S.tabs.find(blank) || null;
}

/* blankSessionID is the same search over the project's conversations with no
   tab open. The first prompt names a session, sent or queued, so an untitled
   one is still empty and has no draft to lose: reopening it is what starting
   a session would produce anyway. The newest comes first, and a list that
   fails to load is not worth reporting — a new session is still correct. */
async function blankSessionID(projectID) {
  const open = new Set(S.tabs.filter((t) => t.kind === "session").map((t) => t.sessionID));
  try {
    const free = (await projectSessions(projectID))
      .filter((s) => !s.title && !s.queue_count && !open.has(s.id) && !S.drafts[s.id]);
    return free.reduce((best, s) => (!best || s.created_at > best.created_at ? s : best), null)?.id || "";
  } catch {
    return "";
  }
}

/* A project page is the leading context slot, so starting a session replaces
   it without disturbing independent file tabs.

   An untouched conversation is already what this would produce, so every way
   in — the chord, the strip's +, the page's button — stops at one of those
   rather than leaving a trail of empty tabs, open in a tab or not. It comes
   to the front with the cursor in the box, which is what was being asked
   for. */
export async function startTask(project) {
  let cfg;
  try {
    await providersReady;
    cfg = await sessionDefaults(project.id);
  } catch (e) {
    return fail(e);
  }
  /* The prompt bar's focus watcher only sees a request made after it mounts,
     and coming from a project page mounts it with this very switch, so the
     cursor is asked for once the switch has been drawn. */
  const reuse = async (tabID) => {
    selectTab(tabID);
    if (cfg) await setModel(cfg.provider, cfg.model, cfg.effort, cfg.account_id);
    // Unlike the model, a mode is not carried over: a new task opens in its
    // project's, wherever the reused one was left. See specs/101-modes.md.
    await setTaskMode(0);
    await nextTick();
    focusPrompt();
  };
  const blank = blankSession(project.id);
  if (blank) return reuse(blank.id);
  const reusable = await blankSessionID(project.id);
  if (reusable) {
    await openTask(reusable);
    return reuse("session:" + reusable);
  }
  if (!cfg) return fail(new Error("No agent provider is ready. Open Settings → Providers to connect a subscription or API key."));
  try {
    const sess = await api("POST", "/api/sessions", { project_id: project.id, ...cfg });
    await Promise.all([refreshProjects(), refreshSessions()]);
    await openTask(sess.id);
    focusPrompt();
    reloadProjects();
  } catch (e) {
    fail(e);
  }
}

/* startCurrentTask is the keyboard and command-palette version of the
   project page's New task button. A session, project, or file tab all
   identify their owning project. */
export async function startCurrentTask() {
  await startupReady;
  // Nothing selected and no project of the user's own is a first launch
  // rather than a failure: say which step comes before this one.
  if (!currentProjectID() && !defaultProjectID()) {
    return notice("No projects yet", "Add the folder you want to work in from the Projects panel, or take the Quick Start Tour in Settings → Help.");
  }
  const id = currentProjectID();
  const project = S.project?.project?.id === id
    ? S.project.project
    : projectByID(id);
  if (!project) return fail(new Error("Open a project or session first."));
  return startTask(project);
}

export async function openTask(id, silent = false) {
  const open = S.tabs.find((t) => t.id === "session:" + id);
  if (open) return setContextTab(open);
  const show = await loadTaskTab(id, silent);
  if (!show) return;
  show();
  await Promise.all([refreshProjects(), refreshSessions()]).catch(fail);
}

/* loadTaskTab reads the conversation and hands back what puts it on the
   strip, the same way loadProjectTab does. */
async function loadTaskTab(id, silent = false) {
  let detail;
  try {
    detail = await api("GET", "/api/sessions/" + id);
  } catch (e) {
    if (!silent) fail(e);
    return null;
  }
  return () => {
    rememberUsed(detail.session);
    setContextTab({
      id: "session:" + id,
      kind: "session",
      label: tabLabel(detail.session),
      sessionID: id,
      detail,
      pendingQueued: [],
      // Unsent text belongs to the conversation, not to the prompt bar, so it
      // survives every tab switch and only closing throws it away.
      draft: S.drafts[id] || "",
    });
  };
}

/* accountID is which subscription of that provider answers the next prompt.
   Left out, the server keeps the one the task has — or moves to the new
   provider's default when the provider itself changed. */
export async function setModel(provider, model, effort, accountID) {
  const tab = S.owner;
  if (tab?.kind !== "session") return;
  try {
    tab.detail.session = await api("PATCH", "/api/sessions/" + tab.sessionID, {
      provider,
      model,
      effort,
      ...(accountID === undefined ? {} : { account_id: accountID }),
    });
    rememberUsed(tab.detail.session);
  } catch (e) {
    fail(e);
  }
}

export async function setTaskPermission(permission) {
  const tab = S.owner;
  if (tab?.kind !== "session") return;
  tab.detail.session = await api("PATCH", `/api/sessions/${tab.sessionID}`, { permission });
  rememberUsed(tab.detail.session);
}

/* renameTask retitles a session. The same session shows in the sidebar, in
   its project's view and on the tab strip, so every list is re-read; the tab
   label is set here too, because a session outside the sidebar's window is
   not in the list that would otherwise carry the new name back. */
export async function renameTask(session, title) {
  title = title.trim();
  if (!title || title === session.title) return;
  try {
    const updated = await api("PATCH", "/api/sessions/" + session.id, { title });
    const tab = S.tabs.find((t) => t.kind === "session" && t.sessionID === session.id);
    if (tab) {
      tab.detail.session = updated;
      tab.label = tabLabel(updated);
    }
    await Promise.all([refreshProjects(), refreshSessions()]);
    reloadProjects();
  } catch (e) {
    fail(e);
  }
}

/* The mark shows on the row at once; the lists refresh behind it so the
   archived list moves a newly flagged task to its top. */
export async function setTaskFlag(session, flag) {
  const previous = session.flag || "";
  session.flag = flag;
  try {
    const updated = await api("PATCH", "/api/sessions/" + session.id, { flag });
    const tab = S.tabs.find((t) => t.kind === "session" && t.sessionID === session.id);
    if (tab) tab.detail.session = updated;
    await Promise.all([refreshProjects(), refreshSessions()]);
    reloadProjects();
  } catch (e) {
    session.flag = previous;
    fail(e);
  }
}

/* A session with no history, queued work, or local draft has nothing to keep,
   even if renamed. Check its detail when archiving from a project-list row. */
async function shouldDeleteBlankSession(session, tab) {
  if (tab?.detail?.pendingQueued?.length) return false;
  if ((tab?.draft ?? S.drafts[session.id] ?? "").trim()) return false;
  if (tab && unsavedUnder(tab.id).length) return false;
  const detail = tab?.detail || await api("GET", "/api/sessions/" + session.id);
  return !detail.messages.length &&
    !detail.turns.length &&
    !detail.queued.length &&
    !detail.running;
}
/* setTaskArchived removes a session from project views and closes its tab.
   Archived sessions remain restorable; an empty task is
   deleted instead. */
export async function setTaskArchived(session, archived) {
  try {
    const tab = S.tabs.find((t) => t.kind === "session" && t.sessionID === session.id);
    const deleted = archived && await shouldDeleteBlankSession(session, tab);
    const updated = deleted
      ? await api("DELETE", "/api/sessions/" + session.id)
      : await api("PATCH", "/api/sessions/" + session.id, { done: archived });
    const dependents = tab ? S.tabs.filter((t) => t.owner === tab.id) : [];
    if (archived) {
      delete S.drafts[session.id];
      taskRepositories.delete(session.id);
    }
    if (tab && !deleted) tab.detail.session = updated;
    await Promise.all([refreshProjects(), refreshSessions()]);
    reloadProjects();
    if (archived && tab) {
      await closeTab(tab.id, false);
      if (!deleted && !S.tabs.some((open) => open.id === tab.id)) {
        rememberClosedTab(projectOfTab(tab), tab, dependents, true);
      }
    }
    return updated;
  } catch (e) {
    fail(e);
  }
}

export function isArchived(session) {
  return !!session?.done_at;
}

/* removeTask permanently deletes a task and its history, once the Tasks tab's
   own confirmation has been answered. Unlike archiving there is no restore,
   so its tab and any files opened from it close unsaved rather than asking a
   second time — the confirmation already given is the one gate, the same
   rule a deleted project's tabs follow (detachProject). */
export async function removeTask(session) {
  try {
    await api("DELETE", "/api/sessions/" + session.id);
    delete S.drafts[session.id];
    taskRepositories.delete(session.id);
    const tab = S.tabs.find((t) => t.kind === "session" && t.sessionID === session.id);
    if (tab) closeTab(tab.id, false, true);
    await Promise.all([refreshProjects(), refreshSessions()]);
    reloadProjects();
  } catch (e) {
    fail(e);
  }
}

/* A drop updates the list before saving its order. If the server refuses,
   re-read the project to restore the saved order. */
export async function reorderTasks(tab, ids) {
  syncProjectSessionOrder(tab.projectID, ids);
  try {
    await api("POST", `/api/projects/${tab.projectID}/sessions/order`, { ids });
    await refreshProjects();
  } catch (e) {
    fail(e);
    reloadProjectTab(tab);
  }
}

/* The sidebar has the same project session order as the centre project view,
   but owns a different array. It can therefore use the same endpoint without
   coupling a sidebar drag to an open project tab. */
export async function reorderSidebarTasks(project, ids) {
  syncProjectSessionOrder(project.id, ids);
  try {
    await api("POST", `/api/projects/${project.id}/sessions/order`, { ids });
    await refreshProjects();
  } catch (e) {
    fail(e);
    refreshProjects().catch(() => {});
  }
}

/* ------------------------------------------------------------------ files */

/* A file tab shows the file, its diff, or — for CSV, markdown, HTML, SVG, images
   and fonts — what it renders as, and opens in whichever was read last: looking
   at one diff usually means the next changed file wants a diff too. Each view
   is fetched only when it is first asked for. An image has no text at all, so
   it carries neither the editor nor the text diff: its Diff is the two
   pictures, side by side.

   Editing lives on the tab, in `edited`: null until a key is pressed, so a
   file that has only been read carries nothing extra and switching tabs and
   coming back finds the edits where they were left. */
const FILE_MODES = ["edit", "diff", "preview", "hex"];
const PREVIEWABLE = /\.(md|markdown|html?|svg|csv|tsv)$/i;

/* The images the server will hand over as bytes — the same list, because a
   preview can only ask for what the raw endpoint agrees to send. An SVG is
   not among them: it is text, so it keeps its editor and its preview renders
   the tab rather than a URL. */
const IMAGE = /\.(png|jpe?g|gif|webp|avif|bmp|ico|apng)$/i;
const FONT = /\.(ttf|otf|woff2?)$/i;
// Not .ts or .mts: those are TypeScript far more often than MPEG streams.
const VIDEO = /\.(mp4|m4v|mov|webm|ogv|mkv|avi|mpe?g|wmv|flv|3gp|m2ts)$/i;
const AUDIO = /\.(mp3|wav|ogg|oga|opus|flac|m4a|aac|weba|aiff?|wma)$/i;
const PDF = /\.pdf$/i;

/* Every text file has a Preview, but only these render as something other
   than their own text — the ones a remembered Preview should open on. */
export function canPreview(path) {
  const name = String(path || "");
  return PREVIEWABLE.test(name) || isMedia(name);
}

/* An image has no text: nothing to edit, and a diff that is two pictures
   rather than two columns of lines. */
export function isImage(path) {
  return IMAGE.test(String(path || ""));
}

export function isFont(path) {
  return FONT.test(String(path || ""));
}

export function isVideo(path) {
  return VIDEO.test(String(path || ""));
}

// Sounds play in the video player, from the same endpoint.
export function isAudio(path) {
  return AUDIO.test(String(path || ""));
}

export function isPDF(path) {
  return PDF.test(String(path || ""));
}

/* These previews send bytes directly to the renderer. Hex is loaded separately;
   a line request still has no meaning in either view. */
export function isMedia(path) {
  return isImage(path) || isFont(path) || isVideo(path) || isAudio(path) || isPDF(path);
}

/* A path still absolute here is outside the project: resolveFileRef trims the
   project folder off the ones inside it. Such a file can be read and rendered
   and nothing more — git has no diff for what it does not track, and the
   server takes no write outside the project. */
export function isOutsideProject(path) {
  return String(path || "").startsWith("/");
}

/* rawURL is where a file's bytes are, for the views that render it instead of
   reading it. rev names a revision — the baseline side of a diff — in place
   of the working tree. */
export function rawURL(tab, rev = "") {
  const at = rev ? `&rev=${encodeURIComponent(rev)}` : "";
  return apiURL(`/api/projects/${tab.projectID}/raw?path=${encodeURIComponent(tab.path)}${at}`);
}

/* htmlPreviewToken opens one preview root for the scripts of a page shown
   in the app. A token dies with the server process, so each preview asks. */
export async function htmlPreviewToken(projectID, path) {
  const { root } = htmlPreviewRoot(path);
  return (await api("GET", `/api/projects/${projectID}/preview-token?root=${encodeURIComponent(root)}`)).token;
}

/* videoURL streams a video in ranges or, when convert is set, converted by
   ffmpeg from start seconds on. */
export function videoURL(tab, convert = false, start = 0) {
  const from = convert ? `&transcode=1&start=${start.toFixed(3)}` : "";
  return apiURL(`/api/projects/${tab.projectID}/video?path=${encodeURIComponent(tab.path)}${from}`);
}

export function isDirty(tab) {
  return tab?.kind === "file" && tab.edited !== null && tab.edited !== tab.content;
}

/* One click opens a file in the project's temporary tab, which the next file
   clicked takes over. Reading through a tree then leaves one tab behind
   rather than twenty. A double click pins the tab instead, and so does typing
   in it; a pinned tab is only closed by hand. The Tree prefers Edit, with
   Preview for media; Changes explicitly requests Diff, even for an open tab. */
/* side picks what Diff compares: "staged" is HEAD to the index, "unstaged"
   the index to the working tree, and nothing is HEAD to the working tree. */
export async function openFile(path, pin = false, mode = isMedia(path) ? "preview" : "edit", side = "", projectID = currentProjectID()) {
  await openFileIn(projectID, S.owner?.id || "", path, { pin, mode, side });
  const tab = S.tabs.find((t) => t.id === `file:${projectID}:${path}`);
  if (!tab) return;
  if (tab.side !== side) {
    tab.side = side;
    tab.diff = null;
    if (tab.mode === "diff") await loadFileTab(tab).catch(fail);
  }
  await setFileMode(tab, mode, false);
}

/* File search uses the same editor-first default as the Tree. */
export function openFileForEdit(path) {
  return openFile(path);
}

/* Markdown links resolve from the document's folder, or from the project
   root in a transcript. Copying the full path uses the project root and its
   native separator, even if the browser runs on another OS. */
export function resolveFileRef(path, basePath = "", fullPath = false) {
  const root = projectByID(currentProjectID())?.path || "";
  if (root && path.startsWith(root + "/")) path = path.slice(root.length + 1);
  else if (!path.startsWith("/") && basePath.includes("/")) path = basePath.slice(0, basePath.lastIndexOf("/") + 1) + path;
  if (path.startsWith("/")) return path;
  const parts = [];
  for (const part of path.split("/")) {
    if (!part || part === ".") continue;
    if (part === ".." && parts.length && parts.at(-1) !== "..") parts.pop();
    else parts.push(part);
  }
  if (!fullPath || !root) return parts.join("/");
  if (!parts.length) return root;
  const separator = root.startsWith("/") ? "/" : "\\";
  return root + (root.endsWith(separator) ? "" : separator) + parts.join(separator);
}

/* locateFileRef finds the file a link names, falling back as the spec says,
   and answers the project, the resolved path and its absolute folder. It
   throws when nothing is found. */
export async function locateFileRef(path, basePath = "", hints = []) {
  const projectID = currentProjectID();
  if (!projectID) throw new Error("No project is open.");
  const target = path;
  path = resolveFileRef(path, basePath) || ".";
  const folders = [...new Set(hints.map((hint) => resolveFileRef(hint, basePath) || "."))].slice(0, 100);
  folders.push(resolveFileRef(".", basePath) || ".");
  const query = new URLSearchParams({ path, locate: "1", target });
  // Keep link-heavy replies within the server's request-header limit.
  while (folders.length && encodeURIComponent(JSON.stringify(folders)).length > 2000) folders.pop();
  query.set("hints", JSON.stringify(folders));
  // A transcript link may name only a file the task's tool calls worked on.
  if (!basePath && S.detail?.session.id) query.set("session", S.detail.session.id);
  const info = await api("GET", `/api/projects/${projectID}/file-info?${query}`);
  return { projectID, path: info.path || path, dir: !!info.dir, folder: info.folder };
}

export async function openFileRef(path, line = 0, basePath = "", hints = [], { system, showInTree } = {}) {
  const ownerID = S.owner?.id || "";
  if (!currentProjectID()) return;
  try {
    const { projectID, dir, path: found, folder } = await locateFileRef(path, basePath, hints);
    path = found;
    if (showInTree && !isOutsideProject(path)) {
      await showInTree(path);
      if (dir) return;
    }
    if (dir || system) return openInSystem(system === "folder" ? folder : path, projectID);
    return openFileIn(projectID, ownerID, path, { line, pin: true });
  } catch (e) {
    fail(e);
  }
}

/* At most one temporary tab per project, because the strip is per project:
   the tab a click takes over is one the user can see. */
function tempFileIn(projectID) {
  return S.tabs.find((t) => t.kind === "file" && t.temp && projectOfTab(t) === projectID);
}

/* selectOpenFile brings a file already open to the front, pinning it when
   that is what the click asked for — never the other way round, so clicking
   a kept file's row does not make it temporary again. */
function selectOpenFile(tabID, pin, line = 0) {
  const open = S.tabs.find((t) => t.id === tabID);
  if (!open) return false;
  if (pin) open.temp = false;
  if (line) gotoLine(open, line);
  selectTab(tabID);
  return true;
}

/* goto is a request rather than state: the editor scrolls to the line and
   clears it, so the same reference clicked twice scrolls twice. A line only
   means anything in the editor, so a tab left on Diff or Preview is switched
   — without moving S.fileMode, which is the choice the user made and not one
   a link should make for them. A commit's file has no editor. */
async function gotoLine(tab, line) {
  if (tab.commit || tab.binary || isMedia(tab.path)) return;
  if (tab.mode !== "edit") {
    tab.mode = "edit";
    try {
      await loadFileTab(tab);
    } catch (e) {
      return fail(e);
    }
  }
  tab.goto = line;
}

/* openingMode is the fallback for file links: whichever was read last, mostly.
   A file opened at a line opens in the editor, the one view a line can be
   shown in. Preview is remembered like the other two, but a file that renders
   as nothing opens in the editor instead of on a blank pane — and an image,
   which has no editor at all, opens on its picture. */
function openingMode(path, line) {
  // Diff is not on offer for a file outside the project, so a strip left in
  // that view opens the next one in the view it does have.
  const remembered = isOutsideProject(path) && S.fileMode === "diff" ? "edit" : S.fileMode;
  if (isMedia(path)) return remembered === "diff" ? "diff" : "preview";
  if (line || (remembered === "preview" && !canPreview(path))) return "edit";
  return remembered;
}

/* openFileIn also rebuilds a saved tab, whose owner may be gone. A file
   belongs to the view it was opened from, but it belongs to its project even
   when nothing else in that project is open.

   commit names a revision when the tab is a file as one commit changed it.
   Such a tab shows its diff or a preview of the file as the commit left it —
   the working copy is a different thing from what was committed, and the
   commit itself cannot be edited — so it opens read-only in Diff. Its id carries the revision, so
   the same path can be open once per commit and once for the working tree. */
async function openFileIn(projectID, ownerID, path, opts = {}) {
  (await loadFileTabIn(projectID, ownerID, path, opts))?.();
}

/* loadFileTabIn reads the file and hands back what puts its tab on the strip,
   the same way loadProjectTab does — nothing, when the file cannot be read or
   is already open and was only brought to the front. */
async function loadFileTabIn(projectID, ownerID, path, opts = {}) {
  const { silent = false, commit = "", pin = false, line = 0, defer = false } = opts;
  if (!projectID) return null;
  const tabID = commit ? `file:${projectID}:${commit}:${path}` : `file:${projectID}:${path}`;
  // A worktree's file open in the strip it was looked at from comes along
  // once it is opened from another.
  const home = opts.home || (projectID === S.look ? currentProjectID() : 0);
  const open = S.tabs.find((t) => t.id === tabID);
  if (open && (open.home || 0) !== home) Object.assign(open, { home, owner: ownerID });
  if (selectOpenFile(tabID, pin, line)) return null;
  const tab = reactive({
    id: tabID,
    kind: "file",
    label: path.split("/").pop(),
    owner: ownerID,
    projectID,
    home,
    path,
    commit,
    side: commit ? "" : opts.side || "",
    // temp is the tab a click opens: the next file clicked takes it over,
    // until a double click or a keystroke pins it.
    temp: !pin,
    mode: commit ? "diff" : opts.mode || openingMode(path, line),
    // The line to scroll to once the editor has the text, cleared by it.
    goto: line,
    content: null,
    diff: null,
    edited: null,
    binary: false,
    partial: false,
    size: 0,
    version: "",
    // Truncated files and paths outside the project cannot be saved. Media
    // previews are read-only until their bytes are loaded in Hex.
    readOnly: !!commit || isMedia(path) || isOutsideProject(path),
    saving: false,
    loadError: "",
  });
  try {
    if (!defer) await loadFileTab(tab);
  } catch (e) {
    if (!silent) fail(e);
    return null;
  }
  return () => {
    // A double click is two clicks, so the second call can arrive while this
    // one is still fetching: whichever tab is open by now is the tab.
    if (selectOpenFile(tabID, pin, line)) return;
    // The owner is checked here rather than before the read: a restored strip
    // rebuilds in the saved order, so the view a file was opened from may
    // only have landed while the file itself was being fetched.
    if (!S.tabs.some((open) => open.id === tab.owner)) tab.owner = "";
    const previous = tab.temp ? tempFileIn(projectID) : null;
    if (previous) swapTab(previous.id, tab);
    else addTab(tab);
    if (defer) {
      loadFileTab(tab).catch((error) => {
        tab.loadError = error.message;
        tab.readOnly = true;
      });
    }
  };
}

/* loadFileTab fetches the view the tab is showing, once. The tab may not be
   open yet — a file that cannot be read opens no tab at all. */
async function loadFileTab(tab) {
  const id = tab.projectID;
  if (!id) return;
  const query = `path=${encodeURIComponent(tab.path)}`;
  if (tab.commit) {
    if (tab.mode === "preview") {
      if (tab.content !== null) return;
      if (isPDF(tab.path)) {
        tab.content = "";
        return;
      }
      // A file the commit deleted is previewed as its parent left it.
      const rev = /^deleted file mode /m.test(tab.diff || "") ? tab.commit + "^" : tab.commit;
      const f = await api("GET", `/api/projects/${id}/file?${query}&rev=${encodeURIComponent(rev)}`);
      if (f.binary) throw new Error(`${tab.path} is binary at ${tab.commit}: it has no preview.`);
      tab.partial = !!f.partial;
      tab.size = f.size;
      tab.content = f.content + (f.partial ? "\n\n… truncated" : "");
      return;
    }
    if (tab.diff !== null) return;
    const at = `hash=${encodeURIComponent(tab.commit)}`;
    tab.diff = (await api("GET", `/api/projects/${id}/commit/diff?${at}&${query}`)).diff || "";
    return;
  }
  if (tab.mode === "diff") {
    if (tab.diff !== null) return;
    const side = tab.side ? `&side=${tab.side}` : "";
    tab.diff = (await api("GET", `/api/projects/${id}/diff?${query}${side}`)).diff || "";
    return;
  }
  if (tab.content !== null && !(tab.mode === "hex" && !tab.binary)) return;
  if (isMedia(tab.path) && tab.mode !== "hex") {
    // The bytes go straight to the browser renderer. Reading a megabyte
    // of them into a string first would move it twice and display it never.
    tab.content = "";
    return;
  }
  const f = await api("GET", `/api/projects/${id}/file?${query}${tab.mode === "hex" ? "&format=hex" : ""}`);
  tab.binary = !!f.binary;
  tab.partial = !!f.partial;
  tab.size = f.size;
  tab.version = f.version || "";
  tab.readOnly = !!f.partial || isOutsideProject(tab.path);
  tab.content = f.binary ? f.hex || "" : f.content + (f.partial ? "\n\n… truncated" : "");
  if (f.binary) tab.mode = "hex";
}

/* refreshPreviewTabs redraws what an agent rewrote while it is on show: a
   report it regenerates updates in place. Only clean text tabs on Preview
   are re-read; an edit in progress is the user's, and media reads its bytes
   from the disk on its own. */
function refreshPreviewTabs(projectID) {
  for (const tab of S.tabs) {
    if (tab.kind !== "file" || tab.commit || tab.mode !== "preview" || tab.projectID !== projectID) continue;
    if (tab.content === null || tab.binary || tab.partial || isDirty(tab) || isMedia(tab.path)) continue;
    api("GET", `/api/projects/${projectID}/file?path=${encodeURIComponent(tab.path)}`).then((f) => {
      if (f.binary || f.partial || f.version === tab.version || isDirty(tab)) return;
      tab.version = f.version || "";
      tab.content = f.content;
      tab.edited = null;
    }).catch(() => {});
  }
}

/* imageSteps is what sits on either side of the previewed image in its folder,
   and null for any other view. The working tree is what the listing describes,
   so an image opened from a commit has no steps. */
const isPicture = (path) => isImage(path) || /\.svg$/i.test(path);
export const imageSteps = computed(() => {
  const tab = S.tab;
  if (tab?.kind !== "file" || tab.mode !== "preview" || tab.commit || !isPicture(tab.path)) return null;
  if (tab.projectID !== currentProjectID()) return null; // S.tree lists another folder
  return imageNeighbours(S.tree, tab.path, isPicture);
});

/* stepImage opens the previous (-1) or next (1) image, as a click on it in the
   Tree would: in the temporary tab, or the tab it already has. S.stepped tells
   the window to stay expanded and the Tree to move its selection along. */
let stepping = false;
export async function stepImage(by) {
  const path = by < 0 ? imageSteps.value?.prev : imageSteps.value?.next;
  if (!path || stepping) return;
  const { id: was, projectID, owner, path: from } = S.tab;
  const id = `file:${projectID}:${path}`;
  const open = S.tabs.find((t) => t.id === id);
  stepping = true;
  try {
    // Preview is set before the tab is shown: a view changed on screen
    // restores an expanded window.
    if (open) await setFileMode(open, "preview", false);
    const show = open ? () => selectOpenFile(id, false) : await loadFileTabIn(projectID, owner, path, { mode: "preview" });
    if (!show || S.activeTab !== was) return;
    S.stepped = { id, from, path };
    show();
  } finally {
    stepping = false;
  }
}

/* setFileMode switches one tab and remembers the choice for file links —
   but only once the switch has worked, so a view that cannot be fetched puts
   the tab back rather than leaving it on an empty pane. */
export async function setFileMode(tab, mode, remember = true) {
  if (mode === "edit" && tab?.binary) mode = "hex";
  if (tab?.kind !== "file" || tab.mode === mode || !FILE_MODES.includes(mode)) return;
  if (tab.commit && mode !== "diff" && mode !== "preview") return;
  if (mode === "edit" && isMedia(tab.path)) return;
  const previous = tab.mode;
  tab.mode = mode;
  try {
    await loadFileTab(tab);
  } catch (e) {
    tab.mode = previous;
    return fail(e);
  }
  // A commit's tab always opens on its diff, so its choice is not a habit.
  if (remember && mode !== "hex" && !tab.commit) {
    S.fileMode = mode;
    persist(FILE_MODE_KEY, mode);
  }
}

/* The two shapes of the same diff, on the same toggle, remembered the same
   way. Nothing is refetched: it is one parse of text already here. */
export function setDiffView(view) {
  if (view !== "unified" && view !== "split") return;
  S.diffView = view;
  persist(DIFF_VIEW_KEY, view);
}

export function setDiffContext(context) {
  if (context !== "changes" && context !== "full") return;
  S.diffContext = context;
  persist(DIFF_CONTEXT_KEY, context);
}

/* editFile compares against what was loaded rather than latching a flag, so
   typing something and taking it back leaves the tab clean again. */
export function editFile(tab, text) {
  if (tab?.kind !== "file" || tab.readOnly) return;
  tab.edited = text === tab.content ? null : text;
  // A file typed into is worth keeping, so the next file clicked opens its
  // own tab rather than taking this one's place. Taking the edit back does
  // not hand the tab over again.
  tab.temp = false;
}

/* saveFile writes the edits back and moves the tab's own baseline with them.
   The diff is dropped rather than patched: the working tree has changed, and
   git is the only thing that knows what it now says. */
export async function saveFile(tab) {
  if (!isDirty(tab) || tab.saving) return !isDirty(tab);
  const id = tab.projectID;
  if (!id) return false;
  const content = tab.edited;
  tab.saving = true;
  try {
    const body = tab.binary ? { hex: content, version: tab.version } : { content };
    const result = await api("PUT", `/api/projects/${id}/file?path=${encodeURIComponent(tab.path)}`, body);
    tab.version = result.version || "";
  } catch (e) {
    fail(e);
    return false;
  } finally {
    tab.saving = false;
  }
  // Only what was actually sent is now on disk: anything typed while the
  // request was in flight is still an edit.
  tab.content = content;
  if (tab.edited === content) tab.edited = null;
  tab.diff = null;
  if (tab.mode === "diff") await loadFileTab(tab).catch(fail);
  refreshChanged().catch(() => {});
  return true;
}

/* saveActiveFile is Ctrl+S, which belongs to whatever file is in front. */
export function saveActiveFile() {
  const tab = S.tab;
  if (tab?.kind === "file") return saveFile(tab);
}

/* unsavedUnder is a tab and everything that would close with it, narrowed to
   the files carrying edits — what the close dialog is about. */
function unsavedUnder(id, cascade = true) {
  return S.tabs.filter((t) => (t.id === id || (cascade && t.owner === id)) && isDirty(t));
}

/* resolveClosing answers the dialog. Saving that fails leaves it open, since
   the alternative is throwing the edits away on the user's behalf. */
export async function resolveClosing(action) {
  const pending = S.closing;
  if (!pending) return;
  if (action === "cancel") {
    S.closing = null;
    return selectTab(pending.tabs[0].id);
  }
  if (action === "save") {
    for (const tab of pending.tabs) if (!(await saveFile(tab))) return;
  } else {
    for (const tab of pending.tabs) tab.edited = null;
  }
  S.closing = null;
  await closeTab(pending.id, pending.remember, false, pending.cascade);
}

/* Not named `remember`: closeTab already takes a parameter by that name. */
function persist(key, value) {
  try {
    storage.setItem(key, value);
  } catch {
    /* private mode or a full quota only costs the remembered choice */
  }
}

function loadFileMode() {
  try {
    const mode = storage.getItem(FILE_MODE_KEY);
    // "file" is what the editor used to be called.
    if (mode === "diff" || mode === "preview") S.fileMode = mode;
    if (storage.getItem(DIFF_CONTEXT_KEY) === "full") S.diffContext = "full";
    if (storage.getItem(DIFF_VIEW_KEY) === "split") S.diffView = "split";
  } catch {
    /* keep the defaults */
  }
}

/* ---------------------------------------------------------- saved tabs */

/* Tabs contain live API data, so only save the small identifiers needed to
   rebuild them. This avoids restoring an old transcript over the server's
   current version after the app is relaunched. */
function savedTab(tab) {
  if (tab.kind === "project") return { id: tab.id, kind: tab.kind, projectID: tab.projectID };
  if (tab.kind === "schedule") {
    return { id: tab.id, kind: tab.kind, scheduleID: tab.scheduleID, projectID: tab.projectID };
  }
  if (tab.kind === "session") {
    return { id: tab.id, kind: tab.kind, sessionID: tab.sessionID, draft: tab.draft || "" };
  }
  if (tab.kind === "file") {
    return {
      id: tab.id,
      kind: tab.kind,
      owner: tab.owner,
      projectID: tab.projectID,
      home: tab.home || 0,
      path: tab.path,
      commit: tab.commit || "",
      side: tab.side || "",
      temp: !!tab.temp,
    };
  }
  return null;
}

/* A rebuilt file tab opens as it was saved, silently. Tabs saved before
   there was a temporary one have no flag, and a tab the user chose to keep is
   the safer reading of those. */
function restoreOpts(tab) {
  return { silent: true, commit: tab.commit || "", side: tab.side || "", home: tab.home || 0, pin: !tab.temp, defer: true };
}

let restoringTabs = false;
let initialized = false;

/* Debounced because an unsent prompt is saved with the tabs, and a keystroke
   is not worth a trip through JSON and storage. */
function writeOpenTabs() {
  if (restoringTabs) return;
  try {
    storage.setItem(
      OPEN_TABS_KEY,
      JSON.stringify({
        tabs: S.tabs.map(savedTab).filter(Boolean),
        // The drafts of conversations with no tab of their own; an open tab
        // carries its own.
        drafts: S.drafts,
        commitDrafts: S.commitDrafts,
        activeTab: S.activeTab,
        activeProjectID: S.activeProjectID,
      }),
    );
  } catch {
    /* private mode or a full quota just means tabs open fresh next time */
  }
}
const saveOpenTabs = debounce(writeOpenTabs, 300);

/* Restoring asks for every saved tab at once and rebuilds the strip from the
   answers, in the order the tabs were saved in. Their data is fetched anew,
   so missing projects and sessions are skipped; a file is restored against
   its own project, and keeps the view it was opened from only if that one
   came back too.

   The order the strip is rebuilt in matters — a project keeps one context
   tab, the last one wins, and a file follows its view — but nothing about the
   order it is *fetched* in does. Asking for a tab only once the one before it
   has answered was most of what a launch cost: a strip of eight was eight
   round trips deep before the first thing was on screen. */
async function restoreOpenTabs() {
  let saved;
  try {
    saved = JSON.parse(storage.getItem(OPEN_TABS_KEY));
  } catch {
    return;
  }
  if (!Array.isArray(saved?.tabs)) return;
  if (saved.drafts && typeof saved.drafts === "object") Object.assign(S.drafts, saved.drafts);
  if (saved.commitDrafts && typeof saved.commitDrafts === "object") {
    for (const [key, message] of Object.entries(saved.commitDrafts)) {
      if (typeof message === "string" && message) S.commitDrafts[key] = message;
    }
  }

  restoringTabs = true;
  try {
    const loaded = await Promise.all(saved.tabs.map(loadSavedTab));
    selectAutomatically(() => {
      for (const show of loaded) show?.();
      if (projectByID(saved.activeProjectID)) {
        S.activeProjectID = saved.activeProjectID;
      }
      if (S.tabs.some((tab) => tab.id === saved.activeTab)) selectTab(saved.activeTab);
    });
  } finally {
    restoringTabs = false;
    saveOpenTabs();
    // The strip is whole by now, so the stream is opened once for it rather
    // than reopened between every two tabs.
    resubscribe();
  }
}

/* loadSavedTab fetches one saved tab and hands back what puts it on the
   strip, or nothing when it cannot be rebuilt. */
function loadSavedTab(tab) {
  if (tab?.kind === "project" && tab.projectID) return loadProjectTab(tab.projectID, true);
  if (tab?.kind === "schedule" && tab.scheduleID) return loadScheduleTab(tab.scheduleID, true);
  if (tab?.kind === "file" && typeof tab.path === "string") {
    return loadFileTabIn(tab.projectID, tab.owner, tab.path, restoreOpts(tab));
  }
  if (tab?.kind === "session" && tab.sessionID) {
    return loadTaskTab(tab.sessionID, true).then((show) => {
      if (!show) return null;
      return () => {
        show();
        const open = S.tabs.find((candidate) => candidate.id === tab.id);
        if (open) open.draft = typeof tab.draft === "string" ? tab.draft : "";
      };
    });
  }
  return Promise.resolve(null);
}

watch(
  () => ({
    activeTab: S.activeTab,
    activeProjectID: S.activeProjectID,
    tabs: S.tabs.map(savedTab),
    commitDrafts: { ...S.commitDrafts },
  }),
  saveOpenTabs,
);

/* ------------------------------------------------------------- inspector */

/* The right-hand strip depends on what is open. The pane in use is kept when
   the new view also has it, so moving between tabs does not throw you back to
   the first one. */
function setInspectorPanes(panes) {
  S.inspector.panes = panes;
  if (!panes.includes(S.inspector.active)) S.inspector.active = panes[0];
}

export async function refreshInspector() {
  await refreshRepositories();
  await Promise.all([refreshChanged(), refreshLog(), refreshTree()]);
}

// A task can lose its context tab when another task opens in the same project.
const taskRepositories = new Map();
let projectRepository = "";
let repositoriesRead = 0;

function workspaceTaskID() {
  const tab = S.owner;
  return tab?.kind === "session" && !isArchived(tab.detail.session) ? tab.sessionID : "";
}

// A worktree looked at in passing leaves the task's own choice alone.
function rememberRepository(repo) {
  if (S.look) return;
  const taskID = workspaceTaskID();
  if (taskID) taskRepositories.set(taskID, repo);
  else projectRepository = repo;
}

function restoreRepository() {
  const preferred = S.look ? "." : taskRepositories.get(workspaceTaskID()) ?? projectRepository;
  const repo = S.repositories.includes(preferred) ? preferred : S.repositories[0] || "";
  if (repo) rememberRepository(repo);
  if (repo === S.repository) return false;
  setRepository(repo);
  return true;
}

async function refreshRepositories() {
  const read = ++repositoriesRead;
  const id = workspaceProjectID();
  if (!id) return;
  try {
    const repos = await api("GET", `/api/projects/${id}/repositories`);
    if (read !== repositoriesRead || workspaceProjectID() !== id) return;
    S.repositories = repos;
    restoreRepository();
  } catch {
    if (read === repositoriesRead && workspaceProjectID() === id) {
      S.repositories = [];
      setRepository("");
    }
  }
}

function setRepository(repo) {
  S.repository = repo;
  S.changed = [];
  S.log = EMPTY_LOG();
  S.logOpen = "";
  S.logFiles = {};
}

export function selectRepository(repo) {
  if (!S.repositories.includes(repo) || repo === S.repository) return;
  rememberRepository(repo);
  setRepository(repo);
  Promise.all([refreshChanged(), refreshLog()]).catch(fail);
}

/* A build can leave tens of thousands of files changed, and the watcher
   re-reads them after every burst. Like the Tree, one read is out at a time:
   asking meanwhile makes a single re-read after it. */
let changedLoad = null;
let changedStale = false;
export function refreshChanged() {
  if (changedLoad) {
    changedStale = true;
    return changedLoad;
  }
  changedLoad = (async () => {
    do {
      changedStale = false;
      await loadChanged();
    } while (changedStale);
  })().finally(() => (changedLoad = null));
  return changedLoad;
}

async function loadChanged() {
  const id = workspaceProjectID();
  const repo = S.repository;
  if (!id) return (S.changed = []);
  try {
    const changed = await api("GET", `/api/projects/${id}/changes?repo=${encodeURIComponent(repo)}`);
    // The watcher can fire this often, so a slow answer for the project we
    // just left must not replace the list of the one now in front.
    if (workspaceProjectID() === id && S.repository === repo) setUnlessSame("changed", changed);
  } catch {
    if (workspaceProjectID() === id && S.repository === repo) S.changed = [];
  }
}

/* Lists from Git are replaced, never edited, so they stay raw: no proxy per
   row, and an answer equal to what is shown re-renders nothing. */
function setUnlessSame(key, value) {
  if (JSON.stringify(S[key]) !== JSON.stringify(value)) S[key] = markRaw(value);
}

/* refreshLog reads the history of the branch the project is on. A folder that
   is not a repository answers with an empty log, so there is nothing to
   special-case here. */
export async function refreshLog() {
  const id = workspaceProjectID();
  const repo = S.repository;
  const graph = S.logGraph;
  if (!id) return (S.log = EMPTY_LOG());
  try {
    const log = await api("GET", `/api/projects/${id}/log?repo=${encodeURIComponent(repo)}&graph=${graph}`);
    // A slow request for the project we just left must not replace the log of
    // the one now in front.
    if (workspaceProjectID() === id && S.repository === repo && S.logGraph === graph) setUnlessSame("log", log);
  } catch {
    if (workspaceProjectID() === id && S.repository === repo && S.logGraph === graph) S.log = EMPTY_LOG();
  }
}

const EMPTY_LOG = () => ({ branch: "", head: "", commits: [], branches: [] });

/* toggleCommit expands one row into the files it touched. The list is fetched
   once per commit: history does not change under us, so a row reopened later
   costs nothing. */
export async function toggleCommit(hash) {
  if (S.logOpen === hash) {
    S.logOpen = "";
    return;
  }
  S.logOpen = hash;
  const repo = S.repository;
  if (S.logFiles[hash]) return;
  const id = workspaceProjectID();
  if (!id) return;
  try {
    const detail = await api("GET", `/api/projects/${id}/commit?hash=${hash}&repo=${encodeURIComponent(repo)}`);
    if (workspaceProjectID() === id && S.repository === repo) S.logFiles[hash] = detail.files;
  } catch (e) {
    if (workspaceProjectID() !== id || S.repository !== repo) return;
    if (S.logOpen === hash) S.logOpen = "";
    fail(e);
  }
}

/* openCommitFile shows one file as that commit changed it. It opens the same
   kind of tab a working-tree diff does, fixed to the Diff view: there is
   nothing to edit in a commit that has already been made. */
export function openCommitFile(hash, path, pin = false) {
  return openFileIn(workspaceProjectID(), S.owner?.id || "", path, { commit: hash, pin });
}

/* One listing is read at a time. Asking while one is out — a build's burst of
   changes, a Tree action landing mid-refresh — makes one more read after it
   rather than a second listing racing the first, and every caller waits for
   the read that covers them. */
let treeLoad = null;
let treeStale = false;

export function refreshTree() {
  if (treeLoad) {
    treeStale = true;
    return treeLoad;
  }
  treeLoad = (async () => {
    do {
      treeStale = false;
      await loadTree();
    } while (treeStale);
  })().finally(() => (treeLoad = null));
  return treeLoad;
}

/* treeVersion names the listing the Tree holds. The server hashes what it
   lists, so a matching version means the Tree is already right, whichever
   project it was read for. Saving a file leaves the listing as it was, and
   then no 15 MB listing is sent, parsed and rebuilt again. */
let treeVersion = "";

async function loadTree() {
  const id = currentProjectID();
  if (!id) return clearTree();
  try {
    const since = treeVersion ? `?since=${encodeURIComponent(treeVersion)}` : "";
    const {
      files = [],
      ignored = [],
      dirs = [],
      truncated = false,
      version = "",
      unchanged = false,
    } = (await api("GET", `/api/projects/${id}/tree${since}`)) || {};
    // A slow request for the tab we just left must not replace the active
    // project's sidebar Tree.
    if (currentProjectID() !== id || unchanged) return;
    treeVersion = version;
    // The two lists arrive apart to identify ignored files;
    // the pane wants one listing, and `tree` being empty is what "No files."
    // is read from.
    // Raw: a listing can hold 200,000 paths, and the Tree and Go to file
    // read every one. Each read through a reactive proxy costs a lookup.
    S.tree = markRaw(ignored.length ? files.concat(ignored) : files);
    S.treeIgnored = markRaw(ignored);
    S.treeDirs = dirs;
    S.treeTruncated = truncated;
  } catch {
    if (currentProjectID() === id) clearTree();
  }
}

function clearTree() {
  treeVersion = "";
  S.tree = [];
  S.treeIgnored = [];
  S.treeDirs = [];
  S.treeTruncated = false;
}

/* ------------------------------------------------------------- worktrees */

/* A repository can be checked out in several folders. Looking at one only
   turns the right panel to it; working in one gives it a row in the sidebar,
   which is a project of its own to everything else here. See
   specs/104-worktrees.md. */

/* Read again whenever the project list is, which is whenever a turn starts or
   ends. A repository with one folder, as most have, costs no request. */
export const refreshWorktrees = debounce(async () => {
  const root = rootProject(S.projects, currentProjectID());
  if (!root?.worktree_count) return void (S.worktrees = []);
  try {
    const list = (await api("GET", `/api/projects/${root.id}/worktrees`)) || [];
    if (rootID(currentProjectID()) === root.id) S.worktrees = list.filter((w) => !w.missing);
  } catch {
    if (rootID(currentProjectID()) === root.id) S.worktrees = [];
  }
}, 100);

/* folderOf gives a listed worktree the project it is known by, opening it on
   first use. */
async function folderOf(worktree, projectID = currentProjectID()) {
  if (worktree.project_id) return worktree.project_id;
  const opened = await api("POST", `/api/projects/${projectID}/worktrees`, { path: worktree.path });
  await refreshProjects();
  return opened.project_id;
}

export async function lookAtWorktree(worktree) {
  try {
    const from = currentProjectID();
    const id = await folderOf(worktree);
    if (currentProjectID() === from) S.look = id === from ? 0 : id;
  } catch (e) {
    fail(e);
  }
}

/* Work here: a task there, which is what puts the worktree in the sidebar. */
export async function workInFolder(id) {
  const project = projectByID(id);
  if (!project) return;
  if (project.recent_sessions.length) await switchProject(id);
  else await startTask(project);
}

/* createWorktree makes one with a new branch. A task it was made for moves
   in; otherwise a new task opens there. */
export async function createWorktree({ projectID, sessionID }, fields) {
  const made = await api("POST", `/api/projects/${projectID}/worktrees`, fields);
  await refreshProjects();
  if (made.warning) fail(new Error(made.warning));
  if (sessionID) await moveTaskTo(sessionID, made.project_id);
  else await workInFolder(made.project_id);
}

/* removeWorktree answers how many uncommitted files stand in the way, or 0
   once the folder is gone. */
export async function removeWorktree(worktree, force) {
  const answer = await api("DELETE", `/api/projects/${currentProjectID()}/worktrees`, { path: worktree.path, force });
  if (answer?.confirmForce) return answer.changed;
  S.look = 0;
  await Promise.all([refreshProjects(), refreshLog()]);
  return 0;
}

/* moveTaskTo puts an idle task in another worktree of its project. Its
   conversation goes on from there; files stay where they are. */
export async function moveTaskTo(sessionID, projectID) {
  try {
    const session = await api("POST", `/api/projects/${projectID}/move-task`, { session_id: sessionID });
    const tab = S.tabs.find((t) => t.kind === "session" && t.sessionID === sessionID);
    if (tab) {
      takeSession(tab, session);
      syncMessages(tab, true);
    }
    await refreshProjects();
    S.collapsedWorktrees.delete(projectID);
    await openTask(sessionID);
    reloadProjects();
  } catch (e) {
    fail(e);
  }
}

export async function moveTaskToWorktree(sessionID, worktree, projectID) {
  try {
    await moveTaskTo(sessionID, await folderOf(worktree, projectID));
  } catch (e) {
    fail(e);
  }
}

/* The sidebar's "more worktrees" line: the branch list names them all. */
export async function showWorktrees(projectID) {
  if (rootID(S.activeProjectID) !== projectID) await switchProject(lastFolderOf(projectID));
  S.inspector.active = "logs";
  S.branchPicker = true;
}

/* Where a task could move: the folders of its repository besides its own.
   Those of a project not in front are only known once opened. */
export function moveTargets(projectID) {
  const root = rootProject(S.projects, projectID);
  if (!root?.worktree_count && !root?.worktrees?.length) return [];
  const listed = rootID(currentProjectID()) === root.id && S.worktrees.length
    ? S.worktrees.filter((w) => !w.external)
    : allProjects([root]).filter((p) => !p.missing).map((p) => ({ project_id: p.id, branch: p.branch, path: p.path }));
  return listed.filter((w) => w.project_id !== projectID);
}

/* takeSession replaces what a tab knows of its task. One that moved to
   another worktree takes its tab along: into that folder's context slot when
   it is in front, off the strip otherwise. The files opened from it belong
   to the folder it left. */
function takeSession(tab, session) {
  const from = projectOfTab(tab);
  tab.detail.session = session;
  if (projectOfTab(tab) === from) return;
  for (const other of S.tabs) if (other.owner === tab.id) other.owner = "";
  if (S.activeTab === tab.id) return setContextTab(tab);
  keepDraft(tab);
  S.tabs = S.tabs.filter((other) => other !== tab);
  resubscribe();
}

export async function dismissWorktreeOffer() {
  const tab = S.owner;
  if (tab?.kind !== "session") return;
  tab.detail.session.worktree_offer = "";
  await api("PATCH", "/api/sessions/" + tab.sessionID, { worktree_offer: "" }).catch(fail);
}

/* --------------------------------------------------------- editing files */

/* Shared project file operations. Each asks the server and then re-reads the
   listing rather than patching it: the watcher would refresh a beat later
   anyway, and doing it here is what puts the row on screen with the
   keystroke. Changed is re-read with it, because a file made or deleted is a
   change to the working tree like any other.

   Open tabs are kept in step by hand. A renamed file's tab follows it — a
   file tab's id carries its path, so the id moves too — and a deleted file's
   tab is closed outright: force, because there is nothing left to save, and
   without remembering it, because Ctrl+Shift+T could only fail on a file that
   is gone. Tabs showing a file at a commit are left alone; history did not
   move. */

export async function createEntry(parent, name, dir = false) {
  const id = currentProjectID();
  const path = joinPath(parent, name);
  if (!id || !path) return "";
  const made = await api("POST", `/api/projects/${id}/entry`, { path, dir });
  await refreshFiles();
  return made.path;
}

export async function renameEntry(path, name, id = currentProjectID()) {
  const to = joinPath(parentPath(path), name);
  if (!id || !to || to === path) return "";
  const moved = await api("POST", `/api/projects/${id}/entry/rename`, { path, to });
  for (const tab of fileTabsUnder(id, path)) {
    const was = tab.id;
    tab.path = moved.path + tab.path.slice(path.length);
    tab.label = tab.path.split("/").pop();
    tab.id = `file:${id}:${tab.path}`;
    if (S.activeTab === was) S.activeTab = tab.id;
    // The text is the same bytes it was, but a diff is against a path: the
    // move itself is part of the new one, so a tab on Diff re-reads it.
    if (tab.mode === "diff") {
      tab.diff = null;
      loadFileTab(tab).catch(fail);
    }
  }
  await refreshFiles();
  return moved.path;
}

export async function deleteEntry(path) {
  const id = currentProjectID();
  if (!id || !path) return;
  await api("DELETE", `/api/projects/${id}/entry?path=${encodeURIComponent(path)}`);
  for (const tab of fileTabsUnder(id, path)) await closeTab(tab.id, false, true, false);
  await refreshFiles();
}

/* Files dropped on the Tree from the desktop; see upload.js. The listing is
   re-read however the copy ended, since a stopped one has still copied what
   it got through. */
export async function copyDropped(projectID, parent, dropped, options) {
  try {
    await uploadDrop(projectID, parent, dropped, options);
  } finally {
    refreshFiles().catch(fail);
  }
}

export async function revertFile(path, projectID, repository) {
  try {
    const result = await api("POST", `/api/projects/${projectID}/revert?repo=${encodeURIComponent(repository)}`, { path });
    for (const affected of result.paths) {
      for (const tab of fileTabsUnder(projectID, affected)) await closeTab(tab.id, false, true, false);
    }
  } finally {
    // The dialog must finish when Git answers, even if a remote read stalls.
    refreshFiles().catch(fail);
  }
}

function refreshFiles() {
  return Promise.all([refreshTree(), refreshChanged()]);
}

/* A folder takes everything under it with it, so both the rename and the
   delete ask for the whole subtree rather than the one path. */
function fileTabsUnder(projectID, path) {
  return S.tabs.filter(
    (t) =>
      t.kind === "file" &&
      !t.commit &&
      t.projectID === projectID &&
      (t.path === path || t.path.startsWith(path + "/")),
  );
}

const parentPath = (path) => (path.includes("/") ? path.slice(0, path.lastIndexOf("/")) : "");

/* A name may be a path of its own — "sub/thing.go" — which is how a file is
   made in a folder that is not there yet, and how a rename moves one. The
   server cleans and bounds it. */
const joinPath = (parent, name) => [parent, name.trim()].filter(Boolean).join("/");

/* openInSystem hands a path to the machine agenttik runs on, which opens it
   the way a double click in a file manager would: a folder in the file
   browser, a file in whatever is registered for its type. An empty path is
   the project folder itself, which is what a sidebar project row asks for.
   The project is named rather than assumed, because the sidebar offers this
   on every row and not only on the one in front. */
export function openInSystem(path = "", projectID = currentProjectID()) {
  if (!projectID) return;
  return api("POST", `/api/projects/${projectID}/open`, { path }).catch(fail);
}

/* The panes follow the view in front. The Tree and repository list are
   shared across views in a project. */
watch(
  () => S.owner?.kind || "",
  (kind) =>
    setInspectorPanes(kind === "project" ? ["options", "changed", "logs"] : ["changed", "logs"]),
  { immediate: true },
);

/* A schedule tab has no right-hand panel at all: Changed and Commits describe
   a working tree, while a schedule is only a clock and its runs. */
export function hasInspector() {
  return S.owner?.kind !== "schedule";
}

// Looking at a worktree lasts until another task or project comes forward.
// Before the watch below, so that one sees both change at once.
watch([currentProjectID, workspaceTaskID], () => { S.look = 0; }, { flush: "sync" });

watch(
  [currentProjectID, workspaceTaskID, () => S.look],
  ([id, , look], [previousID, , previousLook]) => {
    if (id === previousID && look === previousLook) {
      if (restoreRepository()) Promise.all([refreshChanged(), refreshLog()]).catch(fail);
      return;
    }
    if (id !== previousID) {
      projectRepository = "";
      S.treeFilter = "";
      refreshWorktrees();
    }
    S.repositories = [];
    setRepository("");
    S.logFilter = "";
    refreshInspector().catch(fail);
  },
  { immediate: true },
);

/* ------------------------------------------------------------- streaming */

/* One connection carries every open tab. A browser holds only a handful of
   connections to one origin, so a stream per tab would stall the API as soon
   as a few conversations were open. */
let stream = null;
let streamURL = "";

function subscriptionURL() {
  const sessions = [...S.tabs.filter((t) => t.kind === "session").map((t) => t.sessionID), ...Object.keys(S.threads)];
  // Every project, not just the ones with a page open: the sidebar draws a
  // dot per task, and a task loses its tab as soon as another replaces it, so
  // the turn events that move its dot can only come from its project.
  const projects = allProjects(S.projects).map((p) => p.id);
  // The project in front is also the one whose folder the server watches for
  // us: only its files are on screen, so only its files are worth following.
  // A worktree being looked at is on screen beside it.
  const shown = [...new Set([currentProjectID(), S.look])].filter(Boolean).join(",");
  const params = new URLSearchParams();
  if (sessions.length) params.set("sessions", sessions.join(","));
  if (projects.length) params.set("projects", projects.join(","));
  if (shown) params.set("watch", shown);
  /* Opened even with nothing to name. Every stream also carries "a project was
     added", and a window showing no project yet — a fresh install, waiting on
     `agenttik --init` — is the one that most needs to hear it. */
  const query = String(params);
  return query ? "/api/stream?" + query : "/api/stream";
}

/* The stream also carries which project's folder the server should watch, so
   moving between projects reopens it. Opening and closing tabs is not enough
   on its own: two tabs can share a project, and switching between them opens
   no tab at all. Watching from here rather than beside refreshInspector keeps
   the stream's triggers together, and runs after `stream` exists. */
watch([currentProjectID, () => S.look], () => resubscribe());

/* resubscribe reopens the stream when the set of open tabs changes, and does
   nothing when it has not. */
function resubscribe() {
  // A strip being restored changes what the stream would carry once per tab
  // it rebuilds. It is opened once, after the last of them — see
  // restoreOpenTabs.
  if (restoringTabs) return;
  const url = subscriptionURL();
  if (url === streamURL) return;
  streamURL = url;
  if (stream) {
    stream.close();
    stream = null;
  }
  if (!url) return;
  const es = openEventStream(apiURL(url));
  stream = es;
  const refreshOnOpen = initialized;
  let opened = false;
  es.onopen = () => {
    // Opening a task changes the subscription. Commands can land in that
    // gap, so refresh its transcript after subscribing. Opening a tab already
    // refreshes the lists; only a network reconnect needs those again.
    if (refreshOnOpen || opened) {
      for (const tab of S.tabs) if (tab.kind === "session") syncMessages(tab, true);
      for (const thread of Object.values(S.threads)) if (thread.detail) syncMessages(thread, true);
    }
    // Every open, the first too: requests published while no stream was
    // listening — between two subscriptions, or across a dropped connection
    // — would otherwise never be drawn.
    loadApprovals();
    if (opened) {
      reloadLists();
      reloadProjects();
      if (S.orchestrator) loadOrchestratorConfig().catch(() => {});
    }
    opened = true;
  };
  es.onmessage = (e) => {
    let msg;
    try {
      msg = JSON.parse(e.data);
    } catch {
      return;
    }
    onEvent(msg);
  };
  es.onerror = () => {
    /* EventSource reconnects on its own */
  };
}

/* The start and end of a turn are published to the session's topic and to its
   project's, and this window is subscribed to both, so each arrives twice.
   A provider's done event precedes the persisted final done event, which
   carries stats, so each stage needs its own deduplication key. */
let lastTurnEvent = "";

function onEvent(msg) {
  taskSounds.onEvent(msg);
  // The working tree moved on disk: from a turn, an editor, or a git command
  // in a terminal. Either way what is on screen is now out of date.
  if (msg.event?.type === "files_changed") {
    if (msg.project_id === workspaceProjectID()) {
      refreshChanged();
      refreshLog();
    }
    if (msg.project_id === currentProjectID()) {
      // A folder too large to list is not followed: re-reading it is the
      // listing at its most expensive, and in a folder that size something
      // is always changing.
      if (!S.treeTruncated) refreshTree();
    }
    refreshPreviewTabs(msg.project_id);
    return;
  }
  // The CLI, orchestrator and other windows use the same project routes.
  if (msg.event?.type === "projects_changed") {
    refreshProjects().then(reloadProjects).catch(() => {});
    refreshSessions().catch(() => {});
    loadArchivedProjects().catch(() => {});
    if (S.hiddenProjectsLoaded) loadHiddenProjects().catch(() => {});
    if (S.orchestrator) loadOrchestratorConfig().catch(() => {});
    return;
  }
  if (msg.event?.type === "modes_changed") {
    loadModes().catch(() => {});
    return;
  }
  // A CLI's model list came back different from the one shown at launch.
  if (msg.event?.type === "providers_changed") {
    loadProviders().catch(() => {});
    return;
  }
  if (msg.event?.type === "session_changed") {
    const tab = S.tabs.find((t) => t.kind === "session" && t.sessionID === msg.session_id);
    if (!msg.session || isArchived(msg.session)) taskRepositories.delete(msg.session_id);
    if (msg.session) {
      if (tab) {
        takeSession(tab, { ...tab.detail.session, ...msg.session });
        tab.label = tabLabel(msg.session);
        syncMessages(tab, true);
      }
    } else {
      delete S.drafts[msg.session_id];
      if (tab) closeTab(tab.id, false, true);
    }
    reloadLists();
    reloadProjects();
    return;
  }
  // A schedule fired, skipped a run, or spent one. It names no schedule: the
  // views re-read what they are showing, as the file watcher's event does.
  if (msg.event?.type === "schedule_changed") return reloadSchedules();
  // A background request has named a task. The sidebar, the project lists and
  // the tab strip all draw that name; the tab is set from the event because a
  // task outside the sidebar's window is in neither list that would carry it.
  if (msg.event?.type === "session_titled") {
    const named = S.tabs.find((t) => t.kind === "session" && t.sessionID === msg.session_id);
    if (named && msg.session) {
      named.detail.session = { ...named.detail.session, ...msg.session };
      named.label = tabLabel(msg.session);
    }
    reloadLists();
    reloadProjects();
    return;
  }
  // A running turn's background tasks started or ended, or it began taking
  // prompts: the sidebar row says so (specs/083-background-tasks.md).
  if (msg.event?.type === "session_background") {
    backgroundProjects.add(msg.project_id);
    reloadBackgroundWork();
    return;
  }
  // A background request has written what an archived task came to. Only the
  // project's task list draws it, and only the archived half of it, so the
  // lists that hold open tasks are left alone. See specs/051-task-outcomes.md.
  if (msg.event?.type === "session_summarized") {
    reloadProjects();
    return;
  }
  // A tool call waits on the user, or stopped waiting. Both topics carry it,
  // so it arrives twice; keyed by id, the repeat changes nothing.
  if (msg.event?.type === "approval") {
    const tab = sessionTarget(msg.session_id);
    if (tab?.detail) drawStreamed(tab, msg);
    addApproval(msg.session_id, { ...msg.event.approval, turn_id: msg.turn_id });
    return;
  }
  if (msg.event?.type === "approval_resolved") {
    removeApproval(msg.session_id, msg.event.approval?.id);
    const tab = sessionTarget(msg.session_id);
    if (tab?.detail) drawStreamed(tab, msg);
    return;
  }
  // A turn that waits on background tasks ends one reply after another; only
  // its last done, which carries the stats, moves the turn.
  const turnMoved = msg.event?.type === "started" || (msg.event?.type === "done" && !!msg.stats);
  if (turnMoved) {
    const stage = msg.event.type === "done" && msg.stats ? "final" : "event";
    const seen = `${stage}:${msg.event.type}:${msg.session_id}:${msg.turn_id}`;
    if (seen === lastTurnEvent) return;
    lastTurnEvent = seen;
  }
  // A thread is read where it is drawn; it marks no task unread.
  const thread = isThread(msg.session_id);
  if (!thread && msg.event?.type === "done" && msg.stats) {
    S.unreadTasks[msg.session_id] = msg.turn_id;
    completedTasks[msg.session_id] = Math.max(completedTasks[msg.session_id] || 0, msg.turn_id);
    saveTaskAttention();
  } else if (!thread && msg.event?.type === "started") {
    delete S.unreadTasks[msg.session_id];
    completedTasks[msg.session_id] ??= 0;
    saveTaskAttention();
  }
  const tab = sessionTarget(msg.session_id);
  if (tab?.detail) onSessionEvent(tab, msg);
  // The parent's chip counts the thread's replies.
  if (thread && msg.event?.type === "done" && msg.stats) {
    const parent = sessionTarget(tab?.detail?.session.parent_id || threadParent(msg.session_id));
    if (parent?.detail) syncMessages(parent, true);
  }
  // A turn starting or ending anywhere in a project moves its totals, its
  // sidebar dot and the Sessions list, whether or not that session has a tab
  // open here. Most do not — one conversation per project is on screen at a
  // time — and theirs would otherwise sit at whatever the last full read said
  // for as long as the turn lasts.
  if (turnMoved) {
    reloadLists();
    reloadProjects();
  }
}

function onSessionEvent(tab, msg) {
  const ev = msg.event;
  // Between replies of a turn that waits on background tasks, until the agent
  // starts on something again.
  if (wakesAgent(ev)) tab.detail.waiting = false;
  drawStreamed(tab, msg);
  switch (ev.type) {
    case "started":
      // A prompt sent again unprocessed comes as stored: the row moves
      // instead of a bubble being drawn for it (specs/083-background-tasks.md).
      if (msg.message) takeFollowUp(tab.detail.messages, msg.message, msg.replaces);
      startLocal(tab, msg.prompt, msg.turn);
      if (msg.session) tab.detail.session = msg.session;
      // The session as the turn starts is what the turn runs on, whatever
      // the picker says later.
      tab.detail.running_choice = msg.session ? choiceOf(msg.session) : null;
      if (!msg.message) takeQueued(tab, msg.prompt);
      tab.detail.accepts_prompts = tab.detail.waiting = false;
      tab.detail.pending_follow_ups = [];
      break;
    case "follow_up":
      tab.detail.pending_follow_ups = (tab.detail.pending_follow_ups || [])
        .filter((id) => id !== msg.replaces && id !== msg.message?.id);
      // The agent can start on a prompt before Send now's answer arrives,
      // and that answer must not add it back as still waiting.
      tab.takenFollowUps ??= new Set();
      for (const id of [msg.replaces, msg.message?.id]) if (id) tab.takenFollowUps.add(id);
      break;
    case "usage":
      // Codex also sends cumulative totals for the active turn. Keep them
      // separate until the finished server stats arrive.
      if (ev.usage?.context_tokens) tab.detail.stats.context_tokens = ev.usage.context_tokens;
      if (ev.usage?.context_window) tab.detail.stats.context_window = ev.usage.context_window;
      if (ev.usage?.usage_breakdown) tab.detail.liveUsage = ev.usage;
      break;
    case "limits":
      // The provider named its own allowance mid-turn, so the bars move now
      // rather than after the next reload. It names one bucket and not the
      // whole allowance, so the reading updates that bar by id and leaves the
      // other windows standing.
      if (ev.limits?.length) {
        const key = limitsKey(tab.detail.session.provider, tab.detail.session.account_id);
        const known = S.subscriptionLimits[key] || [];
        const fresh = ev.limits.map((limit) => ({ ...limit, reported_at: Date.now() }));
        S.subscriptionLimits[key] = [
          ...known.map((limit) => fresh.find((f) => f.limit_id === limit.limit_id) || limit),
          ...fresh.filter((f) => !known.some((limit) => limit.limit_id === f.limit_id)),
        ];
      }
      break;
    case "background":
      // Its first background task lets the prompt bar send into the turn,
      // while the agent goes on replying.
      if (msg.accepts_prompts) tab.detail.accepts_prompts = true;
      break;
    case "done":
      // A reply that leaves the turn open lets the prompt bar send into it.
      tab.detail.accepts_prompts = tab.detail.waiting = !msg.stats && !!msg.accepts_prompts;
      if (msg.stats) {
        tab.detail.stats = msg.stats;
        tab.detail.liveUsage = null;
        tab.detail.running = false;
        // Prose and tools grown from the stream have no message ids, and
        // editing a prompt needs one. Re-reading at the end of a turn is what
        // reconciles anything the stream and the store disagree about.
        syncMessages(tab);
        if (tab.id === S.owner?.id) {
          refreshChanged();
          // A turn that commits has changed the history as well as the tree.
          refreshLog();
        }
        refreshSubscriptionLimits(tab.detail.session.provider, tab.detail.session.account_id).catch(() => {});
      }
      break;
  }
}

/* push hands back the bubble it added, so a caller that put one up before the
   server agreed can take that exact one out again. */
function push(tab, role, content) {
  const message = { role, content, created_at: Date.now() };
  tab.detail.messages.push(message);
  return message;
}

/* drawStreamed draws an event as it arrives, a read out or not, and keeps it
   for that read to draw again if it replaces the transcript. A delta past a
   hole -- the stream was dropped or replaced meanwhile -- needs a read. */
function drawStreamed(tab, msg) {
  const drawn = drawLive(tab.detail, msg);
  if (!drawn && !tab.streamed) syncMessages(tab, true);
  tab.streamed?.push(msg);
}

function endLive(tab) {
  endLiveRow(tab.detail.messages);
}

/* takeQueued drops the waiting prompt a turn has just claimed, so its text
   moves from the queued bubble to the transcript rather than sitting in both.

   A session's queue is drained oldest first, so the first row with that text
   is the one that started. A prompt typed twice can pick the wrong row; the
   end of the turn re-reads the queue anyway. */
function takeQueued(tab, prompt) {
  const queued = tab.detail.queued || [];
  const pending = tab.detail.pendingQueued || [];
  let list = queued;
  let at = queued.findIndex((q) => q.prompt === prompt);
  if (at < 0) {
    list = pending;
    at = pending.findIndex((q) => q.prompt === prompt);
  }
  if (at < 0) return;
  list.splice(at, 1);
  tab.detail.session.queue_count = queued.length + pending.length;
}

/* ---------------------------------------------------------------- prompt */

function startLocal(tab, prompt, turn) {
  if (turn && !tab.detail.turns.some((current) => current.id === turn.id)) tab.detail.turns.push(turn);
  if (prompt && tab.detail.messages.at(-1)?.content !== prompt) push(tab, "user", prompt);
  tab.detail.liveUsage = null;
  tab.detail.running = true;
}

/* syncMessages replaces a tab's transcript with the stored one. Streamed
   messages are built locally and carry no ids; the stored rows do, which is
   what makes a prompt editable. A running turn's reply comes as far as it has
   streamed, so a read also repairs prose the stream lost. */
async function syncMessages(tab, preserveLive = false) {
  const read = (tab.messagesRead || 0) + 1;
  tab.messagesRead = read;
  tab.streamed ??= [];
  let missing = false;
  const lastTurn = tab.detail.turns.at(-1)?.id;
  try {
    const detail = await api("GET", "/api/sessions/" + tab.sessionID);
    // The tab can have been closed, or a new turn started, while we waited.
    if (read !== tab.messagesRead || lastTurn !== tab.detail.turns.at(-1)?.id || !isOpen(tab)) return;
    tab.detail.queued = detail.queued;
    tab.detail.threads = detail.threads;
    tab.detail.origin = detail.origin;
    // Queue edits can arrive while an assistant reply is still streaming,
    // with thinking the store never holds. Keep the local copy only while the
    // same turn runs remotely and it has all the prose the read has; a
    // reconnect may have missed a start, a completion or part of the reply.
    // Between replies everything is stored, and rows may have been removed.
    const keepLive = preserveLive && tab.detail.running && detail.running && !tab.detail.waiting &&
      lastTurn === detail.turns.at(-1)?.id && coversRead(tab.detail.prose, detail.prose);
    tab.detail.session.queue_count = detail.session.queue_count;
    // A turn that ended on a provider being away leaves its prompt queued and
    // the task waiting, so the status comes back with the queue that explains
    // it. See specs/045-provider-outage-retry.md.
    tab.detail.session.status = detail.session.status;
    tab.detail.session.worktree_offer = detail.session.worktree_offer;
    tab.detail.running = detail.running;
    // What streamed while the read was out is newer than its answer.
    if (tab.detail.accepts_prompts !== detail.accepts_prompts || !tab.streamed?.length) {
      tab.detail.accepts_prompts = detail.accepts_prompts;
      tab.detail.waiting = detail.waiting;
    }
    tab.detail.pending_follow_ups = detail.pending_follow_ups || [];
    tab.detail.running_choice = detail.running_choice || null;
    if (!keepLive) replaceTranscript(tab.detail, detail, tab.streamed);
    missing = missesProse(tab.detail.prose, tab.streamed);
    if (keepLive) return;
    tab.detail.turns = detail.turns;
    tab.detail.outputs = detail.outputs;
    if (!detail.running) {
      tab.detail.stats = detail.stats;
      tab.detail.liveUsage = null;
    }
  } catch {
    /* the transcript on screen is still the one the stream produced */
  } finally {
    // An older read leaves this to the latest one.
    if (read === tab.messagesRead) {
      tab.streamed = null;
      // The hole came after this read was answered.
      if (missing) syncMessages(tab, true);
    }
  }
}

/* editMessage rewrites one of your own prompts and continues from there: the
   transcript is truncated at that message and the new text is sent as a turn.

   Two things it does not do, both of which the UI says out loud. The agent is
   not rewound — continuity is the provider's own session id and neither CLI
   can truncate its history, so it still remembers the exchange that left the
   transcript and reads the edit as "I meant this instead". And nothing on disk
   is reverted: the files are whatever the earlier turns left behind. */
export async function editMessage(message, prompt, enqueue = false) {
  const tab = S.owner;
  if (tab?.kind !== "session" || !message?.id) return false;
  prompt = prompt.trim();
  if (!prompt) return false;
  try {
    await api(
      "POST",
      `/api/sessions/${tab.sessionID}/messages/${message.id}/edit`,
      { prompt, enqueue },
    );
    // Either action may already have started or finished a turn. Re-read the
    // stored transcript and running state instead of erasing streamed events
    // or marking a completed turn running again after the POST returns.
    await syncMessages(tab);
    refreshSessions();
    refreshProjects();
    return true;
  } catch (e) {
    fail(e);
    return false;
  }
}

/* copyText is every copy button and menu item. A refusal should say so rather
   than look like nothing happened. */
export async function copyText(text) {
  try {
    await writeClipboard(String(text ?? ""), navigator.clipboard, document);
    return true;
  } catch (e) {
    fail(e);
    return false;
  }
}

/* openExternal hands a URL to the machine's own browser. A browser tab
   follows the link by itself, so this only has to step in for the desktop
   window, whose webview opens nothing at all for target="_blank". Wails'
   runtime is both the way to do it there and the way to tell the two apart:
   it is injected into the window's own page and into no other. Answers
   whether it took the click. */
export function openExternal(url) {
  if (!window.runtime?.BrowserOpenURL) return false;
  window.runtime.BrowserOpenURL(url);
  return true;
}

/* claimProjectPrompt is the client half of the rule the runner applies: a
   conversation accepting its first prompt — sent or queued — opens with the
   project's standing prompt in front of it. The text is already here, so the
   chip that says so goes up on the keypress with the bubble rather than a
   round trip later. The server writes the same copy and sends it back on the
   started event, which is what reconciles a disagreement.

   Nothing said, nothing waiting to be said, and nothing run: the same three
   disqualifications, in the terms the client has them. It reports whether it
   claimed, so a refused prompt can take the chip back with its bubble. */
function claimProjectPrompt(tab) {
  const session = tab.detail.session;
  if (
    session.project_prompt ||
    tab.detail.messages.length ||
    tab.detail.turns.length ||
    tab.detail.queued.length ||
    (tab.detail.pendingQueued || []).length
  ) {
    return false;
  }
  const project = projectByID(session.project_id);
  if (!project) return false;
  const modeID = session.mode_id || project.mode_id || 0;
  const mode = modeID > 0 ? S.modes.find((m) => m.id === modeID) : null;
  const text = [mode?.body, project.prompt].filter(Boolean).join("\n\n");
  if (!text) return false;
  session.project_prompt = text;
  session.mode_title = mode?.title || "";
  return true;
}

/* The other half of that: the prompt was refused, so the conversation has not
   started after all and nothing was injected into it. */
function releaseProjectPrompt(tab, claimed) {
  if (claimed) Object.assign(tab.detail.session, { project_prompt: "", mode_title: "" });
}

/* The prompt is on screen before the request leaves. Its text is already known
   here, so waiting on the round trip — the turn and message rows, then the CLI
   launch — to draw your own words is latency that buys nothing. Marking the
   session running in the same breath starts the working indicator from the
   keypress. The box is empty by then, so a second Enter sends nothing.

   Nothing draws it twice: the reply contributes only the turn, and the started
   event's startLocal skips a prompt that is already the last message. A
   failure takes the bubble back out and returns the text to the box.

   A running turn that takes prompts, but runs on another model than the
   task's, asks first, with the text still in the box: onMismatch is the
   answer (specs/083-background-tasks.md).

   A running turn that takes none is stopped to make room, as Force send does:
   the prompt goes through the queue, which keeps it if anything fails. */
export async function send(prompt, onMismatch = "") {
  const tab = S.owner;
  if (tab?.kind !== "session") return;
  prompt = prompt.trim();
  if (!prompt) return;
  if (stopsTurn(tab.detail)) {
    const queued = await enqueue(prompt);
    // None when the turn had just ended and the prompt started by itself.
    // A failure is shown already, and leaves the prompt in the queue.
    if (queued) await forceQueued(queued.id, "", tab).catch(() => {});
    return;
  }
  const running = onMismatch ? null : otherChoice(tab.detail, tab.detail.session);
  if (running && !(onMismatch = await askMismatch(running, choiceOf(tab.detail.session)))) return;

  const typed = tab.draft;
  const wasRunning = tab.detail.running;
  tab.draft = "";
  // Sent into a turn that takes prompts, it waits below the reply under way.
  if (!tab.detail.accepts_prompts) endLive(tab);
  const claimed = claimProjectPrompt(tab);
  const echo = push(tab, "user", prompt);
  tab.detail.running = true;

  try {
    const turn = await api("POST", `/api/sessions/${tab.sessionID}/messages`, { prompt, on_mismatch: onMismatch });
    // The running turn would not take it and did not end for it either, so it
    // is waiting in the queue instead of being lost (specs/083). The answer is
    // the queue, not a turn: show the prompt where it actually is.
    if (turn?.queued) {
      const at = tab.detail.messages.indexOf(echo);
      if (at >= 0) tab.detail.messages.splice(at, 1);
      tab.detail.queued = turn.queued;
      tab.detail.session.queue_count = turn.queue_count;
      tab.detail.session.done_at = 0;
      tab.detail.running = wasRunning;
      refreshSessions();
      refreshProjects();
      reloadProjects();
      return;
    }
    // Answered with the turn already running: the prompt joined it, and
    // waits there until the agent starts on it (specs/083).
    if (wasRunning && tab.detail.turns.some((t) => t.id === turn.id)) {
      const at = tab.detail.messages.indexOf(echo);
      if (at >= 0) tab.detail.messages[at].waiting = true;
    }
    tab.detail.session.done_at = 0;
    startLocal(tab, "", turn);
    refreshSessions();
    refreshProjects();
    reloadProjects();
  } catch (e) {
    const at = tab.detail.messages.indexOf(echo);
    if (at >= 0) tab.detail.messages.splice(at, 1);
    releaseProjectPrompt(tab, claimed);
    // Whatever was typed while the request was in flight is the next prompt,
    // not this one.
    if (!tab.draft) tab.draft = typed;
    // A refusal because the session is busy leaves that turn running.
    tab.detail.running = wasRunning;
    // The model changed elsewhere since this window last looked.
    if (e.data?.running && !onMismatch) {
      const answer = await askMismatch(e.data.running, e.data.wanted);
      if (answer) await send(prompt, answer);
      return;
    }
    fail(e);
  }
}

// enqueue answers with the prompt's queue row, or nothing when it did not stay
// in the queue.
export async function enqueue(prompt) {
  const tab = S.owner;
  if (tab?.kind !== "session") return;
  prompt = prompt.trim();
  if (!prompt) return;
  const typed = tab.draft;
  // Cleared before the request, as sending does: whatever is typed while it
  // is in flight is the next prompt, not this one.
  tab.draft = "";
  const claimed = claimProjectPrompt(tab);
  // Keep optimistic queue rows separate from messages, so an assistant stream
  // can finish in order while the server is still accepting this prompt.
  const pendingQueued = tab.detail.pendingQueued || (tab.detail.pendingQueued = []);
  const createdAt = Date.now();
  const pending = {
    id: `pending:${tab.sessionID}:${createdAt}:${pendingQueued.length}`,
    session_id: tab.sessionID,
    prompt,
    provider: tab.detail.session.provider,
    model: tab.detail.session.model,
    effort: tab.detail.session.effort || "",
    created_at: createdAt,
    pending: true,
  };
  pendingQueued.push(pending);
  try {
    const result = await api("POST", `/api/sessions/${tab.sessionID}/queue`, { prompt });
    tab.detail.session.done_at = 0;
    const at = pendingQueued.indexOf(pending);
    if (at >= 0) pendingQueued.splice(at, 1);
    tab.detail.queued = result.queued;
    tab.detail.session.queue_count = result.queue_count + pendingQueued.length;
    refreshSessions();
    refreshProjects();
    reloadProjects();
    return result.queued.findLast((q) => q.prompt === prompt);
  } catch (e) {
    const at = pendingQueued.indexOf(pending);
    if (at >= 0) pendingQueued.splice(at, 1);
    releaseProjectPrompt(tab, claimed);
    // Text entered while this request was in flight belongs to the next
    // prompt, so only restore the submitted text when the box is still empty.
    if (!tab.draft) tab.draft = typed;
    fail(e);
  }
}

// The PATCH endpoint replaces a queued row whole, so a change to one field
// travels with the other three as they stand on screen. Both callers below
// hand patchQueued the row they already have and override just what changed.
async function patchQueued(q, fields) {
  const tab = S.owner;
  if (tab?.kind !== "session" || !q?.id) return;
  try {
    const updated = await api("PATCH", "/api/sessions/" + tab.sessionID + "/queue/" + q.id, {
      prompt: q.prompt,
      provider: q.provider,
      account_id: q.account_id || 0,
      model: q.model,
      effort: q.effort,
      ...fields,
    });
    Object.assign(q, updated);
  } catch (e) {
    fail(e);
    throw e;
  }
}

// updateQueuedModel changes one waiting prompt's saved choice. The session
// picker is left alone until that prompt starts, so other queued prompts keep
// their own choices too.
export async function updateQueuedModel(q, provider, model, effort, accountID) {
  const account = accountID === undefined ? q.account_id || 0 : accountID;
  return patchQueued(q, { provider, account_id: account, model, effort });
}

// updateQueuedPrompt rewrites the text of a prompt still waiting in the
// queue, leaving its saved model choice untouched.
export async function updateQueuedPrompt(q, prompt) {
  return patchQueued(q, { prompt });
}

export async function deleteQueued(q) {
  const tab = S.owner;
  if (tab?.kind !== "session" || !q?.id || q.pending) return;
  try {
    await api("DELETE", `/api/sessions/${tab.sessionID}/queue/${q.id}`);
    tab.detail.queued = tab.detail.queued.filter((item) => item.id !== q.id);
    tab.detail.session.queue_count = tab.detail.queued.length + (tab.detail.pendingQueued || []).length;
    await syncMessages(tab, true);
    await Promise.all([refreshProjects(), refreshSessions()]);
    reloadProjects();
  } catch (e) {
    fail(e);
    throw e;
  }
}

/* The chord that opens that editor is pressed where the caret already is —
   the prompt box, or the transcript above it — and neither owns the editor,
   so the request travels as a counter the transcript watches, the same shape
   as promptFocus. Counting rather than naming a row is what lets a second
   press ask again for one it has already picked. */
export function editLastQueued() {
  if (!S.detail) return;
  S.queuedEdit += 1;
}

// forceQueued runs a waiting prompt now instead of when the project's queue
// reaches it. Other sessions keep running; only this session's own turn, which
// a second prompt cannot share, is interrupted. The queue stays untouched here
// until the started event claims it, so the UI cannot hide a prompt if
// cancellation or startup fails.
//
// The server answers once the prompt has started, and the transcript is read
// back before returning, so the button stays busy until the new turn is on
// screen: over a slow link the stream's started event can come seconds after
// the answer, and an idle "Force send" in between reads as a failure.
//
// A running turn that takes prompts on another model than the prompt's saved
// one asks first, offering to stop it as well: onMismatch is the answer
// (specs/083-background-tasks.md).
export async function forceQueued(queuedID, onMismatch = "", tab = S.owner) {
  if (tab?.kind !== "session" || !queuedID) return;
  const queued = tab.detail.queued?.find((q) => q.id === queuedID);
  const running = onMismatch || !queued ? null : otherChoice(tab.detail, queued);
  if (running && !(onMismatch = await askMismatch(running, choiceOf(queued), true))) return;
  // The row's button spins with the word it had: the turn it cancels ends
  // before the new one starts, which would flip it to "Send now".
  tab.detail.forcing = { id: queuedID, label: stopsTurn(tab.detail) ? "Force send" : "Send now" };
  try {
    const result = await api("POST", `/api/sessions/${tab.sessionID}/queue/force`,
      { queued_id: queuedID, on_mismatch: onMismatch });
    if (!tab.detail) return;
    // A prompt that joined the running turn changes only the queue. Reading
    // the whole transcript back would replace rows streamed meanwhile,
    // including this prompt itself (specs/083-background-tasks.md).
    if (result?.joined) {
      tab.detail.queued = result.queued;
      tab.detail.session.queue_count = result.queue_count + (tab.detail.pendingQueued?.length || 0);
      if (result.message) holdFollowUp(tab, result.message);
      return;
    }
    await syncMessages(tab);
  } catch (e) {
    if (e.data?.running && !onMismatch) {
      const answer = await askMismatch(e.data.running, e.data.wanted, true);
      if (answer) await forceQueued(queuedID, answer, tab);
      return;
    }
    // Not in the queue any more: it has started by itself, or was deleted.
    if (e.status === 404) return await syncMessages(tab);
    fail(e);
    throw e;
  } finally {
    if (tab.detail) tab.detail.forcing = null;
  }
}

/* askMismatch asks what to do with a prompt the running turn takes only on
   its own model, effort, subscription and provider — not the ones the prompt
   is meant for. "join" sends it on the turn's, "stop", offered for a queued
   prompt, stops the turn to run it on its own, and "" leaves it where it is.
   The question is ChoiceMismatchModal.vue (specs/083-background-tasks.md). */
function askMismatch(running, wanted, queued = false) {
  S.mismatch?.resolve("");
  return new Promise((resolve) => {
    S.mismatch = { running, wanted, queued, resolve };
  });
}

export function resolveMismatch(answer) {
  const pending = S.mismatch;
  if (!pending) return;
  S.mismatch = null;
  pending.resolve(answer);
}

/* holdFollowUp shows a prompt the running turn has accepted, stored and held
   until the agent starts on it, from the answer to the request that sent it.
   The agent can start on it before that answer arrives, and the prompt is
   then already where it belongs, not waiting any more. */
function holdFollowUp(tab, message) {
  if (tab.takenFollowUps?.has(message.id)) return;
  if (tab.detail.messages.some((m) => m.id === message.id && m.turn_id)) return;
  takeFollowUp(tab.detail.messages, message, 0, true);
  const pending = tab.detail.pending_follow_ups || [];
  if (!pending.includes(message.id)) tab.detail.pending_follow_ups = [...pending, message.id];
}

function dropMessage(tab, id) {
  const at = tab.detail.messages.findIndex((m) => m.id === id);
  if (at >= 0) tab.detail.messages.splice(at, 1);
}

/* sendUnprocessed sends a prompt the agent never processed, as Send sends a
   typed one: into the running turn when that turn takes prompts, otherwise
   as a turn of its own. The server moves the message itself to the end of
   the transcript rather than storing a copy, so the window places it from
   what the server says — the started event, or the answer when the prompt
   joined the turn. Unlike editing it, nothing below it goes. A running turn
   on another model than the task's asks first, as Send does
   (specs/083-background-tasks.md). */
export async function sendUnprocessed(message, onMismatch = "") {
  const tab = S.owner;
  if (tab?.kind !== "session" || !message?.id) return false;
  const running = onMismatch ? null : otherChoice(tab.detail, tab.detail.session);
  if (running && !(onMismatch = await askMismatch(running, choiceOf(tab.detail.session)))) return false;
  try {
    const result = await api("POST", `/api/sessions/${tab.sessionID}/messages/${message.id}/send`,
      { on_mismatch: onMismatch });
    if (!tab.detail) return true;
    if (result.joined) {
      // Moved below what was stored after it, under a new id.
      if (result.message.id !== message.id) dropMessage(tab, message.id);
      holdFollowUp(tab, result.message);
    } else {
      startLocal(tab, "", result.turn);
    }
    tab.detail.session.done_at = 0;
    refreshSessions();
    refreshProjects();
    reloadProjects();
    return true;
  } catch (e) {
    if (e.data?.running && !onMismatch) {
      const answer = await askMismatch(e.data.running, e.data.wanted);
      return answer ? sendUnprocessed(message, answer) : false;
    }
    fail(e);
    return false;
  }
}

/* queueUnprocessed puts a prompt the agent never processed at the end of the
   task's queue, with the task's model, as Enqueue queues a typed one. It
   leaves the transcript before the request does, for a queue that runs it at
   once: that turn's started event draws it at the end, where it then goes.
   A refusal puts it back. */
export async function queueUnprocessed(message) {
  const tab = S.owner;
  if (tab?.kind !== "session" || !message?.id) return false;
  dropMessage(tab, message.id);
  const pendingQueued = tab.detail.pendingQueued || (tab.detail.pendingQueued = []);
  const pending = {
    id: `pending:${tab.sessionID}:${message.id}`,
    session_id: tab.sessionID,
    prompt: message.content,
    provider: tab.detail.session.provider,
    model: tab.detail.session.model,
    effort: tab.detail.session.effort || "",
    created_at: Date.now(),
    pending: true,
  };
  pendingQueued.push(pending);
  const settle = () => {
    const at = pendingQueued.indexOf(pending);
    if (at >= 0) pendingQueued.splice(at, 1);
  };
  try {
    const result = await api("POST", `/api/sessions/${tab.sessionID}/messages/${message.id}/queue`);
    settle();
    // A transcript read while the request was out can have brought it back.
    dropMessage(tab, message.id);
    tab.detail.queued = result.queued;
    tab.detail.session.queue_count = result.queue_count + pendingQueued.length;
    tab.detail.session.done_at = 0;
    refreshSessions();
    refreshProjects();
    reloadProjects();
    return true;
  } catch (e) {
    settle();
    const messages = tab.detail.messages;
    if (!messages.some((m) => m.id === message.id)) {
      const at = messages.findIndex((m) => !m.id || m.id > message.id);
      messages.splice(at < 0 ? messages.length : at, 0, message);
    }
    fail(e);
    return false;
  }
}

export async function stopTurn() {
  const tab = S.owner;
  if (tab?.kind !== "session") return;
  return stopTask(tab.sessionID);
}

// Stop preserves queued text on the server. Reload it even if the queue was
// already cleared by a turn's final event; local drafts remain untouched.
export async function stopTask(sessionID) {
  if (!sessionID) return;
  try {
    await api("POST", `/api/sessions/${sessionID}/stop`);
    const tab = sessionTarget(sessionID);
    if (tab?.detail) await syncMessages(tab);
    await Promise.all([refreshProjects(), refreshSessions()]);
    reloadProjects();
  } catch (e) {
    fail(e);
  }
}

/* --------------------------------------------------------------- threads */

/* A thread answers about a passage of a conversation without adding to it.
   It is a session of its own that the server keeps out of every task list,
   drawn here under the message it quotes. An open thread is shaped like a
   session tab — a sessionID and a detail — so the stream's session events,
   syncMessages and the transcript's bubbles serve it as they serve a tab.
   See specs/092-threads.md. */

function sessionTarget(id) {
  if (!id) return null;
  return S.tabs.find((t) => t.kind === "session" && t.sessionID === id) || S.threads[id] || null;
}

function isOpen(tab) {
  return tab.kind === "thread" ? S.threads[tab.sessionID] === tab : S.tabs.some((open) => open.id === tab.id);
}

// The conversation a known thread belongs to, from the open tabs' lists.
function threadParent(id) {
  return S.tabs.find((t) => t.kind === "session" && t.detail?.threads?.some((ref) => ref.id === id))?.sessionID || "";
}

function isThread(id) {
  return !!S.threads[id] || !!threadParent(id);
}

/* startThread holds the passage while its question is written. */
export function startThread(messageID, quote, image = null) {
  const tab = S.owner;
  quote = quote.trim();
  if (tab?.kind !== "session" || !messageID || !quote) return;
  S.threadDraft = { parentID: tab.sessionID, messageID, quote, image };
}

export async function createThread(prompt) {
  const draft = S.threadDraft;
  prompt = prompt.trim();
  if (!draft || !prompt) return false;
  try {
    const { thread } = await api("POST", `/api/sessions/${draft.parentID}/threads`, {
      message_id: draft.messageID, quote: draft.quote, prompt: withImages(prompt, draft.image ? [draft.image] : []),
    });
    if (S.threadDraft === draft) S.threadDraft = null;
    const parent = sessionTarget(draft.parentID);
    if (parent?.detail) parent.detail.threads = [...(parent.detail.threads || []), {
      id: thread.id, title: thread.title, status: "running", anchor_message_id: draft.messageID,
      anchor_quote: thread.anchor_quote, created_at: thread.created_at, replies: 0,
    }];
    await openThread(thread.id);
    return true;
  } catch (e) {
    fail(e);
    return false;
  }
}

export async function openThread(id) {
  if (S.threads[id]) return;
  S.threads[id] = { id: `thread:${id}`, kind: "thread", sessionID: id, detail: null, draft: "", messagesRead: 0 };
  resubscribe();
  try {
    const detail = await api("GET", "/api/sessions/" + id);
    if (S.threads[id]) S.threads[id].detail = detail;
  } catch (e) {
    closeThread(id);
    fail(e);
  }
}

export function closeThread(id) {
  if (!S.threads[id]) return;
  delete S.threads[id];
  resubscribe();
}

export async function sendThread(thread, prompt) {
  prompt = prompt.trim();
  if (!prompt || !thread.detail || thread.detail.running) return;
  const typed = thread.draft;
  thread.draft = "";
  endLive(thread);
  const echo = push(thread, "user", prompt);
  thread.detail.running = true;
  try {
    const turn = await api("POST", `/api/sessions/${thread.sessionID}/messages`, { prompt });
    // The thread was already working, unseen here, and that turn did not take
    // the prompt: it waits in the thread's queue, as in send.
    if (turn?.queued) {
      const at = thread.detail.messages.indexOf(echo);
      if (at >= 0) thread.detail.messages.splice(at, 1);
      thread.detail.queued = turn.queued;
      return;
    }
    startLocal(thread, "", turn);
  } catch (e) {
    const at = thread.detail.messages.indexOf(echo);
    if (at >= 0) thread.detail.messages.splice(at, 1);
    if (!thread.draft) thread.draft = typed;
    thread.detail.running = false;
    fail(e);
  }
}

export async function deleteThread(thread) {
  const parentID = thread.detail?.session.parent_id;
  try {
    await api("DELETE", "/api/sessions/" + thread.sessionID);
    closeThread(thread.sessionID);
    const parent = sessionTarget(parentID);
    if (parent?.detail) parent.detail.threads = (parent.detail.threads || []).filter((ref) => ref.id !== thread.sessionID);
  } catch (e) {
    fail(e);
  }
}

/* spawnThread opens a thread as a task of its own, which starts from a copy
   of the thread; the thread stays under its message. */
export async function spawnThread(thread) {
  try {
    const task = await api("POST", `/api/sessions/${thread.sessionID}/spawn`);
    await openTask(task.id);
    focusPrompt();
  } catch (e) {
    fail(e);
  }
}

/* ------------------------------------------------------------- approvals */

/* withDeadline turns the server's "this much time left" into a local time,
   so the countdown is right whatever this machine's clock says. */
function withDeadline(approval) {
  return { ...approval, deadline: approval.expires_in_ms ? Date.now() + approval.expires_in_ms : 0 };
}

/* A request already shown is replaced: that is how a hold from another
   window stops this one's countdown. The repeat delivery of the same event
   to both topics replaces it with itself. */
function addApproval(sessionID, approval) {
  if (!sessionID || !approval?.id) return;
  const list = S.approvals[sessionID] || [];
  const next = withDeadline(approval);
  const at = list.findIndex((a) => a.id === approval.id);
  if (at >= 0 && list[at].deadline === 0 && next.deadline === 0) return;
  S.approvals[sessionID] = at >= 0 ? list.map((a, i) => (i === at ? next : a)) : [...list, next];
}

function removeApproval(sessionID, id) {
  const list = (S.approvals[sessionID] || []).filter((a) => a.id !== id);
  if (list.length) S.approvals[sessionID] = list;
  else delete S.approvals[sessionID];
}

/* loadApprovals replaces the whole map with the server's. A stale read can
   race a live event; the next stream open settles it, and an answer to a
   request that is gone is refused, not run. */
export async function loadApprovals() {
  try {
    const pending = await api("GET", "/api/approvals");
    const next = {};
    for (const p of pending || []) {
      (next[p.session_id] ||= []).push(withDeadline({ ...p.approval, turn_id: p.turn_id }));
    }
    for (const id of Object.keys(S.approvals)) if (!next[id]) delete S.approvals[id];
    Object.assign(S.approvals, next);
  } catch { /* The next stream open tries again. */ }
}

/* answerApproval allows or denies one waiting tool call, or answers its
   questions: answers maps a question id to the picked labels or typed text.
   remember, one of the approval's remember choices, keeps an allow so the
   same call is not asked again. Another window may have answered first; then
   the server refuses this one, and the reload shows the request is gone
   rather than reporting an error nobody needs to fix. */
export async function answerApproval(sessionID, id, allow, answers, remember) {
  const approval = S.approvals[sessionID]?.find((a) => a.id === id);
  if (!approval || approval.answering) return;
  approval.answering = true;
  const body = { allow };
  if (answers) body.answers = answers;
  if (remember) body.remember = remember;
  try {
    await api("POST", `/api/sessions/${sessionID}/approvals/${encodeURIComponent(id)}`, body);
    removeApproval(sessionID, id);
  } catch (e) {
    await loadApprovals();
    if (S.approvals[sessionID]?.some((a) => a.id === id)) {
      approval.answering = false;
      fail(e);
    }
  }
}

/* holdApproval stops a request's countdown for every window, so it waits for
   an answer however long that takes. */
export async function holdApproval(sessionID, id) {
  try {
    await api("POST", `/api/sessions/${sessionID}/approvals/${encodeURIComponent(id)}/hold`);
  } catch {
    // Answered or gone in the meantime; the reload shows which.
    await loadApprovals();
  }
}

/* ---------------------------------------------------------------- layout */

export function loadLayout() {
  try {
    const saved = JSON.parse(storage.getItem(LAYOUT_KEY));
    if (saved) {
      S.layout.left = clampWidth("left", saved.left);
      S.layout.right = clampWidth("right", saved.right);
    }
  } catch {
    /* keep the defaults */
  }
}

function clampWidth(side, px) {
  const [min, max] = LAYOUT_LIMITS[side];
  return Math.min(max, Math.max(min, Math.round(Number(px) || 0) || S.layout[side]));
}

/* setSidebarWidth is called per pointer move while a divider is dragged, so
   it only touches state; saveLayout runs once on release. */
export function setSidebarWidth(side, px) {
  S.layout[side] = clampWidth(side, px);
}

export function saveLayout() {
  try {
    storage.setItem(LAYOUT_KEY, JSON.stringify(S.layout));
  } catch {
    /* private mode, a full quota — the widths just do not persist */
  }
}

/* --------------------------------------------------------------- colours */

/* The accent and the grey are the user's too, and they are read before the
   app mounts so the first paint is already in the chosen colours. A name
   that is no longer offered is dropped rather than passed on: an unknown
   palette resolves to no colour at all. */
export function loadColors() {
  try {
    const saved = JSON.parse(storage.getItem(COLORS_KEY));
    if (ACCENTS.some((c) => c.name === saved?.accent)) S.colors.accent = saved.accent;
    if (NEUTRALS.some((c) => c.name === saved?.neutral)) S.colors.neutral = saved.neutral;
  } catch {
    /* keep the defaults */
  }
  applyColors(S.colors);
}

/* key is "accent" or "neutral". */
export function setColor(key, name) {
  S.colors[key] = name;
  applyColors(S.colors);
  try {
    storage.setItem(COLORS_KEY, JSON.stringify(S.colors));
  } catch {
    /* private mode, a full quota — the colours just do not persist */
  }
}

/* ------------------------------------------------------------- shortcuts */

/* The chords live in one map so the handlers ask a question — "is this the
   send chord?" — instead of spelling a key out. Only what differs from the
   default is stored, so a default that changes later reaches everyone who
   never touched it. */
const LEGACY_TASK_ACTIONS = {
  "task.new": "session.new",
  "task.prev": "session.prev",
  "task.next": "session.next",
};

function defaultKeys() {
  const bound = {};
  for (const a of ACTIONS) bound[a.id] = a.keys;
  return bound;
}

export function loadKeys() {
  S.keys = defaultKeys();
  let saved = null;
  try {
    let raw = clientStorage.getItem(KEYS_KEY);
    if (raw === null) {
      // The local Default profile used the unscoped key. Seed once from it,
      // retaining every old profile/remote set without letting one replace it.
      raw = clientStorage.getItem("agenttik.keys") || "{}";
      saved = JSON.parse(raw);
      clientStorage.setItem(KEYS_KEY, raw);
    } else saved = JSON.parse(raw);
  } catch {
    /* keep the defaults */
  }
  if (!saved) return;
  for (const a of ACTIONS) {
    const chords = saved[a.id] || saved[LEGACY_TASK_ACTIONS[a.id]];
    if (a.fixed || !Array.isArray(chords) || !chords.length) continue;
    if (chords.every((c) => typeof c === "string" && c)) S.keys[a.id] = chords.map((c) => platformChord(c));
  }
}

function saveKeys() {
  const overrides = {};
  for (const a of ACTIONS) {
    if (!sameChords(S.keys[a.id], a.keys)) overrides[a.id] = S.keys[a.id];
  }
  try {
    clientStorage.setItem(KEYS_KEY, JSON.stringify(overrides));
  } catch {
    /* private mode, a full quota — the chords just do not persist */
  }
}

/* hit answers the only question a handler has: was this event the chord bound
   to this action? */
export function hit(e, id) {
  const chords = S.keys[id];
  if (!chords) return false;
  for (const chord of chords) if (matches(e, chord)) return true;
  return false;
}

/* Recording replaces the whole binding: an action with two default chords
   ("Ctrl+N" and "Ctrl+T") answers to the one that was pressed instead. */
export function bindKey(id, chord) {
  S.keys[id] = [chord];
  saveKeys();
}

export function resetKey(id) {
  S.keys[id] = actionKeys(id);
  saveKeys();
}

export function resetAllKeys() {
  S.keys = defaultKeys();
  saveKeys();
}

function actionKeys(id) {
  return ACTIONS.find((a) => a.id === id).keys;
}

export function isDefaultKey(id) {
  return sameChords(S.keys[id], actionKeys(id));
}

function sameChords(a, b) {
  return a.length === b.length && a.every((c, i) => c === b[i]);
}

/* ---------------------------------------------------------- prompt keys */

/* Send and enqueue share one pair of chords, and which action gets the plain
   Enter is a preference rather than a rebinding. General offers the swap, and
   it writes the two bindings instead of keeping a flag beside them: the pane
   and the Shortcuts list are then one fact, not two that can disagree.

   Moving either chord somewhere else in Shortcuts is still allowed, and reads
   back here as neither arrangement. */
export const PROMPT_CHORDS = { plain: "Enter", modified: primaryChord("Enter") };

/* enterDoes names what the plain Enter submits with: "send", "enqueue", or
   "custom" once Shortcuts has moved one of them off this pair. */
export function enterDoes() {
  const send = S.keys["prompt.send"];
  const queue = S.keys["prompt.enqueue"];
  const on = (chords, chord) => sameChords(chords, [chord]);
  if (on(send, PROMPT_CHORDS.plain) && on(queue, PROMPT_CHORDS.modified)) return "send";
  if (on(queue, PROMPT_CHORDS.plain) && on(send, PROMPT_CHORDS.modified)) return "enqueue";
  return "custom";
}

export function setEnterDoes(what) {
  const plain = what === "enqueue" ? "prompt.enqueue" : "prompt.send";
  const modified = what === "enqueue" ? "prompt.send" : "prompt.enqueue";
  S.keys[plain] = [PROMPT_CHORDS.plain];
  S.keys[modified] = [PROMPT_CHORDS.modified];
  saveKeys();
}

/* keyConflicts maps a chord bound more than once to the actions that answer
   to it, so Settings can say which one it now shares with. */
export function keyConflicts() {
  const byChord = new Map();
  for (const a of ACTIONS) {
    for (const chord of S.keys[a.id]) {
      const ids = byChord.get(chord);
      if (ids) ids.push(a.id);
      else byChord.set(chord, [a.id]);
    }
  }
  for (const [chord, ids] of byChord) if (ids.length < 2) byChord.delete(chord);
  return byChord;
}

/* ------------------------------------------------------------------ init */

export async function loadInstanceInfo() {
  S.instanceInfo = await api("GET", "/api/version");
}

let startupReady;
let providersReady;

export function init() {
  startupReady = initialize();
  return startupReady;
}

async function initialize() {
  loadInstanceInfo().catch(fail);
  loadScreenInfo();
  loadLastUsed();
  loadLayout();
  loadKeys();
  window.addEventListener("storage", (e) => {
    if (e.storageArea !== localStorage) return;
    if (e.key === KEYS_KEY || e.key === null) loadKeys();
    if (attentionLoaded && (e.key === UNREAD_KEY || e.key === COMPLETED_KEY || e.key === null)) readTaskAttention();
  });
  loadFileMode();
  loadWindow();
  loadTaskPageSize();
  loadFoldOthers();
  loadEditorPreferences();
  taskSounds.load();
  // Open tabs are saved, but an edited file is not — it would put a whole
  // working copy in localStorage — so the browser's own warning is what
  // stands between unsaved edits and a reload.
  window.addEventListener("beforeunload", (e) => {
    if (initialized) writeOpenTabs();
    if (S.tabs.some(isDirty)) e.preventDefault();
  });
  try {
    // What the first paint draws is the sidebar's projects, its task rows and
    // the strip that was left open, and those need exactly these two. The
    // rest starts after them and is never waited for: a provider's answer
    // can cost a CLI probe of a second or more, and the model it names is
    // worth showing late rather than holding an otherwise ready window on.
    await Promise.all([refreshProjects(), refreshSessions()]);
    await restoreOpenTabs();
    // A first launch has no tabs to say which project is selected, and the
    // sidebar, the Tree and Ctrl+N all want one.
    if (!S.activeProjectID && defaultProjectID()) S.activeProjectID = defaultProjectID();
  } catch (e) {
    fail(e);
  }
  providersReady = loadProviders();
  Promise.all([providersReady, refreshSchedules(), loadModes()]).catch(fail);
  initialized = true;
  initSmartSearch();
}

export async function runPinnedPrompt(schedule, prompt) {
  try {
    const session = await api("POST", `/api/schedules/${schedule.id}/run`,
      prompt === undefined ? {} : { prompt });
    await refreshProjects();
    await pickTask(session.id);
    return session;
  } catch (e) { fail(e); }
}

// Apply in place so drafts, open files and running tasks survive the reset.
export async function resetPreferences() {
  await api("POST", "/api/general/reset");
  S.stars = [];
  S.hiddenModelChoices = [];
  S.lastUsed = null;
  S.layout = { left: 272, right: 312 };
  S.fileMode = "edit";
  S.diffView = "unified";
  S.diffContext = "changes";
  setFoldOthers(true);
  S.lineNumbers = true;
  S.fillColumn = 80;
  setWindow(TASK_WINDOWS[0].value);
  setTaskPageSize(25);
  resetAllKeys();
  setSmartSearch(false);
  taskSounds.setEnabled(false);
  for (const [key, value] of Object.entries(DEFAULT_COLORS)) setColor(key, value);
  for (const key of [LAYOUT_KEY, LAST_USED_KEY, FILE_MODE_KEY, DIFF_VIEW_KEY, DIFF_CONTEXT_KEY,
    COLORS_KEY, WINDOW_KEY, TASK_PAGE_KEY, SCHEDULE_KEY, FOLD_KEY, LINE_NUMBERS_KEY, FILL_COLUMN_KEY,
    "agenttik.smartSearch", TASK_SOUNDS_KEY]) storage.removeItem(key);
  await Promise.all([loadProviders(), loadActionModels()]);
}

export async function configureAccount(provider, id, connection, key = "") {
  await api("PUT", `/api/providers/${encodeURIComponent(provider)}/accounts/${id}/connection`, { connection, key });
  await loadProviders();
}

export async function loadActionModels() {
  S.actionModels = await api("GET", "/api/action-models");
}

export async function setActionModel(action, choice) {
  S.actionModels = await api("PUT", `/api/action-models/${action}`, choice ? {
    provider: choice.provider, account_id: choice.accountID, model: choice.model, effort: choice.effort,
  } : {});
}

export async function addAPIProvider(provider, connection) {
  S.providers = await api("POST", `/api/providers/${encodeURIComponent(provider)}/api`, connection);
  await loadActionModels();
}

export async function configureAPIProvider(name, connection) {
  S.providers = await api("PUT", `/api/providers/${encodeURIComponent(name)}/api`, connection);
  await loadActionModels();
}

export async function removeAPIProviderKey(name) {
  S.providers = await api("DELETE", `/api/providers/${encodeURIComponent(name)}/api`);
  await loadActionModels();
}
