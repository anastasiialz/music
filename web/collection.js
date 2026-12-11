"use strict";

const collectionFilters = {
  liked: (entry) => entry.liked,
  ai: (entry) => Boolean(entry.aiLabel),
  uploaded: (entry) => entry.uploaded,
  attention: (entry) => !entry.liked || entry.changed || entry.availability === "unavailable" ||
    entry.missing?.length || entry.saved?.length,
};

function collectionLink(kind, { id, name }) {
  const linked = /^[1-9]\d*$/.test(id || "");
  const node = document.createElement(linked ? "a" : "span");
  if (linked) node.href = "https://music.yandex.ru/" + kind + "/" + id;
  node.textContent = name;
  return node;
}

function collectionTrackLink(entry) {
  const title = collectionLink("track", {
    id: entry.title ? entry.id : "",
    name: entry.title || "Трек недоступен (" + entry.id + ")",
  });
  if (!entry.uploaded || !entry.title) return title;
  const link = document.createElement("a");
  link.textContent = entry.title;
  link.href = "/api/collection/uploads/" + encodeURIComponent(entry.id);
  link.target = "_blank";
  link.rel = "noopener";
  link.title = "Открыть плейлист в Яндекс Музыке";
  return link;
}

function collectionField(label, values, saved) {
  const field = document.createElement("div");
  const term = document.createElement("dt");
  const value = document.createElement("dd");
  term.textContent = label;
  value.append(...(values.length ? values : ["—"]));
  if (saved) value.title = "Из сохранённых данных";
  field.append(term, value);
  return field;
}

function collectionTrackMeta({ artists = [], album, releaseYear, saved = [] }) {
  const credits = [];
  for (const artist of artists) {
    if (credits.length) credits.push(", ");
    credits.push(collectionLink("artist", artist));
  }
  const meta = document.createElement("dl");
  meta.className = "collection-track-meta";
  meta.append(
    collectionField("Исполнитель", credits, saved.includes("artists")),
    collectionField("Альбом", album ? [collectionLink("album", album)] : [], saved.includes("album")),
    collectionField("Год", releaseYear ? [String(releaseYear)] : [], saved.includes("year")),
  );
  return meta;
}

function collectionAIIcon(label) {
  const icon = document.createElement("span");
  icon.className = "collection-ai-icon";
  icon.setAttribute("role", "img");
  icon.setAttribute("aria-label", label);
  icon.title = label;
  icon.textContent = "✦";
  return icon;
}

function collectionTrackStatus(entry) {
  return [
    !entry.liked && "В архиве",
    entry.availability === "unavailable" && (entry.availabilitySaved ? "Ранее недоступен" : "Недоступен"),
    entry.changed && "Изменился",
  ].filter(Boolean).join(" · ");
}

function collectionTrackHeading(entry) {
  const heading = document.createElement("div");
  heading.className = "history-track-heading";
  const title = collectionTrackLink(entry);
  title.className = "collection-track-title";
  if (title.tagName === "SPAN") title.tabIndex = -1;
  if (!title.title && entry.saved?.includes("title")) title.title = "Из сохранённых данных";
  heading.append(title);
  if (entry.aiLabel) heading.append(collectionAIIcon(entry.aiLabel));
  return heading;
}

function renderCollectionTrack(entry, extra = []) {
  const row = document.createElement("li");
  const details = document.createElement("div");
  details.className = "collection-track-details history-track-text";
  details.append(collectionTrackHeading(entry));
  if (entry.title || entry.artists?.length || entry.album || entry.releaseYear || entry.coverUrl) {
    row.append(historyTrackCover(entry));
    details.append(collectionTrackMeta(entry));
    const status = [collectionTrackStatus(entry), ...extra].filter(Boolean).join(" · ");
    if (status) {
      const note = document.createElement("span");
      note.className = "history-track-meta";
      note.textContent = status;
      details.append(note);
    }
  }
  row.append(details);
  return row;
}

function renderCollectionDuplicateGroup(group) {
  const item = document.createElement("li");
  item.className = "collection-duplicate-group";
  const heading = document.createElement("h3");
  heading.textContent = group.title + " · " + group.artist;
  const versions = document.createElement("ul");
  versions.className = "history-tracks";
  for (const entry of group.tracks) {
    const version = entry.version && !entry.title.toLowerCase().includes(entry.version.toLowerCase()) ? entry.version : "";
    versions.append(renderCollectionTrack(entry, [version, entry.uploaded && "Личная загрузка"]));
  }
  item.append(heading, versions);
  return item;
}

function collectionDuplicateGroups(entries, groups) {
  const byID = new Map(entries.map((entry) => [entry.id, entry]));
  return groups.map((group) => ({ ...group, tracks: group.trackIds.map((id) => byID.get(id)) }));
}

function createCollectionTracks({ loadEntries, onUnauthorized }) {
  const list = document.getElementById("collection-track-list");
  const filters = document.querySelectorAll("#collection-track-filters button");
  const status = document.getElementById("collection-tracks-status");
  const more = document.getElementById("collection-tracks-more");
  const retry = document.getElementById("collection-tracks-retry");
  const pageSize = 50;
  const count = new Intl.NumberFormat("ru-RU");
  let active = false;
  let request, timer, entries, duplicateGroups, drawn;
  let limit = pageSize;
  let activeFilter = "liked";

  function render() {
    if (!entries) return;
    const grouped = activeFilter === "duplicates";
    const matches = grouped ? collectionDuplicateGroups(entries, duplicateGroups) : entries.filter(collectionFilters[activeFilter]);
    const visible = matches.slice(0, limit);
    const next = JSON.stringify(visible);
    if (next !== drawn) {
      const rows = visible.map((entry) => grouped ? renderCollectionDuplicateGroup(entry) : renderCollectionTrack(entry));
      list.replaceChildren(...rows);
      drawn = next;
    }
    more.hidden = matches.length <= limit;
    const total = count.format(matches.length);
    const prefix = grouped ? "Показано групп " : "Показано ";
    status.textContent = matches.length ? prefix + count.format(visible.length) + " из " + total + "." :
      entries.length ? (grouped ? "Дубли не найдены." : "Нет треков для этого фильтра.") : "Сохранённых треков пока нет.";
  }

  function stop() {
    clearTimeout(timer);
    request?.abort();
    request = undefined;
  }

  async function refresh() {
    if (!active) return;
    stop();
    const controller = new AbortController();
    request = controller;
    if (!entries) status.textContent = "Загружаем сохранённые треки…";
    try {
      const data = await loadEntries(controller.signal);
      if (controller.signal.aborted) return;
      retry.hidden = true;
      entries = data.entries;
      duplicateGroups = data.duplicateGroups || [];
      if (!list.contains(document.activeElement)) render();
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error.status === 401) {
        onUnauthorized(error.message);
        return;
      }
      status.textContent = entries ? "Не удалось обновить список. Показаны сохранённые строки." : "Не удалось открыть список треков.";
      retry.hidden = false;
    }
    if (!controller.signal.aborted) {
      timer = setTimeout(() => {
        if (!document.hidden) refresh();
      }, 30000);
    }
  }

  function selectFilter(filter) {
    activeFilter = filter;
    for (const button of filters) button.setAttribute("aria-pressed", String(button.dataset.filter === filter));
    limit = pageSize;
    render();
  }

  for (const button of filters) button.addEventListener("click", () => selectFilter(button.dataset.filter));
  more.addEventListener("click", () => {
    const previousLength = list.children.length;
    limit += pageSize;
    render();
    list.children[previousLength]?.querySelector(".collection-track-title")?.focus();
  });
  retry.addEventListener("click", refresh);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refresh();
  });
  return {
    refresh,
    selectFilter,
    activate(next) {
      if (active === next) return;
      active = next;
      if (active) refresh();
      else stop();
    },
    reset() {
      active = false;
      stop();
      entries = duplicateGroups = drawn = undefined;
      selectFilter("liked");
      list.replaceChildren();
      status.textContent = "";
      retry.hidden = more.hidden = true;
    },
  };
}
