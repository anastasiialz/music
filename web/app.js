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

async function api(path, method = "GET") {
  const response = await fetch("/api/" + path, { method, cache: "no-store" });
  if (response.status === 204) return {};
  const data = await response.json();
  if (!response.ok) {
    const error = new Error(data.message);
    error.status = response.status;
    throw error;
  }
  return data;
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
  ++monthRequest;
  device.hidden = true;
  dashboard.hidden = true;
  account.hidden = true;
  showProfile();
  retry.hidden = true;
  login.hidden = false;
  login.disabled = false;
  status.textContent = message;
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
    if (entry.title) title.href = "https://music.yandex.ru/track/" + encodeURIComponent(entry.id);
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
    status.textContent = "Загружаем треки и жанры…";
    const data = await api("stats");
    if (current !== generation) return;
    renderStats(data);
    renderTimeline(data);
    yearlyDashboard.render(data.years, data.genreTrends, rankings);
    dashboard.hidden = false;
    status.textContent = data.tracks ? "" : "В «Мне нравится» пока нет треков.";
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
    element("verify").href = data.verificationUrl;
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
  ++generation;
  ++monthRequest;
  logout.disabled = true;
  try {
    await api("logout", "POST");
    showLogin();
  } catch {
    status.textContent = "Не удалось завершить сеанс. Попробуйте снова.";
  } finally {
    logout.disabled = false;
  }
});
loadStats(true);
