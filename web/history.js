"use strict";

const historyAILabels = new Map([
  ["Трек полностью создан с использованием ИИ", "Создан с ИИ"],
  ["Трек частично создан с использованием ИИ", "Частично ИИ"],
  ["Возможно, трек создан с использованием ИИ", "Возможно, ИИ"],
]);

function historyAIBadge(label, caption = historyAILabels.get(label) || label) {
  const badge = document.createElement("span");
  badge.className = "history-track-ai";
  badge.textContent = caption;
  badge.title = label;
  return badge;
}

function historyTrackLink({ id, title }) {
  const link = document.createElement("a");
  link.className = "history-track-link";
  setYandexLink(link, "https://music.yandex.ru/track/" + encodeURIComponent(id));
  const label = document.createElement("span");
  label.className = "history-track-title";
  label.textContent = title || "Трек № " + id;
  link.append(label);
  return link;
}

function createListeningHistory({ loadPage, loadAIUsage, onUnauthorized }) {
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
  const aiLookups = new Map();
  let aiController = new AbortController();
  const aiObserver = new IntersectionObserver((entries) => {
    for (const { target, isIntersecting } of entries) {
      if (!isIntersecting || !target.isConnected) continue;
      aiObserver.unobserve(target);
      const id = target.dataset.trackId;
      if (!id) continue;
      delete target.dataset.trackId;
      let result = aiLookups.get(id);
      if (!result) {
        result = loadAIUsage(id, aiController.signal);
        aiLookups.set(id, result);
      }
      result.then(({ label }) => {
        if (!label || !target.isConnected) return;
        target.append(historyAIBadge(label));
      }, () => {
        if (aiLookups.get(id) === result) aiLookups.delete(id);
      });
    }
  });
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
    aiObserver.disconnect();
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
      const link = historyTrackLink(entry);
      firstLink ??= link;
      const details = document.createElement("span");
      details.className = "history-track-text";
      const heading = document.createElement("span");
      heading.className = "history-track-heading";
      heading.append(link.firstElementChild);
      details.append(heading);
      const meta = [entry.artists?.join(", "), entry.releaseYear].filter(Boolean);
      if (meta.length) {
        const subtitle = document.createElement("span");
        subtitle.className = "history-track-meta";
        subtitle.textContent = meta.join(" · ");
        details.append(subtitle);
      }
      link.append(historyTrackCover(entry), details);
      row.append(link);
      if (entry.source) {
        const source = document.createElement("span");
        source.className = "history-track-source";
        source.textContent = sources.get(entry.source) || "Другой источник";
        row.append(source);
      }
      list.append(row);
      if (/^\d+(?::\d+)?$/.test(entry.id)) {
        heading.dataset.trackId = entry.id.split(":")[0];
        aiObserver.observe(heading);
      }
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
      aiController.abort();
      aiController = new AbortController();
      aiLookups.clear();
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

function historyTrackCover({ coverUrl }) {
  const cover = document.createElement("span");
  cover.className = "history-cover";
  cover.setAttribute("aria-hidden", "true");
  if (coverUrl) {
    const image = document.createElement("img");
    image.alt = "";
    image.width = image.height = 44;
    image.loading = "lazy";
    image.decoding = "async";
    image.addEventListener("error", () => image.remove(), { once: true });
    image.src = coverUrl;
    cover.append(image);
  }
  return cover;
}

function createHistoryPeriodFeed(feed, choosePeriod, formatRecords) {
  const month = new Intl.DateTimeFormat("ru-RU", { month: "short", timeZone: "UTC" });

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
    render(rows, selected, scroll) {
      const focusedPeriod = feed.contains(document.activeElement) && document.activeElement.dataset.period;
      const cards = document.createDocumentFragment();
      for (const { period, records, leader } of rows) {
        const card = document.createElement("button");
        card.type = "button";
        card.className = "year-card";
        card.dataset.period = period;
        card.tabIndex = period === selected ? 0 : -1;
        const heading = document.createElement("span");
        heading.className = "year-card-heading";
        const metrics = document.createElement("span");
        metrics.className = "year-card-metrics";
        const label = document.createElement("strong");
        const isMonth = period.length === 7;
        const name = isMonth ? month.format(new Date(period + "-01T00:00:00Z")) : "";
        const capitalized = name.charAt(0).toUpperCase() + name.slice(1);
        label.textContent = isMonth ? capitalized + " " + period.slice(0, 4) : period;
        const volume = document.createElement("span");
        volume.className = "year-likes";
        volume.textContent = formatRecords(records);
        metrics.append(label, volume);
        heading.append(metrics);
        const track = document.createElement("span");
        track.className = "year-leader";
        if (leader) {
          track.textContent = leader.title || "Трек № " + leader.id;
          track.title = track.textContent;
          heading.append(historyTrackCover(leader));
        }
        card.setAttribute("aria-label", label.textContent + ", " + volume.textContent +
          (leader ? ", топ-трек " + track.textContent : ""));
        card.append(heading, track);
        cards.append(card);
      }
      const focus = focusedPeriod && [...cards.children].find(card => card.dataset.period === focusedPeriod);
      feed.replaceChildren(cards);
      feed.scrollLeft = scroll ?? feed.scrollWidth;
      if (focus) focus.focus({ preventScroll: true });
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
  const feed = get("period-feed");
  const modeSwitch = get("period-mode");
  const views = new Map([...modeSwitch.querySelectorAll("button")].map(button => [
    button.dataset.mode, { button, rows: [], selected: null, scroll: null },
  ]));
  const periodsStatus = get("periods-status");
  const periodsRetry = get("periods-retry");
  const summary = get("stats-summary");
  const periodHeading = get("stats-period");
  const cover = get("stats-cover");
  const leaderCaption = get("stats-leader");
  const status = get("stats-status");
  const gap = get("stats-gap");
  const retry = get("stats-retry");
  const metrics = get("stats-metrics");
  const rankings = get("stats-rankings");
  const month = new Intl.DateTimeFormat("ru-RU", { year: "numeric", month: "long", timeZone: "UTC" });
  const date = new Intl.DateTimeFormat("ru-RU", {
    day: "2-digit", month: "2-digit", year: "numeric", timeZone: "UTC",
  });
  const number = new Intl.NumberFormat("ru-RU");
  const plural = new Intl.PluralRules("ru-RU");
  const share = new Intl.NumberFormat("ru-RU", { style: "percent", maximumFractionDigits: 1 });
  let mode = "months";
  let active = false;
  let stale = true;
  let lastImport;
  let periodsRequest;
  let request;
  const periodFeed = createHistoryPeriodFeed(feed, select, formatRecords);

  function formatQuantity(count, units) {
    const noun = units[{ one: 0, few: 1, many: 2, other: 2 }[plural.select(count)]];
    return number.format(count) + " " + noun;
  }

  function formatRecords(count) {
    return formatQuantity(count, ["запись", "записи", "записей"]);
  }

  function renderRanking(target, rows, detail, total) {
    const scale = total || rows[0]?.count || 1;
    const items = rows.slice(0, 3).map((entry) => {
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
      if (detail) value.textContent += " · " + detail(entry);
      row.append(label, value);
      item.append(row);
      const gauge = document.createElement("div");
      gauge.className = "bar";
      gauge.setAttribute("aria-hidden", "true");
      const bar = document.createElement("i");
      bar.style.width = (entry.count / scale * 100) + "%";
      gauge.append(bar);
      item.append(gauge);
      return item;
    });
    get(target).replaceChildren(...items);
  }

  function render(stats) {
    const day = (value) => date.format(new Date(value));
    status.textContent = !stats.from ? "За выбранный период в истории нет записей." :
      "Записи за " + (stats.from === stats.to ? day(stats.from) : `${day(stats.from)} — ${day(stats.to)}`);
    gap.textContent = stats.gapAfter ?
      `Возможный пробел между ${day(stats.gapAfter)} и ${day(stats.gapBefore)}` : "";
    gap.hidden = !stats.gapAfter;
    get("record-count").textContent = number.format(stats.records);
    get("track-count").textContent = number.format(stats.trackCount);
    get("day-count").textContent = number.format(stats.dayCount);
    renderRanking("track-rank", stats.tracks, (entry) => formatQuantity(entry.days, ["день", "дня", "дней"]));
    renderRanking("artist-rank", stats.artists, (entry) => formatQuantity(entry.tracks, ["трек", "трека", "треков"]));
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
      const stats = await loadStats(views.get(mode).selected, current.signal);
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
    const view = views.get(mode);
    const row = view.rows.find(item => item.period === period);
    if (!row) return;
    view.selected = period;
    for (const card of feed.children) {
      card.setAttribute("aria-pressed", String(card.dataset.period === period));
    }
    const label = period.length === 7 ? month.format(new Date(period + "-01T00:00:00Z")) : period + " год";
    periodHeading.textContent = label.charAt(0).toUpperCase() + label.slice(1);
    leaderCaption.replaceChildren();
    cover.replaceChildren();
    cover.hidden = leaderCaption.hidden = !row.leader;
    if (row.leader) {
      cover.append(historyTrackCover(row.leader));
      leaderCaption.append(historyTrackLink(row.leader), " · ", formatRecords(row.leader.count));
    }
    summary.hidden = false;
    void load();
  }

  function rememberScroll() {
    if (!feed.clientWidth) return;
    const end = feed.scrollWidth - feed.clientWidth;
    views.get(mode).scroll = end - feed.scrollLeft < 2 ? null : feed.scrollLeft;
  }

  function renderMode() {
    for (const [key, view] of views) {
      view.button.setAttribute("aria-pressed", String(key === mode));
    }
    const view = views.get(mode);
    const row = view.rows.find(item => item.period === view.selected) || view.rows.at(-1);
    feed.setAttribute("aria-label", mode === "months" ? "Выбрать месяц" : "Выбрать год");
    periodFeed.render(view.rows, row.period, view.scroll);
    select(row.period);
  }

  async function loadOverview() {
    periodsRequest?.abort();
    const current = new AbortController();
    periodsRequest = current;
    stale = false;
    periodsRetry.hidden = true;
    if (feed.hidden) periodsStatus.textContent = "Загружаем историю по месяцам и годам…";
    try {
      const data = await loadPeriods(current.signal);
      if (current !== periodsRequest) return;
      if (!active) {
        stale = true;
        return;
      }
      if (!data.months.length) {
        request?.abort();
        request = undefined;
        modeSwitch.hidden = feed.hidden = summary.hidden = rankings.hidden = gap.hidden = retry.hidden = true;
        status.textContent = "";
        periodsStatus.textContent = "Сохранённых прослушиваний пока нет.";
        return;
      }
      rememberScroll();
      modeSwitch.hidden = feed.hidden = false;
      periodsStatus.textContent = "";
      for (const [key, view] of views) view.rows = fillHistoryPeriods(data[key]);
      renderMode();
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
  for (const [key, view] of views) {
    view.button.addEventListener("click", () => {
      if (key === mode) return;
      rememberScroll();
      mode = key;
      renderMode();
    });
  }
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
      request = periodsRequest = lastImport = undefined;
      active = false;
      stale = true;
      mode = "months";
      for (const view of views.values()) {
        view.rows = [];
        view.selected = view.scroll = null;
      }
      feed.hidden = modeSwitch.hidden = periodsRetry.hidden = summary.hidden = true;
      retry.hidden = metrics.hidden = rankings.hidden = gap.hidden = true;
      periodsStatus.textContent = periodHeading.textContent = status.textContent = gap.textContent = "";
      feed.replaceChildren();
      cover.replaceChildren();
      leaderCaption.replaceChildren();
      for (const id of ["track-rank", "artist-rank", "genre-rank"]) get(id).replaceChildren();
      for (const id of ["record-count", "track-count", "day-count"]) get(id).textContent = "";
    },
  };
}
