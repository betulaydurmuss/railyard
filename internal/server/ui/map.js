/* railyard drawings: the network map, a line's strip diagram, the train
   graph and small tick strips. Everything is plain SVG built as strings. */
(function () {
  "use strict";

  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  function dur(ns) {
    const s = ns / 1e9;
    if (!isFinite(s) || s <= 0) return "0s";
    if (s < 10) return s.toFixed(1) + "s";
    if (s < 90) return Math.round(s) + "s";
    if (s < 5400) return Math.floor(s / 60) + "m " + String(Math.round(s % 60)).padStart(2, "0") + "s";
    return Math.floor(s / 3600) + "h " + String(Math.round((s % 3600) / 60)).padStart(2, "0") + "m";
  }
  function hhmm(d) {
    const t = new Date(d);
    return String(t.getHours()).padStart(2, "0") + ":" + String(t.getMinutes()).padStart(2, "0");
  }
  function hhmmss(d) {
    const t = new Date(d);
    return hhmm(t) + ":" + String(t.getSeconds()).padStart(2, "0");
  }

  // light reports whether text on a colour should be dark.
  function light(hex) {
    const n = parseInt(String(hex).slice(1), 16);
    const r = (n >> 16) & 255, g = (n >> 8) & 255, b = n & 255;
    return (0.299 * r + 0.587 * g + 0.114 * b) > 170;
  }

  function departs(l) {
    if (l.schedule) {
      const m = /^@every (.+)$/.exec(l.schedule);
      if (m) return "every " + m[1].replace(/0s$/, "").replace(/m0$/, "m");
      return l.schedule;
    }
    if (l.follows && l.follows.length) return "after " + l.follows.join(", ");
    return "by hand";
  }

  function clip(s, n) { s = String(s || ""); return s.length > n ? s.slice(0, n - 1) + "…" : s; }

  /* ---------- network map ---------- */

  const COL = 150, LANE = 48, GUTTER = 210, TOP = 34;

  // layout places every line on its own row, followers directly beneath
  // the line they follow and starting where it ends.
  function layout(lines) {
    const byId = {};
    lines.forEach((l) => { byId[l.id] = l; });
    const info = {};
    function span(l) { return 1 + Math.max(0, ...l.stations.map((s) => s.depth)); }
    function lanes(l) {
      const per = {};
      l.stations.forEach((s) => { per[s.depth] = Math.max(per[s.depth] || 0, s.lane + 1); });
      return Math.max(1, ...Object.values(per));
    }
    function start(l, seen) {
      if (info[l.id] && info[l.id].col != null) return info[l.id].col;
      seen = seen || {};
      if (seen[l.id]) return 0;
      seen[l.id] = true;
      let c = 0;
      (l.follows || []).forEach((f) => { if (byId[f]) c = Math.max(c, start(byId[f], seen) + span(byId[f]) + 0.35); });
      info[l.id] = info[l.id] || {};
      info[l.id].col = c;
      return c;
    }
    lines.forEach((l) => start(l));
    // Row order: roots in file order, each followed by its followers.
    const order = [];
    const placed = {};
    function place(l) {
      if (placed[l.id]) return;
      placed[l.id] = true;
      order.push(l);
      lines.filter((f) => (f.follows || [])[0] === l.id).forEach(place);
    }
    lines.filter((l) => !(l.follows || []).length).forEach(place);
    lines.forEach(place);
    let y = TOP;
    let width = 0;
    order.forEach((l) => {
      const i = info[l.id];
      i.lanes = lanes(l);
      i.y = y + 22;
      i.h = (i.lanes - 1) * LANE + 70;
      y += i.h;
      i.x0 = GUTTER + 40 + i.col * COL;
      width = Math.max(width, i.x0 + (span(l) - 1) * COL + 110);
      i.pos = {};
      l.stations.forEach((s) => { i.pos[s.id] = [i.x0 + s.depth * COL, i.y + s.lane * LANE]; });
    });
    return { order, info, width: Math.max(width, 900), height: y + 10 };
  }

  function track(a, b) {
    const [x1, y1] = a, [x2, y2] = b;
    const dy = Math.abs(y2 - y1);
    if (dy < 1) return `M${x1} ${y1}H${x2}`;
    const knee = Math.max(x1, x2 - dy - 24);
    return `M${x1} ${y1}H${knee}L${knee + dy} ${y2}H${x2}`;
  }

  // stopStates says how to draw each station: from the trip in service,
  // otherwise from the failures of the last trip.
  function stopStates(l) {
    const st = {};
    if (l.in_service) {
      l.in_service.stops.forEach((s) => { st[s.station] = s.status; });
    } else if (l.last && l.last.failed) {
      l.last.failed.forEach((s) => { st[s] = "failed"; });
    }
    return st;
  }

  function networkMap(net) {
    const L = layout(net.lines);
    const parts = [];
    parts.push(`<rect class="ground" x="0" y="0" width="${L.width}" height="${L.height}" />`);
    // interchanges first so tracks sit on top
    net.lines.forEach((l) => {
      (l.follows || []).forEach((f) => {
        const src = L.info[f], dst = L.info[l.id];
        if (!src || !dst) return;
        const srcLine = net.lines.find((x) => x.id === f);
        const deep = srcLine.stations.reduce((a, s) => (s.depth > a.depth || (s.depth === a.depth && s.lane < a.lane) ? s : a), srcLine.stations[0]);
        const [sx, sy] = src.pos[deep.id];
        const tx = dst.x0 - 34, ty = dst.y;
        parts.push(`<path class="link" d="M${sx} ${sy}H${sx + 26}V${ty}H${tx}" />`);
        parts.push(`<rect class="interchange" x="${sx + 18}" y="${sy - 9}" width="16" height="18" rx="8" />`);
      });
    });
    L.order.forEach((l) => {
      const i = L.info[l.id];
      const states = stopStates(l);
      const color = esc(l.color);
      parts.push(`<g class="lane" data-line="${esc(l.id)}">`);
      parts.push(`<a href="#/line/${encodeURIComponent(l.id)}"><text class="lane-label" x="16" y="${i.y - 2}">${esc(l.name)}</text>` +
        `<text class="lane-sub" x="16" y="${i.y + 15}">${esc(departs(l))}${l.paused ? " · suspended" : ""}</text></a>`);
      parts.push(`<rect x="0" y="${i.y - 18}" width="7" height="40" fill="${color}" />`);
      const paused = l.paused ? " paused" : "";
      // the terminus and the tracks
      const tx = i.x0 - 34;
      l.stations.filter((s) => !(s.after || []).length).forEach((s) => {
        parts.push(`<path class="track${paused}" stroke="${color}" d="${track([tx, i.y], i.pos[s.id])}" />`);
      });
      l.stations.forEach((s) => {
        (s.after || []).forEach((a) => {
          parts.push(`<path class="track${paused}" stroke="${color}" d="${track(i.pos[a], i.pos[s.id])}" />`);
        });
      });
      parts.push(`<g class="terminus"><rect x="${tx - 14}" y="${i.y - 11}" width="28" height="22" rx="3" /><text x="${tx}" y="${i.y + 4}" text-anchor="middle">${esc(l.id.slice(0, 2).toUpperCase())}</text></g>`);
      l.stations.forEach((s) => {
        const [x, y] = i.pos[s.id];
        const state = states[s.id] || "";
        const lane = s.lane > 0 ? 1 : 0;
        const ty = lane ? y + 26 : y - 15;
        let mark = "";
        if (state === "failed") mark = `<path class="x" d="M${x - 5} ${y - 5}l10 10m0 -10l-10 10" />`;
        parts.push(`<g class="stop st-${state}" data-line="${esc(l.id)}" data-station="${esc(s.id)}" tabindex="0">` +
          `<circle cx="${x}" cy="${y}" r="9" />${mark}` +
          `<text x="${x}" y="${ty}" text-anchor="middle">${esc(s.name)}</text></g>`);
        if (state === "running" || state === "retrying") {
          const no = l.in_service ? l.in_service.number : "";
          const fill = state === "retrying" ? "#e08a00" : color;
          parts.push(`<g class="train"><rect x="${x - 21}" y="${y - (lane ? -12 : 40)}" width="42" height="17" rx="8.5" fill="${fill}" />` +
            `<text x="${x}" y="${y - (lane ? -24 : 28)}" text-anchor="middle">${state === "retrying" ? "RETRY" : "#" + esc(no)}</text></g>`);
        }
      });
      parts.push(`</g>`);
    });
    return `<svg class="map" viewBox="0 0 ${L.width} ${L.height}" role="img" aria-label="Network map">${parts.join("")}</svg>`;
  }

  function mapKey() {
    const sw = (inner) => `<svg viewBox="0 0 30 18" aria-hidden="true">${inner}</svg>`;
    return `<div class="key">
      <span>${sw('<path d="M2 9H28" stroke="#0098d4" stroke-width="6" stroke-linecap="round"/><circle cx="15" cy="9" r="5" fill="#fff" stroke="#151515" stroke-width="2.5"/>')}Station</span>
      <span>${sw('<rect x="3" y="2" width="24" height="12" rx="6" fill="#0098d4"/>')}Train in service</span>
      <span>${sw('<circle cx="15" cy="9" r="6" fill="#fff" stroke="#d42a1f" stroke-width="2.5"/><path d="M12 6l6 6m0-6l-6 6" stroke="#d42a1f" stroke-width="2"/>')}Failed last trip</span>
      <span>${sw('<path d="M2 9H28" stroke="#151515" stroke-width="2.5" stroke-dasharray="1 5" stroke-linecap="round"/>')}Interchange: departs on arrival</span>
      <span>${sw('<path d="M2 9H28" stroke="#9b4f96" stroke-width="6" stroke-dasharray="1.5 7"/>')}Suspended line</span>
    </div>`;
  }

  /* ---------- tick strip ---------- */

  function ticks(trips, big) {
    const cells = trips.slice().reverse().map((t) => {
      const cls = t.status === "ok" && t.retried ? "retried" : t.status;
      return `<i class="${esc(cls)}" data-tip="${esc(t.id + " · " + t.status + (t.retried ? ", retried" : "") + " · " + hhmm(t.due))}"></i>`;
    });
    return `<span class="ticks${big ? " big" : ""}">${cells.join("")}</span>`;
  }

  window.Yard = { esc, dur, hhmm, hhmmss, light, departs, networkMap, mapKey, ticks, clip };
})();
