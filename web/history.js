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

function createHistoryPeriodFeed(feed, navigation, choosePeriod) {
  const [earlier, later] = navigation.querySelectorAll("button");
  const number = new Intl.NumberFormat("ru-RU");
  const month = new Intl.DateTimeFormat("ru-RU", { month: "long", timeZone: "UTC" });

  function updateNavigation() {
    const end = feed.scrollWidth - feed.clientWidth;
    navigation.hidden = end < 2;
    earlier.disabled = feed.scrollLeft < 1;
    later.disabled = feed.scrollLeft >= end - 1;
  }

  earlier.addEventListener("click", () => feed.scrollBy({ left: -feed.clientWidth }));
  later.addEventListener("click", () => feed.scrollBy({ left: feed.clientWidth }));
  feed.addEventListener("scroll", updateNavigation, { passive: true });
  new ResizeObserver(updateNavigation).observe(feed);

  feed.addEventListener("focusin", (event) => {
    if (!event.target.dataset.period) return;
    feed.querySelector('[tabindex="0"]')?.setAttribute("tabindex", "-1");
    event.target.tabIndex = 0;
  });
  feed.addEventListener("keydown", (event) => {
    if (!event.target.dataset.period) return;
    const next = {
      ArrowLeft: event.target.previousElementSibling,
      ArrowRight: event.target.nextElementSibling,
      Home: feed.firstElementChild,
      End: feed.lastElementChild,
    }[event.key];
    if (next) {
      event.preventDefault();
      next.focus();
    }
  });
  feed.addEventListener("click", (event) => {
    const button = event.target.closest("button[data-period]");
    if (button) choosePeriod(button.dataset.period);
  });

  return {
    render(rows) {
      const oldScroll = feed.scrollLeft;
      const atEnd = feed.scrollWidth - feed.clientWidth - oldScroll < 2;
      const focusedPeriod = feed.contains(document.activeElement) && document.activeElement.dataset.period;
      const tabPeriod = feed.querySelector('[tabindex="0"]')?.dataset.period;
      const peak = rows.reduce((current, row) => Math.max(current, row.records), 1);
      const cards = rows.map(({ period, records, leader }) => {
        const card = document.createElement("button");
        card.type = "button";
        card.className = "year-card";
        card.dataset.period = period;
        card.tabIndex = -1;
        const label = document.createElement("strong");
        const isMonth = period.length === 7;
        const name = isMonth ? month.format(new Date(period + "-01T00:00:00Z")) : period;
        label.textContent = isMonth ? name.charAt(0).toUpperCase() + name.slice(1) + " " + period.slice(0, 4) : name;
        const volume = document.createElement("span");
        volume.className = "year-likes";
        volume.textContent = number.format(records);
        const figure = document.createElement("span");
        figure.className = "month-figure";
        figure.setAttribute("aria-hidden", "true");
        const bar = document.createElement("span");
        bar.className = "month-bar";
        bar.style.height = (records / peak * 100) + "%";
        figure.append(bar);
        const track = document.createElement("span");
        track.className = "year-leader";
        track.textContent = leader ? leader.title || "Трек № " + leader.id : "";
        if (leader) track.title = track.textContent;
        card.setAttribute("aria-label", label.textContent + ", записей " + volume.textContent +
          (leader ? ", топ-трек " + track.textContent : ""));
        card.append(label, volume, figure, track);
        return card;
      });
      feed.replaceChildren(...cards);
      feed.scrollLeft = atEnd ? feed.scrollWidth : oldScroll;
      const tabCard = cards.find(card => card.dataset.period === tabPeriod) || cards.at(-1);
      if (tabCard) tabCard.tabIndex = 0;
      cards.find(card => card.dataset.period === focusedPeriod)?.focus({ preventScroll: true });
      updateNavigation();
    },
  };
}

function fillHistoryPeriods(rows) {
  if (!rows.length) return rows;
  const isMonth = rows[0].period.length === 7;
  const suffix = isMonth ? "-01T00:00:00Z" : "-01-01T00:00:00Z";
  const start = new Date(rows[0].period + suffix);
  const end = new Date(rows.at(-1).period + suffix);
  const byPeriod = new Map(rows.map(row => [row.period, row]));
  const periods = [];
  for (let day = start; day <= end;) {
    const period = day.toISOString().slice(0, isMonth ? 7 : 4);
    periods.push(byPeriod.get(period) || { period, records: 0 });
    if (isMonth) day.setUTCMonth(day.getUTCMonth() + 1);
    else day.setUTCFullYear(day.getUTCFullYear() + 1);
  }
  return periods;
}

function createListeningStats({ loadPeriods, loadStats, onUnauthorized }) {
  const get = (id) => document.getElementById("history-" + id);
  const periods = get("periods");
  const periodsStatus = get("periods-status");
  const periodsRetry = get("periods-retry");
  const periodHeading = get("stats-period");
  const status = get("stats-status");
  const gap = get("stats-gap");
  const retry = get("stats-retry");
  const metrics = get("stats-metrics");
  const rankings = get("stats-rankings");
  const month = new Intl.DateTimeFormat("ru-RU", { year: "numeric", month: "long", timeZone: "UTC" });
  const date = new Intl.DateTimeFormat("ru-RU", { dateStyle: "medium", timeZone: "UTC" });
  const number = new Intl.NumberFormat("ru-RU");
  const share = new Intl.NumberFormat("ru-RU", { style: "percent", maximumFractionDigits: 1 });
  let active = false;
  let stale = true;
  let lastImport;
  let selected;
  let periodsRequest;
  let request;
  const monthFeed = createHistoryPeriodFeed(get("months-feed"), get("months-navigation"), select);
  const yearFeed = createHistoryPeriodFeed(get("years-feed"), get("years-navigation"), select);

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
    retry.hidden = metrics.hidden = rankings.hidden = gap.hidden = true;
    const current = new AbortController();
    request = current;
    status.textContent = "Загружаем сводку…";
    try {
      const stats = await loadStats(selected, current.signal);
      if (request === current) render(stats);
    } catch (error) {
      if (request !== current) return;
      if (error.status === 401) {
        onUnauthorized(error.message);
        return;
      }
      status.textContent = error.status ? error.message : "Не удалось загрузить статистику. Попробуйте ещё раз.";
      retry.hidden = false;
    } finally {
      if (request === current) request = undefined;
    }
  }

  function select(period) {
    selected = period;
    for (const card of periods.querySelectorAll("button[data-period]")) {
      card.setAttribute("aria-pressed", String(card.dataset.period === period));
    }
    const label = period.length === 7 ? month.format(new Date(period + "-01T00:00:00Z")) : period + " год";
    periodHeading.textContent = label.charAt(0).toUpperCase() + label.slice(1);
    periodHeading.hidden = false;
    void load();
  }

  async function loadOverview() {
    periodsRequest?.abort();
    const current = new AbortController();
    periodsRequest = current;
    stale = false;
    periodsRetry.hidden = true;
    if (periods.hidden) periodsStatus.textContent = "Загружаем историю по месяцам и годам…";
    try {
      const data = await loadPeriods(current.signal);
      if (current !== periodsRequest) return;
      if (!active) {
        stale = true;
        return;
      }
      periods.hidden = !data.months.length;
      if (periods.hidden) {
        periodsStatus.textContent = "Сохранённых прослушиваний пока нет.";
        return;
      }
      periodsStatus.textContent = "";
      const months = fillHistoryPeriods(data.months);
      const years = fillHistoryPeriods(data.years);
      monthFeed.render(months);
      yearFeed.render(years);
      const exists = [...months, ...years].some(row => row.period === selected);
      select(exists ? selected : data.months.at(-1).period);
    } catch (error) {
      if (current !== periodsRequest) return;
      if (error.status === 401) {
        onUnauthorized(error.message);
        return;
      }
      stale = true;
      periodsStatus.textContent = error.status ? error.message : "Не удалось загрузить ленты истории.";
      periodsRetry.hidden = false;
    } finally {
      if (current === periodsRequest) periodsRequest = undefined;
    }
  }

  retry.addEventListener("click", load);
  periodsRetry.addEventListener("click", loadOverview);
  return {
    activate(show) {
      active = show;
      if (active && stale && !periodsRequest) void loadOverview();
    },
    observeImport(lastSuccess) {
      if (lastSuccess === lastImport) return;
      lastImport = lastSuccess;
      stale = true;
      if (active) void loadOverview();
    },
    reset() {
      request?.abort();
      periodsRequest?.abort();
      request = periodsRequest = lastImport = selected = undefined;
      active = false;
      stale = true;
      periods.hidden = periodsRetry.hidden = periodHeading.hidden = true;
      retry.hidden = metrics.hidden = rankings.hidden = gap.hidden = true;
      periodsStatus.textContent = periodHeading.textContent = status.textContent = gap.textContent = "";
      get("months-feed").replaceChildren();
      get("years-feed").replaceChildren();
      for (const id of ["track-rank", "artist-rank", "genre-rank"]) get(id).replaceChildren();
      for (const id of ["record-count", "track-count", "day-count"]) get(id).textContent = "";
    },
  };
}
