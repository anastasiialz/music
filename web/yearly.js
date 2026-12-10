"use strict";

const yearlyDashboard = (() => {
  const el = (id) => document.getElementById(id);
  const feed = el("year-feed");
  const leaderPicture = el("year-leader-picture");
  const earlier = el("earlier-years");
  const later = el("later-years");
  const canvas = el("trend-canvas");
  const plotElement = el("trend-plot");
  const number = new Intl.NumberFormat("ru-RU");
  const plural = new Intl.PluralRules("ru-RU");
  const colors = ["#c2aaff", "#d4f67d", "#73daec", "#ffad87", "#f6a9cc"];
  const dashes = [[], [7, 3], [3, 3], [10, 3, 2, 3], [2, 3]];

  let years = [];
  let series = [];
  let selected = 0;
  let renderRanks;
  let plot = null;

  function likes(count) {
    const noun = { one: "лайк", few: "лайка", many: "лайков", other: "лайка" };
    return number.format(count) + " " + noun[plural.select(count)];
  }

  function updateYearNavigation() {
    const scrollEnd = feed.scrollWidth - feed.clientWidth;
    el("year-navigation").hidden = scrollEnd < 2;
    earlier.disabled = feed.scrollLeft < 2;
    later.disabled = feed.scrollLeft >= scrollEnd - 1;
  }

  function renderFeed() {
    feed.replaceChildren();
    for (const [index, year] of years.entries()) {
      const card = document.createElement("button");
      card.type = "button";
      card.className = "year-card";
      card.dataset.index = index;
      const caption = document.createElement("strong");
      caption.textContent = year.year;
      const volume = document.createElement("span");
      volume.className = "year-likes";
      volume.textContent = likes(year.count);
      const leader = document.createElement("span");
      leader.className = "year-leader";
      const first = year.artists[0];
      leader.textContent = first ? first.name : "Без лидера";
      card.setAttribute("aria-label", year.year + ", " + likes(year.count) + ", " + (first ? "лидер — " + first.name : "без лидера"));
      const heading = document.createElement("div");
      heading.className = "year-card-heading";
      const metrics = document.createElement("div");
      metrics.className = "year-card-metrics";
      metrics.append(caption, volume);
      heading.append(metrics);
      if (year.leaderImageUrl) {
        const picture = document.createElement("img");
        picture.className = "year-card-picture";
        picture.alt = "";
        picture.width = picture.height = 44;
        picture.loading = "lazy";
        picture.decoding = "async";
        picture.addEventListener("error", () => picture.remove(), { once: true });
        picture.src = year.leaderImageUrl;
        heading.append(picture);
      }
      card.append(heading, leader);
      card.addEventListener("click", () => selectYear(index));
      feed.append(card);
    }
  }

  function selectYear(index) {
    selected = index;
    const year = years[index];
    el("year-title").textContent = year.year + " · " + likes(year.count);
    const first = year.artists[0];
    const caption = el("year-leader-caption");
    caption.hidden = !first;
    caption.textContent = first ? first.name + " · " + likes(first.count) : "";
    leaderPicture.hidden = !year.leaderImageUrl;
    if (year.leaderImageUrl) leaderPicture.src = year.leaderImageUrl;
    else leaderPicture.removeAttribute("src");
    for (const [i, card] of [...feed.children].entries()) {
      card.setAttribute("aria-pressed", String(i === index));
    }
    renderRanks("year-artists", year.artists, year.artists[0]?.count || 1, false, "Нет данных об артистах.");
    renderRanks("year-genres", year.genres.slice(0, 10), year.count, true, "Нет данных о жанрах.");
    drawTrend();
    renderTrendValues();
  }

  function genreSwatch(genre) {
    const swatch = document.createElement("span");
    swatch.className = "trend-swatch";
    swatch.style.backgroundColor = genre.color;
    swatch.setAttribute("aria-hidden", "true");
    return swatch;
  }

  function renderLegend() {
    const legend = el("trend-legend");
    legend.replaceChildren();
    for (const genre of series) {
      const toggle = document.createElement("button");
      toggle.type = "button";
      toggle.className = "trend-toggle";
      toggle.setAttribute("aria-pressed", "true");
      toggle.append(genreSwatch(genre), genre.name);
      toggle.addEventListener("click", () => {
        genre.enabled = !genre.enabled;
        toggle.setAttribute("aria-pressed", String(genre.enabled));
        updateTrend();
      });
      legend.append(toggle);
    }
  }

  function renderTrendValues() {
    const rows = el("trend-values");
    rows.replaceChildren();
    el("trend-year").textContent = "Лайки за " + years[selected].year + " год";
    for (const genre of series.filter((entry) => entry.enabled)) {
      const row = document.createElement("li");
      const count = document.createElement("strong");
      count.textContent = number.format(genre.counts[selected]);
      row.append(genreSwatch(genre), genre.name, count);
      rows.append(row);
    }
  }

  function updateTrend() {
    const enabled = series.some((genre) => genre.enabled);
    el("trend-empty").hidden = enabled;
    el("trend-year").hidden = !enabled;
    el("trend-values").hidden = !enabled;
    plotElement.hidden = !enabled;
    drawTrend();
    renderTrendValues();
  }

  function gridStep(peak) {
    const ideal = Math.max(1, peak / 4);
    const power = 10 ** Math.floor(Math.log10(ideal));
    return [1, 2, 5, 10].find((unit) => unit * power >= ideal) * power;
  }

  function drawTrend() {
    const active = series.filter((genre) => genre.enabled);
    const { width, height } = canvas.getBoundingClientRect();
    plot = null;
    if (!width || !height || !active.length) return;

    const ratio = Math.min(2, window.devicePixelRatio || 1);
    canvas.width = Math.round(width * ratio);
    canvas.height = Math.round(height * ratio);
    const ctx = canvas.getContext("2d");
    if (!ctx) return;
    ctx.scale(ratio, ratio);
    let peak = 1;
    for (const genre of active) {
      for (const count of genre.counts) peak = Math.max(peak, count);
    }
    const step = gridStep(peak);
    const ceiling = Math.ceil(peak / step) * step;
    const left = 45;
    const right = width - 25;
    const top = 13;
    const bottom = height - 28;
    const x = (i) => years.length === 1 ? (left + right) / 2 : left + i * (right - left) / (years.length - 1);
    const y = (value) => bottom - value * (bottom - top) / ceiling;
    plot = { left, right, top, bottom };

    ctx.font = "12px system-ui, sans-serif";
    ctx.fillStyle = "#c1b8ce";
    ctx.strokeStyle = "#383143";
    ctx.textAlign = "right";
    ctx.textBaseline = "middle";
    ctx.lineWidth = 1;
    for (let value = 0; value <= ceiling; value += step) {
      const row = y(value);
      ctx.beginPath();
      ctx.moveTo(left, row);
      ctx.lineTo(right, row);
      ctx.stroke();
      ctx.fillText(number.format(value), left - 8, row);
    }
    ctx.textAlign = "center";
    const labelStride = Math.max(1, Math.ceil((years.length - 1) * 45 / (right - left)));
    for (let i = 0; i < years.length; i++) {
      const last = years.length - 1;
      if (i === last || (i % labelStride === 0 && x(last) - x(i) >= 40)) {
        ctx.fillText(String(years[i].year), x(i), bottom + 16);
      }
    }

    ctx.strokeStyle = "#9786b3";
    ctx.setLineDash([3, 4]);
    ctx.beginPath();
    ctx.moveTo(x(selected), top);
    ctx.lineTo(x(selected), bottom);
    ctx.stroke();

    for (const genre of active) {
      ctx.strokeStyle = genre.color;
      ctx.fillStyle = genre.color;
      ctx.lineWidth = 2;
      ctx.lineJoin = "round";
      ctx.setLineDash(genre.dash);
      ctx.beginPath();
      genre.counts.forEach((count, i) => {
        if (i === 0) ctx.moveTo(x(i), y(count));
        else ctx.lineTo(x(i), y(count));
      });
      ctx.stroke();
      ctx.beginPath();
      ctx.arc(x(selected), y(genre.counts[selected]), 3.5, 0, 2 * Math.PI);
      ctx.fill();
    }
  }

  function render(data, trends, rankings) {
    years = data;
    series = trends.map((genre, index) => ({ ...genre, color: colors[index], dash: dashes[index], enabled: true }));
    renderRanks = rankings;
    el("years-empty").hidden = years.length > 0;
    el("years-content").hidden = years.length === 0;
    el("genre-trends").hidden = series.length === 0;
    el("year-navigation").hidden = true;
    if (!years.length) return;

    renderFeed();
    renderLegend();
    selectYear(years.length - 1);
    updateTrend();
    requestAnimationFrame(() => {
      feed.scrollLeft = feed.scrollWidth;
      updateYearNavigation();
    });
  }

  leaderPicture.addEventListener("error", () => { leaderPicture.hidden = true; });
  earlier.addEventListener("click", () => feed.scrollBy({ left: -feed.clientWidth }));
  later.addEventListener("click", () => feed.scrollBy({ left: feed.clientWidth }));
  feed.addEventListener("scroll", updateYearNavigation, { passive: true });
  canvas.addEventListener("click", (event) => {
    if (!plot) return;
    const point = canvas.getBoundingClientRect();
    const x = event.clientX - point.left;
    const y = event.clientY - point.top;
    if (x < plot.left - 5 || x > plot.right + 5 || y < plot.top - 5 || y > plot.bottom + 5) return;
    const fraction = (x - plot.left) / (plot.right - plot.left);
    const index = Math.max(0, Math.min(years.length - 1, Math.round(fraction * (years.length - 1))));
    selectYear(index);
    const card = feed.children[index].getBoundingClientRect();
    const view = feed.getBoundingClientRect();
    if (card.left < view.left || card.right > view.right) feed.scrollLeft += card.left - view.left;
  });
  const observer = new ResizeObserver(() => {
    updateYearNavigation();
    drawTrend();
  });
  observer.observe(feed);
  observer.observe(plotElement);

  return { render };
})();
