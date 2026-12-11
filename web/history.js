"use strict";

function historyTrackLink({ id, title }) {
  const link = document.createElement("a");
  link.className = "history-track-link";
  link.href = "https://music.yandex.ru/track/" + encodeURIComponent(id);
  const label = document.createElement("span");
  label.className = "history-track-title";
  label.textContent = title || "Трек № " + id;
  link.append(label);
  return link;
}

function createListeningHistory({ loadPage, onUnauthorized }) {
  const feed = document.getElementById("history-feed");
  const status = document.getElementById("history-feed-status");
  const more = document.getElementById("history-more");
  const reload = document.getElementById("history-reload");
  const dayLabel = new Intl.DateTimeFormat("ru-RU", { dateStyle: "long", timeZone: "UTC" });
  const sources = new Map([
    ["album", "Альбом"],
    ["artist", "Страница артиста"],
    ["playlist", "Плейлист"],
    ["track", "Трек"],
    ["wave", "Моя волна"],
  ]);
  let active = false;
  let pending = false;
  let loaded = false;
  let pages = 0;
  let cursor;
  let latestImport;
  let shownImport;
  let request = 0;
  let day;
  let list;

  function clearFeed() {
    feed.replaceChildren();
    day = list = undefined;
  }

  function append(entries) {
    let firstLink;
    for (const entry of entries) {
      if (entry.day !== day) {
        day = entry.day;
        const group = document.createElement("section");
        group.className = "history-day";
        const heading = document.createElement("h3");
        const date = document.createElement("time");
        date.dateTime = day;
        date.textContent = dayLabel.format(new Date(day));
        heading.append(date);
        list = document.createElement("ul");
        list.className = "history-tracks";
        group.append(heading, list);
        feed.append(group);
      }
      const row = document.createElement("li");
      const details = document.createElement("div");
      details.className = "track-details";
      const link = historyTrackLink(entry);
      firstLink ??= link;
      details.append(link);
      if (entry.artists?.length) {
        const artists = document.createElement("span");
        artists.textContent = entry.artists.join(", ");
        link.append(artists);
      }
      row.append(details);
      if (entry.source) {
        const source = document.createElement("span");
        source.className = "history-track-source";
        source.textContent = sources.get(entry.source) || "Другой источник";
        row.append(source);
      }
      list.append(row);
    }
    return firstLink;
  }

  async function load(older = false) {
    if (pending || (older && !cursor)) return;
    const id = ++request;
    const importAtStart = latestImport;
    const focusNew = older && document.activeElement === more;
    pending = reload.disabled = more.disabled = true;
    status.textContent = older ? "Загружаем ещё записи…" : "Загружаем историю…";
    let completed = false;
    try {
      const page = await loadPage(older ? cursor : "");
      if (id !== request) return;
      if (!older) {
        clearFeed();
        pages = 0;
        shownImport = importAtStart;
      }
      const firstLink = append(page.entries);
      loaded = completed = true;
      pages++;
      cursor = page.nextCursor;
      status.textContent = !list ? "Сохранённых прослушиваний пока нет." : "";
      if (focusNew && active && (document.activeElement === more || document.activeElement === document.body)) {
        firstLink?.focus();
      }
      more.hidden = !cursor;
      reload.hidden = false;
    } catch (error) {
      if (id !== request) return;
      if (error.status === 401) {
        onUnauthorized(error.message);
        return;
      }
      status.textContent = error.status ? error.message : "Не удалось загрузить историю. Попробуйте ещё раз.";
      if (!older) reload.hidden = false;
    } finally {
      if (id === request) {
        pending = reload.disabled = more.disabled = false;
        if (completed && active && pages === 1 && latestImport !== shownImport) void load();
      }
    }
  }

  more.addEventListener("click", () => load(true));
  reload.addEventListener("click", () => load());
  return {
    activate(show) {
      active = show;
      if (active && (!loaded || latestImport !== shownImport)) void load();
    },
    observeImport(lastSuccess) {
      if (latestImport === lastSuccess) return;
      latestImport = lastSuccess;
      if (active && pages <= 1) void load();
    },
    reset() {
      ++request;
      active = pending = loaded = false;
      pages = 0;
      cursor = latestImport = shownImport = undefined;
      more.disabled = reload.disabled = false;
      more.hidden = reload.hidden = true;
      status.textContent = "";
      clearFeed();
    },
  };
}

function createListeningStats({ loadStats, onUnauthorized }) {
  const get = (id) => document.getElementById("history-" + id);
  const month = get("stats-month");
  const year = get("stats-year");
  const status = get("stats-status");
  const gap = get("stats-gap");
  const retry = get("stats-retry");
  const metrics = get("stats-metrics");
  const rankings = get("stats-rankings");
  const calendar = new Intl.DateTimeFormat("ru-RU", { year: "numeric", month: "2-digit", timeZone: "Europe/Moscow" });
  const date = new Intl.DateTimeFormat("ru-RU", { dateStyle: "medium", timeZone: "UTC" });
  const number = new Intl.NumberFormat("ru-RU");
  const share = new Intl.NumberFormat("ru-RU", { style: "percent", maximumFractionDigits: 1 });
  let active = false;
  let stale = true;
  let lastImport;
  let request;

  function resetPeriod() {
    const parts = Object.fromEntries(calendar.formatToParts().map(({ type, value }) => [type, value]));
    year.value = parts.year;
    month.value = parts.month;
  }

  function renderRanking(target, rows, detail, total) {
    const items = rows.map((entry) => {
      const item = document.createElement("li");
      const row = document.createElement("div");
      row.className = "rank-row";
      const label = entry.id ? historyTrackLink(entry) : document.createElement("span");
      label.classList.add("rank-name");
      if (!entry.id) label.textContent = entry.name;
      const value = document.createElement("span");
      value.className = "rank-value";
      value.textContent = number.format(entry.count);
      if (total) value.textContent += " · " + share.format(entry.count / total);
      row.append(label, value);
      item.append(row);
      if (detail) {
        const summary = document.createElement("div");
        summary.className = "history-rank-detail";
        summary.textContent = detail(entry);
        item.append(summary);
      }
      return item;
    });
    get(target).replaceChildren(...items);
  }

  function render(stats) {
    const day = (value) => date.format(new Date(value));
    status.textContent = !stats.from ? "За выбранный период в истории нет записей." :
      "Доступные записи за " + (stats.from === stats.to ? day(stats.from) : `${day(stats.from)} — ${day(stats.to)}`);
    gap.textContent = stats.gapAfter ?
      `Между ${day(stats.gapAfter)} и ${day(stats.gapBefore)} история может быть неполной.` : "";
    gap.hidden = !stats.gapAfter;
    get("record-count").textContent = number.format(stats.records);
    get("track-count").textContent = number.format(stats.trackCount);
    get("day-count").textContent = number.format(stats.dayCount);
    renderRanking("track-rank", stats.tracks, (entry) => "Дней с треком · " + number.format(entry.days));
    renderRanking("artist-rank", stats.artists, (entry) => "Разных треков · " + number.format(entry.tracks));
    renderRanking("genre-rank", stats.genres, null, stats.records);
    get("artist-rank-empty").hidden = stats.artists.length > 0;
    metrics.hidden = false;
    rankings.hidden = stats.records === 0;
  }

  async function load() {
    request?.abort();
    request = undefined;
    retry.hidden = metrics.hidden = rankings.hidden = gap.hidden = true;
    if (!year.validity.valid) {
      status.textContent = "Введите год от 1 до 9999.";
      return;
    }
    const period = year.valueAsNumber.toString().padStart(4, "0") + (month.value ? "-" + month.value : "");
    const current = new AbortController();
    request = current;
    stale = false;
    status.textContent = "Загружаем статистику прослушиваний…";
    try {
      const stats = await loadStats(period, current.signal);
      if (request === current) render(stats);
    } catch (error) {
      if (request !== current) return;
      if (error.status === 401) {
        onUnauthorized(error.message);
        return;
      }
      stale = true;
      status.textContent = error.status ? error.message : "Не удалось загрузить статистику. Попробуйте ещё раз.";
      retry.hidden = false;
    } finally {
      if (request === current) request = undefined;
    }
  }

  resetPeriod();
  month.addEventListener("change", load);
  year.addEventListener("change", load);
  retry.addEventListener("click", load);
  return {
    activate(show) {
      active = show;
      if (active && stale && !request) void load();
    },
    observeImport(lastSuccess) {
      if (lastSuccess === lastImport) return;
      lastImport = lastSuccess;
      stale = true;
      if (active) void load();
    },
    reset() {
      request?.abort();
      request = lastImport = undefined;
      active = false;
      stale = true;
      retry.hidden = metrics.hidden = rankings.hidden = gap.hidden = true;
      status.textContent = gap.textContent = "";
      for (const id of ["track-rank", "artist-rank", "genre-rank"]) get(id).replaceChildren();
      for (const id of ["record-count", "track-count", "day-count"]) get(id).textContent = "";
      resetPeriod();
    },
  };
}
