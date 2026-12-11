"use strict";

const collectionFilters = {
  liked: (entry) => entry.liked,
  missing: (entry) => entry.liked && entry.missing?.length,
  unavailable: (entry) => entry.availability === "unavailable",
  changed: (entry) => entry.changed,
  removed: (entry) => !entry.liked,
  all: () => true,
};

const collectionFields = { title: "название", artists: "исполнители", album: "альбом", cover: "обложка", year: "год" };
const collectionAIText = { full: "Создан с ИИ", partial: "Частично ИИ", possible: "Возможно, ИИ" };

function collectionLink(kind, { id, name }) {
  const linked = /^[1-9]\d*$/.test(id || "");
  const node = document.createElement(linked ? "a" : "span");
  if (linked) node.href = "https://music.yandex.ru/" + kind + "/" + id;
  node.textContent = name;
  return node;
}

function collectionTrackMeta({ artists = [], album, releaseYear }) {
  const meta = document.createElement("span");
  meta.className = "history-track-meta";
  artists.forEach((artist, index) => {
    if (index) meta.append(", ");
    meta.append(collectionLink("artist", artist));
  });
  if (album) {
    if (meta.hasChildNodes()) meta.append(" · ");
    meta.append(collectionLink("album", album));
  }
  if (releaseYear) meta.append((meta.hasChildNodes() ? " · " : "") + releaseYear);
  return meta;
}

function collectionAvailability({ availability, availabilitySaved }) {
  if (availability === "unknown") return "Доступность неизвестна";
  if (availability === "unavailable") return availabilitySaved ? "Ранее отмечен недоступным" : "Недоступен по данным Яндекса";
}

function collectionFieldNote(fields, prefix) {
  if (!fields?.length) return;
  if (fields.includes("card")) return "Нет карточки в последней загрузке";
  return prefix + fields.map((key) => collectionFields[key]).join(", ");
}

function collectionTrackNotes(entry) {
  return [
    !entry.liked && "Исчез из «Мне нравится»",
    collectionAvailability(entry),
    entry.changed && "Изменился в каталоге",
    collectionFieldNote(entry.missing, "Нет в последнем ответе — "),
    collectionFieldNote(entry.saved, "Из сохранённых данных — "),
    { unknown: "Нет сведений об ИИ", none: "Без метки ИИ" }[entry.aiState],
  ].filter(Boolean).join(" · ");
}

function renderCollectionTrack(entry) {
  const row = document.createElement("li");
  const details = document.createElement("div");
  details.className = "history-track-text";
  const heading = document.createElement("div");
  heading.className = "history-track-heading";
  const title = collectionLink("track", { id: entry.id, name: entry.title || "Трек № " + entry.id });
  title.className = "history-track-title";
  heading.append(title);
  if (entry.aiLabel) heading.append(historyAIBadge(entry.aiLabel, collectionAIText[entry.aiState] || entry.aiLabel));
  const notes = document.createElement("span");
  notes.className = "history-track-meta";
  notes.textContent = collectionTrackNotes(entry);
  details.append(heading, collectionTrackMeta(entry), notes);
  row.append(historyTrackCover(entry), details);
  return row;
}

function createCollectionTracks({ loadEntries, onUnauthorized }) {
  const list = document.getElementById("collection-track-list");
  const catalog = document.getElementById("collection-catalog-filter");
  const ai = document.getElementById("collection-ai-filter");
  const status = document.getElementById("collection-tracks-status");
  const more = document.getElementById("collection-tracks-more");
  const retry = document.getElementById("collection-tracks-retry");
  const pageSize = 50;
  const count = new Intl.NumberFormat("ru-RU");
  let active = false;
  let request, timer, entries, drawn;
  let limit = pageSize;

  function render() {
    if (!entries) return;
    const matchesCatalog = collectionFilters[catalog.value];
    const matches = entries.filter((entry) => matchesCatalog(entry) && (!ai.value || entry.aiState === ai.value));
    const visible = matches.slice(0, limit);
    const next = JSON.stringify(visible);
    if (next !== drawn) {
      list.replaceChildren(...visible.map(renderCollectionTrack));
      drawn = next;
    }
    more.hidden = matches.length <= limit;
    const total = count.format(matches.length);
    status.textContent = matches.length ? "Показано " + count.format(visible.length) + " из " + total + "." :
      entries.length ? "Нет треков с такими фильтрами." : "Сохранённых треков пока нет.";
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

  function changeFilters() {
    limit = pageSize;
    render();
  }

  catalog.addEventListener("change", changeFilters);
  ai.addEventListener("change", changeFilters);
  more.addEventListener("click", () => {
    const previousLength = list.children.length;
    limit += pageSize;
    render();
    list.children[previousLength]?.querySelector("a")?.focus();
  });
  retry.addEventListener("click", refresh);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refresh();
  });
  return {
    refresh,
    activate(next) {
      if (active === next) return;
      active = next;
      if (active) refresh();
      else stop();
    },
    reset() {
      active = false;
      stop();
      entries = drawn = undefined;
      limit = pageSize;
      catalog.value = "liked";
      ai.value = "";
      list.replaceChildren();
      status.textContent = "";
      retry.hidden = more.hidden = true;
    },
  };
}
