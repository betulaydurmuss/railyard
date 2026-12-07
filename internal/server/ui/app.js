/* railyard panel: routing, data, live updates and the pages. */
(function () {
  "use strict";

  const Y = window.Yard;
  const esc = Y.esc, dur = Y.dur;
  const $ = (s, r) => (r || document).querySelector(s);
  const pageEl = $("#page");

  const PAGES = {
    map: { render: mapPage, live: true },
    board: { render: boardPage, live: true },
    status: { render: statusPage, live: true },
    graph: { render: graphPage, live: false },
    line: { render: linePage, live: true },
    trip: { render: tripPage, live: true },
  };

  const state = { meta: null, net: null, route: null, seq: 0, graphLines: null, graphHours: 1, tripStation: null, tripAttempt: null };

  /* ---------- token and API ---------- */
  const params = new URLSearchParams(location.search);
  let token = "";
  try {
    if (params.get("token")) sessionStorage.setItem("railyard-token", params.get("token"));
    token = sessionStorage.getItem("railyard-token") || "";
  } catch (e) {
    token = params.get("token") || "";
  }
  const auth = () => (token ? { Authorization: "Bearer " + token } : {});

  async function request(method, path, asText) {
    const headers = auth();
    if (method !== "GET") headers["X-Railyard-Action"] = "1";
    const res = await fetch(path, { method, headers });
    if (!res.ok) {
      let msg = res.status + " " + res.statusText;
      try { msg = (await res.json()).error || msg; } catch (e) { /* not JSON */ }
      throw new Error(msg);
    }
    return asText ? res.text() : res.json();
  }
  const api = (p) => request("GET", p);

  /* ---------- small helpers ---------- */
  const lineById = (id) => (state.net ? state.net.lines.find((l) => l.id === id) : null);
  const stationName = (lineId, id) => {
    const l = lineById(lineId);
    const s = l && l.stations.find((x) => x.id === id);
    return s ? s.name : id;
  };
  const lineName = (id) => { const l = lineById(id); return l ? l.name : id; };
  const lineColor = (id) => { const l = lineById(id); return l ? l.color : "#6b6b66"; };

  function bullet(id, tag) {
    const c = lineColor(id);
    if (tag) {
      const dark = Y.light(c) ? " dark-text" : "";
      return `<a class="bullet tag${dark}" data-bg="${esc(c)}" href="#/line/${encodeURIComponent(id)}"><i></i>${esc(lineName(id))}</a>`;
    }
    return `<a class="bullet" data-fg="${esc(c)}" href="#/line/${encodeURIComponent(id)}"><i></i><span class="dark-label">${esc(lineName(id))}</span></a>`;
  }
  function sign(status, text) { return `<span class="sign ${esc(status)}">${esc(text || status)}</span>`; }
  const LEVEL = { "good service": "good", "minor delays": "minor", "severe delays": "severe", "suspended": "halt", "part suspended": "minor", "no service yet": "halt" };

  function until(t) {
    const s = Math.round((new Date(t).getTime() - Date.now()) / 1000);
    if (s <= 0) return "Due";
    if (s < 60) return s + "s";
    if (s < 3600) return Math.floor(s / 60) + " min " + String(s % 60).padStart(2, "0");
    if (s < 86400) return Math.floor(s / 3600) + " h " + String(Math.floor((s % 3600) / 60)).padStart(2, "0");
    return Math.round(s / 86400) + " days";
  }
  function ago(t) {
    const s = (Date.now() - new Date(t).getTime()) / 1000;
    if (s < 60) return "just now";
    if (s < 3600) return Math.round(s / 60) + " min ago";
    if (s < 86400) return Math.round(s / 3600) + " h ago";
    return Math.round(s / 86400) + " days ago";
  }
  function trigger(t) {
    if (t === "schedule") return "timetable";
    if (t === "manual") return "dispatched by hand";
    if (t && t.startsWith("follow:")) return "connection from " + lineName(t.slice(7));
    return t || "";
  }
  function pct(x) { return Math.round(x * 100) + "%"; }
  function cap(s) { return s ? s[0].toUpperCase() + s.slice(1) : s; }

  // hydrate applies colours and widths through the CSSOM, so the page
  // needs no inline style attributes under the content security policy.
  function hydrate(root) {
    root.querySelectorAll("[data-bg]").forEach((n) => { n.style.background = n.dataset.bg; });
    root.querySelectorAll("[data-fg]").forEach((n) => { n.style.color = n.dataset.fg; });
    root.querySelectorAll("[data-line-color]").forEach((n) => { n.style.setProperty("--line", n.dataset.lineColor); });
    root.querySelectorAll("[data-w]").forEach((n) => { n.style.width = Math.max(0, Math.min(100, Number(n.dataset.w))) + "%"; });
    root.querySelectorAll(".dark-label").forEach((n) => { n.style.color = "var(--ink)"; });
    root.querySelectorAll("tr[data-href]").forEach((tr) => {
      tr.tabIndex = 0;
      tr.addEventListener("click", (e) => { if (!e.target.closest("a,button")) location.hash = tr.dataset.href; });
      tr.addEventListener("keydown", (e) => { if (e.key === "Enter") location.hash = tr.dataset.href; });
    });
  }

  function toast(msg, bad) {
    const t = document.createElement("div");
    t.className = "toast" + (bad ? " bad" : "");
    t.textContent = msg;
    document.body.appendChild(t);
    setTimeout(() => t.remove(), 3200);
  }

  async function act(path, done) {
    try {
      const r = await request("POST", path);
      if (done) done(r);
      refresh(true);
    } catch (e) {
      toast(e.message, true);
    }
  }

  /* ---------- header ---------- */
  function tickClock() {
    const now = new Date();
    $("#clock").innerHTML = Y.hhmm(now) + `<small>:${String(now.getSeconds()).padStart(2, "0")}</small>`;
    document.querySelectorAll("[data-due]").forEach((n) => { n.textContent = until(n.dataset.due); });
    document.querySelectorAll("[data-since]").forEach((n) => {
      n.textContent = dur((Date.now() - new Date(n.dataset.since).getTime()) * 1e6);
    });
  }

  function ticker(msg) {
    const el = $("#ticker");
    $("#ticker-msg").textContent = msg;
    el.classList.remove("flash");
    void el.offsetWidth;
    el.classList.add("flash");
  }

  function describe(t) {
    const who = `${lineName(t.line)} #${t.number}`;
    const failed = (t.stops || []).filter((s) => s.status === "failed").map((s) => stationName(t.line, s.station));
    const retrying = (t.stops || []).find((s) => s.status === "retrying");
    const running = (t.stops || []).filter((s) => s.status === "running").map((s) => stationName(t.line, s.station));
    switch (t.status) {
      case "ok": return `${who} arrived${t.retried ? " after a retry" : ""} in ${dur(t.took)}`;
      case "failed": return `${who} terminated at ${failed.join(", ") || "a station"}`;
      case "cancelled": return `${who} cancelled${t.note ? ": " + t.note : ""}`;
      case "skipped": return `${who} did not run: ${t.note || "previous trip still in service"}`;
      default:
        if (retrying) return `${who} is retrying at ${stationName(t.line, retrying.station)}`;
        if (running.length) return `${who} now at ${running.join(" and ")}`;
        return `${who} departed, ${trigger(t.trigger)}`;
    }
  }

  /* ---------- live updates ---------- */
  let es = null;
  let pending = null;
  function connect() {
    const url = "/api/stream" + (token ? "?token=" + encodeURIComponent(token) : "");
    es = new EventSource(url);
    const feed = $("#feed");
    es.addEventListener("hello", () => {
      feed.classList.add("on");
      feed.querySelector("em").textContent = "live";
    });
    es.addEventListener("trip", (e) => {
      const t = JSON.parse(e.data);
      ticker(describe(t));
      if (state.route && state.route.name === "trip" && state.route.arg === t.id) {
        refresh(false, 250);
      } else {
        refresh(false, 900);
      }
    });
    es.addEventListener("line", () => refresh(false, 300));
    es.onerror = () => {
      feed.classList.remove("on");
      feed.querySelector("em").textContent = "reconnecting";
    };
  }

  function refresh(now, wait) {
    if (!state.route || !PAGES[state.route.name].live) return;
    if (pending) clearTimeout(pending);
    pending = setTimeout(() => { pending = null; render(true); }, now ? 0 : wait || 800);
  }

  /* ---------- router ---------- */
  function parse() {
    const h = location.hash.replace(/^#\/?/, "");
    const [name, ...rest] = h.split("/");
    const arg = rest.length ? decodeURIComponent(rest.join("/")) : "";
    return PAGES[name] ? { name, arg } : { name: "map", arg: "" };
  }

  async function render(quiet) {
    const route = parse();
    const changed = !state.route || state.route.name !== route.name || state.route.arg !== route.arg;
    state.route = route;
    const seq = ++state.seq;
    document.querySelectorAll(".platforms a").forEach((a) => {
      const on = a.dataset.page === route.name || (route.name === "line" && a.dataset.page === "map") || (route.name === "trip" && a.dataset.page === "board");
      a.classList.toggle("on", on);
    });
    if (changed && !quiet) {
      pageEl.innerHTML = `<div class="loading">Loading</div>`;
      state.tripStation = null;
      state.tripAttempt = null;
    }
    try {
      state.net = await api("/api/network");
      const out = await PAGES[route.name].render(route.arg);
      if (seq !== state.seq) return;
      const y = window.scrollY;
      pageEl.innerHTML = out.html;
      hydrate(pageEl);
      if (out.after) out.after();
      if (quiet) window.scrollTo(0, y);
      tickClock();
    } catch (e) {
      if (seq !== state.seq) return;
      const n = $("#tpl-error").content.cloneNode(true);
      n.querySelector(".closed-msg").textContent = e.message;
      pageEl.innerHTML = "";
      pageEl.appendChild(n);
    }
  }

  /* ---------- page heading ---------- */

  function heading(title, text, extra) {
    return `<div class="heading"><h1>${title}</h1>${text ? `<p>${text}</p>` : ""}<span class="spacer"></span>${extra || ""}</div>`;
  }

  /* ---------- network map page ---------- */
  async function mapPage() {
    const board = await api("/api/board?n=6");
    const net = state.net;
    const running = net.lines.filter((l) => l.in_service).length;
    const severe = net.lines.filter((l) => l.level === "severe delays").length;
    const stations = net.lines.reduce((a, l) => a + l.stations.length, 0);
    const html = heading("Network map",
      `${net.lines.length} lines, ${stations} stations. ${running ? running + " in service now." : "No trains in service."}${severe ? ` <b>${severe} with severe delays.</b>` : ""}`) +
      `<section class="panel"><div class="map-wrap">${Y.networkMap(net)}</div>${Y.mapKey()}</section>` +
      `<div class="grid grid-even" id="map-boards">${departuresBoard(board.departures, "Next departures")}${arrivalsBoard(board.arrivals, "Latest arrivals")}</div>`;
    return {
      html,
      after() {
        $("#map-boards").classList.add("spaced");
        pageEl.querySelectorAll(".map .stop").forEach((g) => {
          const go = () => { location.hash = "#/line/" + encodeURIComponent(g.dataset.line); };
          g.addEventListener("click", go);
          g.addEventListener("keydown", (e) => { if (e.key === "Enter") go(); });
          const l = lineById(g.dataset.line);
          const s = l.stations.find((x) => x.id === g.dataset.station);
          const st = l.in_service && l.in_service.stops.find((x) => x.station === s.id);
          g.dataset.tip = `<b>${esc(s.name)}</b>${esc(l.name)} line<br><code>${esc(Y.clip(s.command, 60))}</code>` +
            (st ? `<br>now: ${esc(st.status)}` : l.last && (l.last.failed || []).includes(s.id) ? "<br>failed on the last trip" : "");
        });
      },
    };
  }

  /* ---------- boards ---------- */
  function departuresBoard(deps, title) {
    const rows = deps.map((d) => {
      const l = lineById(d.line);
      const calling = l ? l.stations.map((s) => s.name).join(", ") : "";
      let expected = `<span data-due="${esc(d.due)}">${esc(until(d.due))}</span>`;
      if (d.queued) expected = `<span class="dim">Queued</span>`;
      if (d.paused) expected = `<span class="bad">Suspended</span>`;
      return `<tr data-href="#/line/${encodeURIComponent(d.line)}"><td class="board-time">${d.queued ? "--:--" : Y.hhmm(d.due)}</td>` +
        `<td><span class="dot" data-bg="${esc(lineColor(d.line))}"></span>${esc(lineName(d.line))}<span class="calling">Calling at ${esc(calling)}</span></td>` +
        `<td class="num">${expected}</td></tr>`;
    });
    return `<section class="board"><h2>${esc(title)}<span class="count">${deps.length}</span></h2>` +
      (rows.length ? `<table><thead><tr><th>Time</th><th>Line</th><th class="num">Expected</th></tr></thead><tbody>${rows.join("")}</tbody></table>`
        : `<div class="empty">No scheduled departures</div>`) + `</section>`;
  }

  function arrivalText(t) {
    switch (t.status) {
      case "ok": return t.retried ? `<span class="good">Arrived</span> <span class="dim">retried</span>` : `<span class="good">Arrived</span>`;
      case "failed": return `<span class="bad">Terminated at ${esc((t.failed || []).map((s) => stationName(t.line, s)).join(", "))}</span>`;
      case "cancelled": return `<span class="bad">Cancelled</span>`;
      case "skipped": return `<span class="dim">Did not run</span>`;
      default: return esc(t.status);
    }
  }

  function arrivalsBoard(trips, title) {
    const rows = trips.map((t) => `<tr data-href="#/trip/${encodeURIComponent(t.id)}">` +
      `<td class="board-time">${Y.hhmm(t.finished || t.due)}</td>` +
      `<td><span class="dot" data-bg="${esc(lineColor(t.line))}"></span>${esc(lineName(t.line))} <span class="dim">#${t.number}</span>` +
      `<span class="calling">${esc(trigger(t.trigger))}</span></td>` +
      `<td>${arrivalText(t)}</td><td class="num hide-sm">${t.status === "skipped" ? "" : esc(dur(t.took))}</td></tr>`);
    return `<section class="board"><h2>${esc(title)}<span class="count">${trips.length}</span></h2>` +
      (rows.length ? `<table><thead><tr><th>Time</th><th>Line</th><th>Status</th><th class="num hide-sm">Took</th></tr></thead><tbody>${rows.join("")}</tbody></table>`
        : `<div class="empty">Nothing has arrived yet</div>`) + `</section>`;
  }

  function inServiceBoard(trips) {
    const rows = trips.map((t) => {
      const l = lineById(t.line);
      const p50 = l && l.last ? l.last.took : 0;
      const sofar = (Date.now() - new Date(t.started).getTime()) * 1e6;
      const w = p50 ? Math.min(96, (sofar / p50) * 100) : 50;
      return `<tr data-href="#/trip/${encodeURIComponent(t.id)}"><td class="board-time">${Y.hhmm(t.started)}</td>` +
        `<td><span class="dot" data-bg="${esc(lineColor(t.line))}"></span>${esc(lineName(t.line))} <span class="dim">#${t.number}</span>` +
        `<span class="progress"><span data-w="${w.toFixed(0)}"></span></span></td>` +
        `<td class="num"><span class="blink">&#9654;</span> <span data-since="${esc(t.started)}">${esc(dur(t.took))}</span></td></tr>`;
    });
    return `<section class="board"><h2>In service<span class="count">${trips.length}</span></h2>` +
      (rows.length ? `<table><thead><tr><th>Left</th><th>Line</th><th class="num">Running</th></tr></thead><tbody>${rows.join("")}</tbody></table>`
        : `<div class="empty">No trains in service</div>`) + `</section>`;
  }

  /* ---------- departures page ---------- */
  async function boardPage() {
    const b = await api("/api/board?n=14");
    const html = heading("Departures", "Scheduled departures across the network, the trains in service now and everything that has arrived.") +
      `<div class="grid grid-2"><div class="stack">${inServiceBoard(b.in_service)}${departuresBoard(b.departures, "Departures")}</div>` +
      `${arrivalsBoard(b.arrivals, "Arrivals")}</div>`;
    return { html };
  }

  /* ---------- service status page ---------- */
  async function statusPage() {
    const rows = await api("/api/status");
    const list = rows.map((r) => {
      const l = lineById(r.line);
      const s = r.stats;
      const lv = LEVEL[s.level] || "halt";
      const dark = Y.light(l.color) ? " dark-text" : "";
      let detail = "";
      if (s.level === "suspended") detail = "Line suspended. Departures by hand only.";
      else if (!s.trips) detail = "No trips yet.";
      else {
        const bits = [];
        if (s.failed) bits.push(`${s.failed} failed`);
        if (s.retried) bits.push(`${s.retried} needed a retry`);
        if (s.skipped) bits.push(`${s.skipped} did not run`);
        const worst = (s.stations || []).slice().sort((a, b) => b.failures - a.failures)[0];
        if (worst && worst.failures) bits.push(`most failures at ${stationName(r.line, worst.station)}`);
        detail = (bits.join(", ") || "Every trip arrived") + `. Typical journey ${dur(s.p50)}.`;
      }
      return `<a class="status-row" href="#/line/${encodeURIComponent(r.line)}">` +
        `<span class="status-name${dark}" data-bg="${esc(l.color)}">${esc(l.name)}</span>` +
        `<span class="status-level ${lv}">${esc(cap(s.level))}</span>` +
        `<span class="status-detail"><span>${esc(detail)}</span>${Y.ticks(r.recent)}</span>` +
        `<span class="status-rate"><b>${s.ok + s.failed ? pct(s.rate) : "-"}</b><small>arrived, last ${s.trips}</small></span></a>`;
    });
    const good = rows.filter((r) => r.stats.level === "good service").length;
    const html = heading("Service status", `${good} of ${rows.length} lines running a good service. Status reads the last ${20} trips of each line.`) +
      `<div class="status-list">${list.join("")}</div>`;
    return { html };
  }
  /* ---------- train graph page ---------- */
  async function graphPage() {
    const net = state.net;
    if (!state.graphLines) state.graphLines = net.lines.filter((l) => !l.paused).map((l) => l.id);
    const tl = await api("/api/timeline?hours=" + state.graphHours);
    const shown = net.lines.filter((l) => state.graphLines.includes(l.id));
    const chips = net.lines.map((l) => `<button type="button" class="chip${state.graphLines.includes(l.id) ? " on" : ""}" data-line="${esc(l.id)}"><i data-bg="${esc(l.color)}"></i>${esc(l.name)}</button>`).join("");
    const hours = [1, 3, 6, 12, 24].map((h) => `<button type="button" class="chip plain${h === state.graphHours ? " on" : ""}" data-hours="${h}">${h} h</button>`).join("");
    const width = Math.max(900, Math.min(1440, pageEl.clientWidth - 2));
    const html = heading("Train graph", "Time runs across, stations run down. Every trip is a line falling through the stations it visited; a flat stretch is time spent at a station, a dashed line a trip that failed.") +
      `<section class="panel"><div class="panel-head"><div class="graph-tools">${chips}</div><span class="spacer"></span><div class="graph-tools">${hours}</div></div>` +
      `<div class="panel-body">${shown.length ? Y.trainGraph(tl, shown, width) : `<p class="muted">Pick a line.</p>`}</div></section>`;
    return {
      html,
      after() {
        pageEl.querySelectorAll(".chip[data-line]").forEach((b) => b.addEventListener("click", () => {
          const id = b.dataset.line;
          state.graphLines = state.graphLines.includes(id) ? state.graphLines.filter((x) => x !== id) : state.graphLines.concat(id);
          render(true);
        }));
        pageEl.querySelectorAll(".chip[data-hours]").forEach((b) => b.addEventListener("click", () => {
          state.graphHours = Number(b.dataset.hours);
          render(true);
        }));
        pageEl.querySelectorAll(".graph .journey").forEach((g) => {
          const r = tl.runs.find((x) => x.trip === g.dataset.trip);
          if (!r) return;
          const first = r.stops[0], last = r.stops[r.stops.length - 1];
          g.dataset.tip = `<b>${esc(lineName(r.line))} ${esc(r.trip.split("-").pop())}</b>${esc(r.status)} · ${Y.hhmmss(first.from)} to ${Y.hhmmss(last.to)}`;
          g.addEventListener("click", () => { location.hash = "#/trip/" + encodeURIComponent(r.trip); });
        });
      },
    };
  }

  /* ---------- line page ---------- */
  async function linePage(id) {
    const d = await api("/api/lines/" + encodeURIComponent(id));
    const l = d.line, s = d.stats;
    const ro = state.meta && state.meta.read_only;
    const lv = LEVEL[l.level] || "halt";
    const actions = `<div class="actions">` +
      `<button type="button" class="btn go" id="dispatch"${ro ? " disabled" : ""}>Dispatch now</button>` +
      (l.paused ? `<button type="button" class="btn" id="resume"${ro ? " disabled" : ""}>Resume line</button>`
        : `<button type="button" class="btn stop" id="pause"${ro ? " disabled" : ""}>Suspend line</button>`) + `</div>`;
    const figures = `<div class="figures">
      <div class="figure"><small>Service</small><b>${sign(lv, cap(l.level))}</b><em>${esc(Y.departs(l))}${l.overlap === "queue" ? ", queues" : ""}</em></div>
      <div class="figure"><small>Arrived</small><b>${s.ok + s.failed ? pct(s.rate) : "-"}</b><em>${s.ok} of ${s.ok + s.failed} trips</em></div>
      <div class="figure"><small>Typical journey</small><b>${dur(s.p50)}</b><em>95% within ${dur(s.p95)}</em></div>
      <div class="figure"><small>Late departure</small><b>${dur(s.avg_delay)}</b><em>average behind timetable</em></div>
      <div class="figure"><small>Streak</small><b>${s.streak}</b><em>${s.streak_of === "failed" ? "failed in a row" : "arrived in a row"}</em></div>
    </div>`;
    const stats = {};
    (s.stations || []).forEach((x) => { stats[x.station] = x; });
    const stRows = l.stations.map((st) => {
      const x = stats[st.id] || {};
      return `<tr><td><b>${esc(st.name)}</b><br><code class="muted">${esc(Y.clip(st.command, 54))}</code></td>` +
        `<td class="muted">${esc((st.after || []).map((a) => stationName(id, a)).join(", ") || "start")}</td>` +
        `<td class="num">${esc(st.timeout)}</td><td class="num">${st.retries}${st.allow_failure ? `<br><small class="muted">may fail</small>` : ""}</td>` +
        `<td class="num">${x.runs ? dur(x.mean) : "-"}</td><td class="num">${x.runs ? dur(x.p95) : "-"}</td>` +
        `<td class="num">${x.failures || 0}${x.retries ? `<br><small class="muted">${x.retries} retries</small>` : ""}</td></tr>`;
    }).join("");
    const tt = d.upcoming.length ? `<div class="timetable">${d.upcoming.map((t) => `<span>${Y.hhmm(t)}<small>${new Date(t).toDateString() === new Date().toDateString() ? "today" : new Date(t).toLocaleDateString(undefined, { weekday: "short", day: "numeric" })}</small></span>`).join("")}</div>`
      : `<p class="muted">${l.follows && l.follows.length ? "Departs when " + l.follows.map(lineName).join(" or ") + " arrives." : "No timetable: departs only by hand."}</p>`;
    const follow = d.followers.length ? `<p class="muted">On arrival, connections depart for ${d.followers.map((f) => bullet(f)).join(" ")}</p>` : "";
    const trips = d.trips.map((t) => `<tr data-href="#/trip/${encodeURIComponent(t.id)}"><td><b>#${t.number}</b></td><td class="nowrap">${Y.hhmm(t.due)} <span class="muted">${esc(ago(t.due))}</span></td>` +
      `<td>${esc(trigger(t.trigger))}</td><td>${sign(t.status === "ok" && t.retried ? "minor" : t.status, t.status === "ok" && t.retried ? "ok, retried" : t.status)}${t.failed ? ` <span class="muted">at ${esc(t.failed.map((x) => stationName(id, x)).join(", "))}</span>` : ""}</td>` +
      `<td class="num">${t.status === "skipped" ? "" : dur(t.took)}</td><td class="num">${t.delay > 1e9 ? dur(t.delay) : ""}</td></tr>`).join("");
    const html = `<div class="heading"><h1>${bullet(id, true)}</h1><p>${esc(l.stations.length)} stations${l.in_service ? `, trip #${l.in_service.number} in service` : ""}${l.queued ? `, ${l.queued} queued` : ""}</p><span class="spacer"></span>${actions}</div>` +
      `<section class="panel">${figures}</section>` +
      `<section class="panel spaced"><h2>Line diagram${l.in_service ? ` <span class="sign running">trip #${l.in_service.number} in service</span>` : ""}</h2><div class="panel-body map-wrap">${Y.stripMap(l, l.in_service)}</div></section>` +
      `<div class="grid grid-2 spaced"><section class="panel"><h2>Stations</h2><div class="table-wrap"><table class="plain"><thead><tr><th>Station</th><th>Waits for</th><th class="num">Timeout</th><th class="num">Retries</th><th class="num">Mean</th><th class="num">95%</th><th class="num">Failed</th></tr></thead><tbody>${stRows}</tbody></table></div></section>` +
      `<section class="panel"><h2>Timetable</h2><div class="panel-body">${tt}${follow}</div></section></div>` +
      `<section class="panel spaced"><div class="panel-head">Recent trips<span class="spacer"></span>${Y.ticks(d.trips.slice(0, 40), true)}</div><div class="table-wrap"><table class="plain"><thead><tr><th>Trip</th><th>Due</th><th>Departed by</th><th>Status</th><th class="num">Took</th><th class="num">Late</th></tr></thead><tbody>${trips || `<tr><td colspan="6" class="muted">No trips yet.</td></tr>`}</tbody></table></div></section>`;
    return {
      html,
      after() {
        const b = (sel, fn) => { const n = $(sel); if (n) n.addEventListener("click", fn); };
        b("#dispatch", () => act(`/api/lines/${encodeURIComponent(id)}/dispatch`, (r) => {
          if (r.status === "queued") toast("Departure queued behind the trip in service");
          else if (r.status === "skipped") toast("Did not run: a trip is already in service", true);
          else { toast(`Trip #${r.number} dispatched`); location.hash = "#/trip/" + encodeURIComponent(r.id); }
        }));
        b("#pause", () => act(`/api/lines/${encodeURIComponent(id)}/pause`, () => toast("Line suspended")));
        b("#resume", () => act(`/api/lines/${encodeURIComponent(id)}/resume`, () => toast("Line resumed")));
      },
    };
  }

  /* ---------- trip page ---------- */
  async function tripPage(id) {
    const t = await api("/api/trips/" + encodeURIComponent(id));
    const l = lineById(t.line);
    const running = t.status === "running";
    if (!state.tripStation || !t.stops.some((s) => s.station === state.tripStation)) {
      const pick = t.stops.find((s) => s.status === "running" || s.status === "retrying") ||
        t.stops.find((s) => s.status === "failed") || t.stops.slice().reverse().find((s) => s.attempts && s.attempts.length) || t.stops[0];
      state.tripStation = pick.station;
    }
    const sel = t.stops.find((s) => s.station === state.tripStation);
    const atts = sel.attempts || [];
    const live = sel.status === "running" || sel.status === "retrying";
    const out = atts.length ? await request("GET", `/api/trips/${encodeURIComponent(id)}/output/${encodeURIComponent(sel.station)}`, true) : "";
    const list = t.stops.map((s) => {
      const a = s.attempts || [];
      const last = a[a.length - 1];
      let when = "";
      if (s.started) when = `${Y.hhmmss(s.started)}<span>${s.finished ? dur((new Date(s.finished) - new Date(s.started)) * 1e6) : "running"}</span>`;
      const extra = a.length > 1 ? `${a.length} attempts` : last && last.exit ? `exit ${last.exit}` : s.allow_failure ? "may fail" : "";
      return `<li class="st-${esc(s.status)}${s.station === sel.station ? " on" : ""}" data-station="${esc(s.station)}" tabindex="0">` +
        `<span class="rail"><b></b></span><span class="stn"><b>${esc(stationName(t.line, s.station))}</b><small>${sign(s.status)} ${esc(extra)}</small></span>` +
        `<span class="when">${when}</span></li>`;
    }).join("");
    const attBtns = atts.length > 1 ? `<div class="attempts">${atts.map((a) => `<button type="button" class="${a.n === atts.length ? "on" : ""}" disabled>try ${a.n}${a.exit ? ` · exit ${a.exit}` : ""}</button>`).join("")}</div>` : "";
    const note = t.note ? `<div class="note${t.status === "cancelled" ? " bad" : ""}">${esc(t.note)}</div>` : "";
    const failed = t.stops.filter((s) => s.status === "failed");
    const fnote = failed.length ? `<div class="note bad">Terminated at ${esc(failed.map((s) => stationName(t.line, s.station)).join(", "))}. Stations after it did not run.</div>` : "";
    const took = t.started ? (running ? `<span data-since="${esc(t.started)}">${dur((Date.now() - new Date(t.started)) * 1e6)}</span>` : dur((new Date(t.finished) - new Date(t.started)) * 1e6)) : "-";
    const ro = state.meta && state.meta.read_only;
    const html = `<div class="heading"><div class="trip-head"><span class="trip-no">#${t.number}<small>${esc(t.id)}</small></span>${bullet(t.line, true)}${sign(t.status === "ok" && atts && t.stops.some((s) => (s.attempts || []).length > 1) ? "minor" : t.status, t.status)}</div><span class="spacer"></span>` +
      (running ? `<button type="button" class="btn stop" id="cancel"${ro ? " disabled" : ""}>Cancel trip</button>` : `<a class="btn" href="#/line/${encodeURIComponent(t.line)}">Line page</a>`) + `</div>` +
      `<section class="panel"><div class="figures">
        <div class="figure"><small>Departed by</small><b class="mono">${esc(t.trigger.replace("follow:", "→ "))}</b><em>${esc(trigger(t.trigger))}</em></div>
        <div class="figure"><small>Due</small><b>${Y.hhmmss(t.due)}</b><em>${esc(new Date(t.due).toDateString())}</em></div>
        <div class="figure"><small>Left</small><b>${t.started ? Y.hhmmss(t.started) : "-"}</b><em>${t.started ? dur(Math.max(0, new Date(t.started) - new Date(t.due)) * 1e6) + " late" : "did not leave"}</em></div>
        <div class="figure"><small>Journey</small><b>${took}</b><em>${t.finished ? "arrived " + Y.hhmmss(t.finished) : running ? "in service" : ""}</em></div>
      </div></section>${note}${fnote}` +
      `<div class="grid grid-2 spaced"><section class="panel" data-line-color="${esc(l ? l.color : "#151515")}"><h2>Journey</h2><ul class="journey-list" data-line-color="${esc(l ? l.color : "#151515")}">${list}</ul></section>` +
      `<section class="panel"><div class="panel-head">${esc(stationName(t.line, sel.station))}<span class="muted mono">${esc(l ? Y.clip((l.stations.find((x) => x.id === sel.station) || {}).command, 48) : "")}</span><span class="spacer"></span>${attBtns}</div>` +
      `<pre class="terminal" id="term">${colorize(out) || (live ? "waiting for output" : sel.status === "skipped" ? "did not run: a station before it failed" : "no output")}</pre></section></div>`;
    return {
      html,
      after() {
        pageEl.querySelectorAll(".journey-list li").forEach((li) => {
          const pick = () => { state.tripStation = li.dataset.station; render(true); };
          li.addEventListener("click", pick);
          li.addEventListener("keydown", (e) => { if (e.key === "Enter") pick(); });
        });
        const term = $("#term");
        if (term && live) term.scrollTop = term.scrollHeight;
        const c = $("#cancel");
        if (c) c.addEventListener("click", () => act(`/api/trips/${encodeURIComponent(id)}/cancel`, () => toast("Cancelling trip")));
      },
    };
  }

  function colorize(out) {
    return out.split("\n").map((l) => {
      const e = esc(l);
      if (/^\$ /.test(l)) return `<span class="cmd">${e}</span>`;
      if (/^(error|fatal|panic|signal:)|FAIL|exit status/i.test(l)) return `<span class="err">${e}</span>`;
      return e;
    }).join("\n");
  }

  /* ---------- tooltips ---------- */
  const tip = $("#tip");
  document.addEventListener("mouseover", (e) => {
    const n = e.target.closest("[data-tip]");
    if (!n) { tip.hidden = true; return; }
    tip.innerHTML = n.dataset.tip;
    tip.hidden = false;
  });
  document.addEventListener("mousemove", (e) => {
    if (tip.hidden) return;
    const w = tip.offsetWidth, h = tip.offsetHeight;
    let x = e.clientX + 14, y = e.clientY + 14;
    if (x + w > window.innerWidth - 8) x = e.clientX - w - 14;
    if (y + h > window.innerHeight - 8) y = e.clientY - h - 14;
    tip.style.left = x + "px";
    tip.style.top = y + "px";
  });

  /* ---------- start ---------- */
  async function start() {
    try {
      state.meta = await api("/api/meta");
      $("#yard-name").textContent = state.meta.name;
      $("#yard-sub").textContent = state.meta.mode === "demo" ? "demo network: nothing really runs" : state.meta.config;
      $("#foot-mode").textContent = state.meta.mode === "demo" ? "Demo mode" : "Config " + state.meta.config;
      $("#foot-tz").textContent = "Timetables in " + state.meta.timezone + ", shown in your local time";
      $("#foot-version").textContent = "railyard " + state.meta.version + (state.meta.read_only ? " · read-only panel" : "");
      document.title = state.meta.name + " · railyard";
      $("#ticker-msg").textContent = "All lines are shown on the network map";
    } catch (e) { /* the page render reports it */ }
    window.addEventListener("hashchange", () => render(false));
    setInterval(tickClock, 1000);
    setInterval(() => { if (state.route && state.route.name === "graph") render(true); }, 30000);
    tickClock();
    await render(false);
    connect();
  }
  start();
})();
