"use strict";

function renderDuplicateTrack(track) {
  const row = document.createElement("li");
  row.append(collectionTrackLink(track));
  const details = document.createElement("div");
  details.className = "history-track-meta";
  const version = track.version && !track.title.toLowerCase().includes(track.version.toLowerCase()) ? track.version : "";
  const metadata = [version, track.album?.name, track.releaseYear, track.uploaded && "Личная загрузка"].filter(Boolean);
  if (metadata.length) {
    details.textContent = metadata.join(" · ");
    row.append(details);
  }
  return row;
}

function renderDuplicateGroup(group) {
  const item = document.createElement("li");
  item.className = "duplicate-group";
  const title = document.createElement("h3");
  title.textContent = group.title;
  const artists = document.createElement("p");
  artists.className = "history-track-meta";
  artists.textContent = group.artist;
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
    status.textContent = "Ищем разные версии треков в «Мне нравится»…";
    try {
      const data = await load(controller.signal);
      if (controller.signal.aborted) return;
      list.replaceChildren(...data.groups.map(renderDuplicateGroup));
      status.textContent = data.groups.length ? "Групп дублей — " + count.format(data.groups.length) + "." : "Совпадений нет.";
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
