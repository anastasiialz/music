"use strict";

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
      const link = document.createElement("a");
      link.className = "history-track-link";
      link.href = "https://music.yandex.ru/track/" + encodeURIComponent(entry.id);
      const title = document.createElement("span");
      title.className = "history-track-title";
      title.textContent = entry.title || "Трек № " + entry.id;
      link.append(title);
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
