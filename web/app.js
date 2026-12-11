"use strict";

const element = (id) => document.getElementById(id);
const login = element("login");
const logout = element("logout");
const account = element("account");
const avatar = element("profile-avatar");
const profileName = element("profile-name");
const profileLogin = element("profile-login");
const device = element("device");
const status = element("status");
const retry = element("retry");
const dashboard = element("dashboard");
const libraryTabs = element("library-tabs");
const collectionTab = element("collection-tab");
const historyTab = element("history-tab");
const tabs = [collectionTab, historyTab];
const syncPanel = element("likes-sync");
const syncDevice = element("likes-sync-device");
const syncEnable = element("likes-sync-enable");
const syncDisable = element("likes-sync-disable");
const syncRefresh = element("likes-sync-refresh");
const syncFeedback = element("likes-sync-feedback");
const historyToggle = element("history-sync-toggle");
const historySetup = element("history-sync-setup");
const historyFeedback = element("history-sync-feedback");
const syncDate = new Intl.DateTimeFormat("ru-RU", { dateStyle: "medium", timeStyle: "short", timeZone: "Europe/Moscow" });
const historyDay = new Intl.DateTimeFormat("ru-RU", { dateStyle: "medium", timeZone: "UTC" });
const genreToggle = element("genre-toggle");
const number = new Intl.NumberFormat("ru-RU");
const percent = new Intl.NumberFormat("ru-RU", { style: "percent", maximumFractionDigits: 1 });
const monthLong = new Intl.DateTimeFormat("ru-RU", { month: "long", year: "numeric", timeZone: "UTC" });
const monthShort = new Intl.DateTimeFormat("ru-RU", { month: "short", timeZone: "UTC" });
const addedDate = new Intl.DateTimeFormat("ru-RU", { dateStyle: "medium", timeZone: "Europe/Moscow" });
const monthsChart = element("months-chart");
const timelineStatus = element("timeline-status");
const allMonths = element("all-months");
const earlierMonths = element("earlier-months");
const laterMonths = element("later-months");
const monthsPerPage = 12;

let generation = 0;
let genreData = [];
let trackTotal = 0;
let monthRequest = 0;
let overview = null;
let selectedMonth = "";
let monthPageEnd = 0;
let syncStatusTimer;
let syncLoginAttempt = 0;
let syncLastSuccess;

async function api(path, method = "GET", signal) {
  const response = await fetch("/api/" + path, { method, cache: "no-store", signal });
  if (response.status === 204) return {};
  const data = await response.json();
  if (!response.ok) {
    const error = new Error(data.message);
    error.status = response.status;
    throw error;
  }
  return data;
}

const listeningHistory = createListeningHistory({
  loadPage: (cursor) => api("listening-history" + (cursor ? "?before=" + encodeURIComponent(cursor) : "")),
  loadAIUsage: (id, signal) => api("listening-history/ai/" + encodeURIComponent(id), "GET", signal),
  onUnauthorized: showLogin,
});
const listeningStats = createListeningStats({
  loadPeriods: (signal) => api("listening-history/periods", "GET", signal),
  loadStats: (period, signal) => api("listening-history/stats/" + period, "GET", signal),
  onUnauthorized: showLogin,
});
const likedTracks = createCollectionTracks({
  loadEntries: (signal) => api("collection/tracks", "GET", signal),
  loadReference: (id, signal, retry) => api("collection/tracks/" + encodeURIComponent(id) + "/reference" +
    (retry ? "?retry=1" : ""), "POST", signal),
  onUnauthorized: showLogin,
});

function selectLibraryTab(tab, updateHash = false) {
  if (libraryTabs.hidden) return;
  const showHistory = tab === historyTab;
  for (const button of tabs) {
    button.setAttribute("aria-selected", String(button === tab));
    button.tabIndex = button === tab ? 0 : -1;
    element(button.getAttribute("aria-controls")).hidden = button !== tab;
  }
  element("collection-feedback").hidden = tab !== collectionTab;
  if (updateHash && location.hash !== "#" + tab.getAttribute("aria-controls")) {
    window.history.pushState(null, "", "#" + tab.getAttribute("aria-controls"));
  }
  listeningHistory.activate(showHistory);
  listeningStats.activate(showHistory);
  likedTracks.activate(tab === collectionTab);
}

function selectTabFromHash() {
  const target = tabs.find((tab) => "#" + tab.getAttribute("aria-controls") === location.hash);
  selectLibraryTab(target || collectionTab);
  if (location.hash === "#duplicates" && !libraryTabs.hidden) {
    likedTracks.selectFilter("duplicates");
    element("collection-tracks").scrollIntoView();
  }
}

function showProfile(profile = {}) {
  profileName.textContent = profile.name || profile.login || "Профиль недоступен";
  profileName.title = profileName.textContent;
  profileLogin.textContent = profile.login || "";
  profileLogin.title = profileLogin.textContent;
  profileLogin.hidden = !profile.name || !profile.login || profile.name === profile.login;
  avatar.hidden = !profile.avatarUrl;
  if (profile.avatarUrl) {
    avatar.src = profile.avatarUrl;
  } else {
    avatar.removeAttribute("src");
  }
}

function showLogin(message = "") {
  ++generation;
  ++monthRequest;
  libraryTabs.hidden = true;
  for (const tab of tabs) element(tab.getAttribute("aria-controls")).hidden = true;
  element("collection-feedback").hidden = false;
  listeningHistory.reset();
  listeningStats.reset();
  likedTracks.reset();
  hideSync();
  device.hidden = true;
  dashboard.hidden = true;
  account.hidden = true;
  showProfile();
  retry.hidden = true;
  login.hidden = false;
  login.disabled = false;
  status.textContent = message;
}

function hideSync() {
  clearTimeout(syncStatusTimer);
  ++syncLoginAttempt;
  syncPanel.hidden = true;
  syncDevice.hidden = true;
  syncEnable.disabled = syncDisable.disabled = syncRefresh.disabled = false;
  historyToggle.disabled = false;
  renderHistorySync({}, false);
  historySetup.hidden = true;
  historyFeedback.hidden = true;
  syncLastSuccess = undefined;
  showSyncFeedback();
}

function showSyncFeedback(message = "") {
  syncFeedback.textContent = message;
  syncFeedback.hidden = !message;
}

function renderSyncStatus(info) {
  const last = element("likes-sync-last");
  last.hidden = !info.lastSuccess;
  element("likes-sync-never").hidden = !!info.lastSuccess;
  if (info.lastSuccess) {
    last.dateTime = info.lastSuccess;
    last.textContent = syncDate.format(new Date(info.lastSuccess)) + " МСК";
  }
  syncEnable.hidden = info.enabled;
  syncEnable.textContent = info.error === "access_expired" ? "Подключить заново" : "Включить фоновый сбор";
  syncDisable.hidden = !info.enabled;
  const errors = {
    access_expired: "Доступ к Яндекс Музыке истёк или был отозван. Подключите фоновый сбор заново.",
    provider_error: "Не удалось получить полный список из Яндекс Музыки. Данные сохранены, сборщик попробует снова.",
    storage_error: "Не удалось сохранить коллекцию. Сборщик попробует снова.",
  };
  element("likes-sync-status").textContent = info.running ? "Синхронизируем лайки…" :
    errors[info.error] || (info.enabled ? "Фоновый сбор включён." : "Фоновый сбор выключен.");
  renderHistorySync(info.history || {}, info.enabled);
  listeningHistory.observeImport(info.history?.lastSuccess);
  listeningStats.observeImport(info.history?.lastSuccess);
}

function renderHistorySync(info, collectorEnabled) {
  const last = element("history-sync-last");
  const period = element("history-sync-period");
  const gap = element("history-sync-gap");
  const status = element("history-sync-status");
  const day = (value) => historyDay.format(new Date(value));
  last.hidden = !info.lastSuccess;
  element("history-sync-never").hidden = !!info.lastSuccess;
  if (info.lastSuccess) {
    last.dateTime = info.lastSuccess;
    last.textContent = syncDate.format(new Date(info.lastSuccess)) + " МСК";
  } else {
    last.removeAttribute("datetime");
    last.textContent = "";
  }
  period.hidden = !info.lastSuccess && !info.from;
  if (info.from) {
    period.textContent = "Сохранены записи за " + (info.from === info.to ? day(info.from) : `${day(info.from)} — ${day(info.to)}`);
  } else {
    period.textContent = "Сохранённых записей пока нет.";
  }
  gap.hidden = !info.gapAfter;
  gap.textContent = info.gapAfter ?
    `Между ${day(info.gapAfter)} и ${day(info.gapBefore)} возможен пробел, потому что новое окно истории не перекрыло день предыдущего импорта.` : "";
  historyToggle.hidden = !collectorEnabled && !info.enabled;
  historySetup.hidden = collectorEnabled;
  historyToggle.dataset.enabled = String(info.enabled);
  historyToggle.textContent = info.enabled ? "Выключить историю" : "Включить историю";
  const errors = {
    access_denied: "Яндекс не разрешил читать историю с текущим доступом. Лайки продолжают обновляться.",
    provider_error: "Не удалось получить историю из Яндекс Музыки. Сохранённые записи остались.",
    storage_error: "Не удалось сохранить новое окно. Сборщик попробует снова.",
  };
  const message = !collectorEnabled ? (info.enabled ? "Импорт приостановлен. Подключите фоновый сбор лайков заново." :
    "Чтобы включить историю, сначала подключите фоновый сбор лайков.") : info.running ? "Загружаем недавнюю историю…" :
    errors[info.error] || (info.enabled ? "Фоновый импорт включён." : "Фоновый импорт выключен.");
  if (status.textContent !== message) status.textContent = message;
}

async function checkSyncStatus(current, updateDashboard = true) {
  clearTimeout(syncStatusTimer);
  let info;
  try {
    info = await api("likes-sync");
    if (current !== generation) return;
    renderSyncStatus(info);
    const changed = info.lastSuccess && info.lastSuccess !== syncLastSuccess;
    if (changed && updateDashboard && !syncRefresh.disabled) {
      const data = await api("stats");
      if (current !== generation) return;
      showDashboard(data, true);
    }
    if (!syncRefresh.disabled) syncLastSuccess = info.lastSuccess;
  } catch (error) {
    if (current !== generation) return;
    if (error.status === 401) {
      showLogin(error.message);
      return;
    }
    element("likes-sync-status").textContent = "Не удалось получить статус синхронизации. Попробуем ещё раз.";
    if (!info) element("history-sync-status").textContent = "Не удалось получить статус импорта. Попробуем ещё раз.";
  }
  if (current === generation) {
    const delay = (info?.running || info?.history?.running) ? 1500 : Math.min(30000, info?.intervalMillis || 30000);
    clearTimeout(syncStatusTimer);
    syncStatusTimer = setTimeout(() => checkSyncStatus(current), delay);
  }
  return info;
}

async function toggleHistorySync() {
  const current = generation;
  const enable = historyToggle.dataset.enabled !== "true";
  historyToggle.disabled = true;
  historyFeedback.textContent = enable ? "Включаем импорт…" : "Выключаем импорт…";
  historyFeedback.hidden = false;
  try {
    await api("likes-sync/history", enable ? "PUT" : "DELETE");
    if (current !== generation) return;
    historyFeedback.hidden = true;
    await checkSyncStatus(current);
  } catch (error) {
    if (current !== generation) return;
    if (error.status === 401) {
      showLogin(error.message);
      return;
    }
    historyFeedback.textContent = error.status ? error.message : "Не удалось изменить сбор истории. Попробуйте ещё раз.";
  } finally {
    if (current === generation) historyToggle.disabled = false;
  }
}

function rankings(target, rows, max, withShare, emptyText) {
  const list = element(target);
  list.replaceChildren();
  if (!rows.length) {
    const item = document.createElement("li");
    item.className = "note";
    item.textContent = emptyText;
    list.append(item);
    return;
  }
  for (const { name, count } of rows) {
    const item = document.createElement("li");
    const row = document.createElement("div");
    row.className = "rank-row";
    const label = document.createElement("span");
    label.className = "rank-name";
    label.textContent = name;
    const value = document.createElement("span");
    value.className = "rank-value";
    value.textContent = withShare ? number.format(count) + " · " + percent.format(count / max) : number.format(count);
    row.append(label, value);
    const track = document.createElement("div");
    track.className = "bar";
    track.setAttribute("aria-hidden", "true");
    const bar = document.createElement("i");
    bar.style.width = (count / max * 100) + "%";
    track.append(bar);
    item.append(row, track);
    list.append(item);
  }
}

function showGenres(expanded) {
  const rows = expanded ? genreData : genreData.slice(0, 8);
  rankings("genres", rows, trackTotal, true, "Нет треков для анализа.");
  genreToggle.hidden = genreData.length <= 8;
  genreToggle.setAttribute("aria-expanded", String(expanded));
  genreToggle.textContent = expanded ? "Свернуть список" : "Показать все жанры";
}

function renderStats(data) {
  element("trackCount").textContent = number.format(data.tracks);
  element("artistCount").textContent = number.format(data.artistCount);
  element("genreCount").textContent = number.format(data.genreCount);
  const missing = element("missing");
  missing.hidden = !data.missingTracks;
  missing.textContent = "Треков без доступных метаданных — " + number.format(data.missingTracks) + ".";
  trackTotal = data.tracks;
  genreData = data.genres;
  showGenres(false);
  rankings("decades", data.decades, data.tracks, true, "Нет треков для анализа.");
  rankings("artists", data.artists, data.artists[0]?.count || 1, false, "Нет данных об артистах.");
}

function monthDate(month) {
  return new Date(month + "-01T00:00:00Z");
}

function monthLabel(month) {
  const label = monthLong.format(monthDate(month));
  return label.charAt(0).toUpperCase() + label.slice(1);
}

function renderMonthChart() {
  const months = overview.months;
  const start = Math.max(0, monthPageEnd - monthsPerPage);
  const visible = months.slice(start, monthPageEnd);
  const peak = Math.max(1, ...visible.map(({ count }) => count));
  monthsChart.replaceChildren();
  monthsChart.hidden = !visible.length;
  allMonths.hidden = !visible.length;
  earlierMonths.disabled = start === 0;
  laterMonths.disabled = monthPageEnd === months.length;
  element("month-navigation").hidden = months.length <= monthsPerPage;
  if (!visible.length) return;

  const first = monthLabel(visible[0].month);
  const last = monthLabel(visible.at(-1).month);
  element("month-window").textContent = first === last ? first : first + " — " + last;
  monthsChart.style.setProperty("--months", visible.length);
  for (const [index, { month, count }] of visible.entries()) {
    const button = document.createElement("button");
    button.type = "button";
    button.className = "month-column";
    button.dataset.month = month;
    button.setAttribute("aria-label", monthLabel(month) + ", лайков — " + number.format(count));
    const figure = document.createElement("span");
    figure.className = "month-figure";
    figure.setAttribute("aria-hidden", "true");
    const value = document.createElement("span");
    value.className = "month-count";
    value.textContent = number.format(count);
    const bar = document.createElement("span");
    bar.className = "month-bar";
    bar.style.height = (count / peak * 100) + "%";
    figure.append(bar);
    const label = document.createElement("span");
    label.className = "month-label";
    label.textContent = monthShort.format(monthDate(month)).replace(/\.$/, "");
    const year = document.createElement("span");
    year.className = "month-year";
    year.textContent = index === 0 || month.endsWith("-01") ? month.slice(0, 4) : "";
    button.append(value, figure, label, year);
    button.addEventListener("click", () => selectMonth(month));
    monthsChart.append(button);
  }
  updateMonthSelection();
}

function updateMonthSelection() {
  allMonths.setAttribute("aria-pressed", String(selectedMonth === ""));
  for (const button of monthsChart.querySelectorAll("button")) {
    button.setAttribute("aria-pressed", String(button.dataset.month === selectedMonth));
  }
}

function renderMonthTracks(month, entries) {
  const list = element("month-track-list");
  list.replaceChildren();
  element("period-heading").hidden = !month;
  element("month-tracks").hidden = !month;
  if (!month) return;

  element("period-title").textContent = monthLabel(month);
  element("month-tracks-note").textContent = entries.length
    ? "Треки в порядке добавления, начиная с новых."
    : "За этот месяц в коллекции нет сохранённых треков.";
  const rows = document.createDocumentFragment();
  for (const entry of entries) {
    const row = document.createElement("li");
    const details = document.createElement("div");
    details.className = "track-details";
    const title = document.createElement(entry.title ? "a" : "span");
    if (entry.title) setYandexLink(title, "https://music.yandex.ru/track/" + encodeURIComponent(entry.id));
    title.textContent = entry.title || "Трек без метаданных";
    details.append(title);
    if (entry.artists?.length) {
      const artists = document.createElement("span");
      artists.textContent = entry.artists.join(", ");
      details.append(artists);
    }
    const date = document.createElement("time");
    date.dateTime = entry.addedAt;
    date.textContent = addedDate.format(new Date(entry.addedAt));
    row.append(details, date);
    rows.append(row);
  }
  list.append(rows);
}

async function selectMonth(month) {
  const request = ++monthRequest;
  if (!month) {
    timelineStatus.textContent = "";
    selectedMonth = "";
    updateMonthSelection();
    renderStats(overview);
    renderMonthTracks("", []);
    return;
  }
  timelineStatus.textContent = "Загружаем треки за выбранный месяц…";
  try {
    const report = await api("stats/month/" + encodeURIComponent(month));
    if (request !== monthRequest) return;
    selectedMonth = month;
    updateMonthSelection();
    renderStats(report);
    renderMonthTracks(month, report.entries);
    timelineStatus.textContent = monthLabel(month) + ", треков — " + number.format(report.tracks) + ".";
  } catch (error) {
    if (request !== monthRequest) return;
    if (error.status === 401) {
      showLogin(error.message);
      return;
    }
    timelineStatus.textContent = error.status ? error.message : "Не удалось загрузить месяц. Выбери его ещё раз.";
  }
}

function renderTimeline(data) {
  overview = data;
  selectedMonth = "";
  monthPageEnd = data.months.length;
  renderMonthChart();
  renderMonthTracks("", []);
  timelineStatus.textContent = "";
  const note = element("timeline-note");
  note.hidden = !data.undated && data.months.length > 0;
  note.textContent = data.undated
    ? "Сохранённых треков без даты добавления — " + number.format(data.undated) + "."
    : "Пока нет треков с датой добавления.";
}

function showDashboard(data, preserveMonth = false) {
  const month = preserveMonth ? selectedMonth : "";
  ++monthRequest;
  renderStats(data);
  renderTimeline(data);
  yearlyDashboard.render(data.years, data.genreTrends, rankings);
  dashboard.hidden = false;
  retry.hidden = true;
  likedTracks.refresh();
  status.textContent = data.tracks ? "" : "В «Мне нравится» пока нет треков.";
  if (month && data.months.some((entry) => entry.month === month)) {
    selectMonth(month);
  }
}

async function loadStats(initial = false) {
  const current = ++generation;
  ++monthRequest;
  status.textContent = initial ? "Проверяем сессию…" : "Загружаем треки и жанры…";
  retry.hidden = true;
  device.hidden = true;
  login.hidden = true;
  try {
    const profile = await api("profile");
    if (current !== generation) return;
    account.hidden = false;
    showProfile(profile);
    syncPanel.hidden = false;
    libraryTabs.hidden = false;
    selectTabFromHash();
    status.textContent = "Открываем сохранённую коллекцию…";
    const info = await checkSyncStatus(current, false);
    if (current !== generation) return;
    let data;
    try {
      data = await api("stats");
    } catch (error) {
      if (error.status !== 404) throw error;
    }
    if (current !== generation) return;
    if (data) showDashboard(data);
    if ((!data || data.needsImport) && !info?.enabled) {
      await refreshLikes();
    } else if (!data) {
      status.textContent = "Сохранённой коллекции пока нет. Ждём первую успешную синхронизацию.";
    }
  } catch (error) {
    if (current !== generation) return;
    if (error.status === 401) {
      showLogin(initial ? "" : error.message);
    } else {
      status.textContent = error.status ? error.message : "Связь прервалась. Попробуйте снова.";
      retry.hidden = false;
      account.hidden = false;
    }
  }
}

async function refreshLikes() {
  const current = generation;
  syncRefresh.disabled = true;
  showSyncFeedback("Загружаем коллекцию из Яндекс Музыки…");
  try {
    const data = await api("stats/refresh", "POST");
    if (current !== generation) return;
    showDashboard(data, true);
    showSyncFeedback();
  } catch (error) {
    if (current !== generation) return;
    if (error.status === 401) {
      showLogin(error.message);
      return;
    }
    if (dashboard.hidden) status.textContent = "Сохранённой коллекции пока нет.";
    showSyncFeedback(error.status ? error.message : "Не удалось обновить коллекцию. Попробуйте ещё раз.");
  } finally {
    if (current === generation) {
      syncRefresh.disabled = false;
      await checkSyncStatus(current, false);
    }
  }
}

async function startSyncLogin() {
  const current = generation;
  const attempt = ++syncLoginAttempt;
  const active = () => current === generation && attempt === syncLoginAttempt;
  syncEnable.disabled = true;
  showSyncFeedback("Запрашиваем код для фонового сбора…");
  function fail(error) {
    if (!active()) return;
    if (error.status === 401) {
      showLogin(error.message);
      return;
    }
    syncEnable.disabled = false;
    syncDevice.hidden = true;
    syncEnable.focus();
    showSyncFeedback(error.status ? error.message : "Связь прервалась. Запросите новый код.");
  }
  try {
    const code = await api("likes-sync/login", "POST");
    if (!active()) return;
    element("likes-sync-code").textContent = code.userCode;
    const verify = element("likes-sync-verify");
    setYandexLink(verify, code.verificationUrl);
    syncDevice.hidden = false;
    verify.focus();
    showSyncFeedback("Ждём подтверждения доступа на стороне Яндекса…");
    const poll = async () => {
      if (!active()) return;
      try {
        const result = await api("likes-sync/login/status", "POST");
        if (!active()) return;
        if (result.ready) {
          syncDevice.hidden = true;
          syncEnable.disabled = false;
          showSyncFeedback();
          await checkSyncStatus(current);
          if (active() && !syncDisable.hidden) syncDisable.focus();
        } else {
          setTimeout(poll, (result.interval || code.interval) * 1000);
        }
      } catch (error) {
        fail(error);
      }
    };
    setTimeout(poll, code.interval * 1000);
  } catch (error) {
    fail(error);
  }
}

async function disableSync() {
  const current = generation;
  syncDisable.disabled = true;
  showSyncFeedback("Выключаем фоновый сбор…");
  try {
    await api("likes-sync", "DELETE");
    if (current !== generation) return;
    showSyncFeedback("Фоновый сбор выключен. История лайков сохранена.");
    await checkSyncStatus(current);
    if (current === generation && !syncEnable.hidden) syncEnable.focus();
  } catch (error) {
    if (current !== generation) return;
    if (error.status === 401) {
      showLogin(error.message);
      return;
    }
    showSyncFeedback(error.status ? error.message : "Не удалось выключить сбор. Попробуйте ещё раз.");
  } finally {
    if (current === generation) syncDisable.disabled = false;
  }
}

async function startLogin() {
  const current = ++generation;
  device.hidden = true;
  login.hidden = false;
  login.disabled = true;
  status.textContent = "Запрашиваем код входа…";
  try {
    const data = await api("login", "POST");
    if (current !== generation) return;
    element("code").textContent = data.userCode;
    setYandexLink(element("verify"), data.verificationUrl);
    login.hidden = true;
    device.hidden = false;
    status.textContent = "Ждём подтверждения на стороне Яндекса…";
    const poll = async () => {
      if (current !== generation) return;
      try {
        const result = await api("login/status", "POST");
        if (current !== generation) return;
        if (result.ready) {
          account.hidden = false;
          await loadStats();
          return;
        }
        setTimeout(poll, data.interval * 1000);
      } catch (error) {
        if (current === generation) showLogin(error.status ? error.message : "Связь прервалась. Запросите новый код.");
      }
    };
    setTimeout(poll, data.interval * 1000);
  } catch (error) {
    if (current === generation) showLogin(error.status ? error.message : "Не удалось подключиться. Попробуйте снова.");
  }
}

avatar.addEventListener("error", () => { avatar.hidden = true; });
login.addEventListener("click", startLogin);
element("restart").addEventListener("click", startLogin);
retry.addEventListener("click", () => loadStats());
syncRefresh.addEventListener("click", refreshLikes);
syncEnable.addEventListener("click", startSyncLogin);
syncDisable.addEventListener("click", disableSync);
historyToggle.addEventListener("click", toggleHistorySync);
historySetup.addEventListener("click", () => {
  selectLibraryTab(collectionTab, true);
  if (syncEnable.hidden) element("collection").focus();
  else syncEnable.focus();
});
for (const tab of tabs) {
  tab.addEventListener("click", () => selectLibraryTab(tab, true));
  tab.addEventListener("keydown", (event) => {
    const index = tabs.indexOf(tab);
    const next = {
      ArrowLeft: tabs[(index + tabs.length - 1) % tabs.length],
      ArrowRight: tabs[(index + 1) % tabs.length],
      Home: tabs[0],
      End: tabs.at(-1),
    }[event.key];
    if (!next) return;
    event.preventDefault();
    tab.tabIndex = -1;
    next.tabIndex = 0;
    next.focus();
  });
}
window.addEventListener("hashchange", selectTabFromHash);
element("likes-sync-cancel").addEventListener("click", () => {
  ++syncLoginAttempt;
  syncDevice.hidden = true;
  syncEnable.disabled = false;
  syncEnable.focus();
  showSyncFeedback();
});
genreToggle.addEventListener("click", () => showGenres(genreToggle.getAttribute("aria-expanded") !== "true"));
allMonths.addEventListener("click", () => selectMonth(""));
earlierMonths.addEventListener("click", () => {
  monthPageEnd = Math.max(0, monthPageEnd - monthsPerPage);
  renderMonthChart();
});
laterMonths.addEventListener("click", () => {
  monthPageEnd = Math.min(overview.months.length, monthPageEnd + monthsPerPage);
  renderMonthChart();
});
logout.addEventListener("click", async () => {
  const current = ++generation;
  ++monthRequest;
  logout.disabled = true;
  try {
    await api("logout", "POST");
    showLogin();
  } catch {
    status.textContent = "Не удалось завершить сеанс. Попробуйте снова.";
    await checkSyncStatus(current, false);
  } finally {
    logout.disabled = false;
  }
});
loadStats(true);
