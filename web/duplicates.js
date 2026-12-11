"use strict";

function duplicateLocationLink(name, href) {
  const link = document.createElement("a");
  link.textContent = name;
  link.href = href;
  link.target = "_blank";
  link.rel = "noopener";
  return link;
}

function renderDuplicateTrack(track) {
  const row = document.createElement("li");
  const details = document.createElement("div");
  details.className = "duplicate-track-details";
  const tags = [];
  if (track.uploaded) tags.push("Личная загрузка");
  if (track.album?.name) tags.push(track.album.name);
  if (track.releaseYear) tags.push(String(track.releaseYear));
  if (track.library === "liked") tags.push("В «Мне нравится»");
  if (track.library === "archive") tags.push("В архиве");
  details.textContent = tags.join(" · ") || "Трек";
  if (!track.uploaded && /^[1-9]\d*$/.test(track.id)) {
    details.append(" ", duplicateLocationLink("Открыть трек", "https://music.yandex.ru/track/" + track.id));
  }
  row.append(details);
  if (track.playlists?.length) row.append(renderDuplicatePlaylists(track.playlists));
  return row;
}

function renderDuplicatePlaylists(playlists) {
  const list = document.createElement("ul");
  list.className = "duplicate-playlists";
  list.setAttribute("aria-label", "Плейлисты");
  for (const place of playlists) {
    const row = document.createElement("li");
    const name = place.title || "Плейлист";
    row.append(duplicateLocationLink(name, place.url));
    if (place.count > 1) row.append(" ×" + place.count);
    list.append(row);
  }
  return list;
}

function renderDuplicateGroup(group) {
  const item = document.createElement("li");
  item.className = "duplicate-group";
  const title = document.createElement("h3");
  title.textContent = group.title;
  const artists = document.createElement("p");
  artists.className = "history-track-meta";
  artists.textContent = group.artists.map(({ name }) => name).join(", ");
  const tracks = document.createElement("ul");
  tracks.className = "duplicate-versions";
  tracks.append(...group.tracks.map(renderDuplicateTrack));
  item.append(title, artists, tracks);
  return item;
}

function createDuplicateTracks({ load, onUnauthorized }) {
  const list = document.getElementById("duplicate-groups");
  const status = document.getElementById("duplicates-status");
  const reload = document.getElementById("duplicates-reload");
  const count = new Intl.NumberFormat("ru-RU");
  let request;
  let loaded = false;

  async function refresh() {
    if (request) return;
    const controller = new AbortController();
    request = controller;
    reload.disabled = true;
    status.textContent = "Ищем совпадения в коллекции и плейлистах…";
    try {
      const data = await load(controller.signal);
      if (controller.signal.aborted) return;
      list.replaceChildren(...data.groups.map(renderDuplicateGroup));
      const result = data.groups.length ? "Групп дублей — " + count.format(data.groups.length) + "." : "Совпадений нет.";
      status.textContent = data.playlistsComplete ? result : result + " Часть плейлистов недоступна.";
      loaded = true;
    } catch (error) {
      if (controller.signal.aborted) return;
      if (error.status === 401) onUnauthorized(error.message);
      else status.textContent = "Не удалось загрузить дубли. Попробуйте обновить.";
    } finally {
      if (request === controller) {
        request = undefined;
        reload.disabled = false;
      }
    }
  }

  reload.addEventListener("click", refresh);
  return {
    activate(active) {
      if (active && !loaded) refresh();
    },
    reset() {
      request?.abort();
      request = undefined;
      loaded = false;
      reload.disabled = false;
      status.textContent = "";
      list.replaceChildren();
    },
  };
}
