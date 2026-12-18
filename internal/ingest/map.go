package ingest

import (
	"html/template"
	"net/http"
)

// mapPage is the smallest thing that proves the chain end to end: one device, its
// latest position, drawn on a map, refreshed on a timer. It reads the same token as
// the read API, so it is not a second way in.
var mapTmpl = template.Must(template.New("map").Parse(`<!doctype html>
<html lang="ar" dir="rtl">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>الموقع الحالي</title>
<link rel="stylesheet" href="https://unpkg.com/maplibre-gl@4.7.1/dist/maplibre-gl.css">
<script src="https://unpkg.com/maplibre-gl@4.7.1/dist/maplibre-gl.js"></script>
<style>
  html,body{margin:0;height:100%;font-family:system-ui,"Segoe UI",Tahoma,sans-serif;background:#0f172a;color:#e2e8f0}
  #map{position:absolute;inset:0;background:#e8e6e1}
  .basemap{position:absolute;bottom:12px;right:12px;z-index:3;max-width:min(420px,80vw);
           font-size:12px;line-height:1.6;padding:8px 12px;border-radius:10px;
           background:rgba(15,23,42,.92);border:1px solid #334155;color:#cbd5e1}
  .basemap.warn{color:#fbbf24}
  .basemap.err{color:#f87171}
  .panel{position:absolute;top:12px;right:12px;z-index:2;background:rgba(15,23,42,.92);
         border:1px solid #334155;border-radius:12px;padding:12px 16px;min-width:210px;
         box-shadow:0 8px 24px rgba(0,0,0,.35)}
  .panel h1{font-size:15px;margin:0 0 8px;font-weight:600}
  .row{display:flex;justify-content:space-between;gap:12px;font-size:13px;padding:3px 0;color:#cbd5e1}
  .row b{color:#e2e8f0;font-weight:600}
  .state{font-size:13px;margin-top:8px;padding:6px 8px;border-radius:8px;background:#1e293b;color:#94a3b8}
  .state.ok{color:#4ade80}
  .state.warn{color:#fbbf24}
  .state.err{color:#f87171}
  .dot{width:14px;height:14px;border-radius:50%;background:#38bdf8;border:3px solid #0ea5e9;
       box-shadow:0 0 0 6px rgba(56,189,248,.25)}
  /* Narrow screens: the panel becomes a bottom sheet, so it never covers the map it
     describes. Collapsed it is one bar; open it takes at most half the screen. */
  .sheet-bar{display:none}
  @media (max-width:640px){
    .panel{top:auto;bottom:0;right:0;left:0;min-width:0;padding:0;
           border-radius:14px 14px 0 0;max-height:50vh;display:flex;flex-direction:column}
    .panel-body{display:none;overflow-y:auto;padding:0 14px 12px}
    .panel.open .panel-body{display:block}
    .sheet-bar{display:flex;align-items:center;justify-content:space-between;gap:10px;width:100%;
               background:transparent;border:0;color:#e2e8f0;font:inherit;font-size:13px;
               padding:12px 14px;cursor:pointer;text-align:right}
    .sheet-bar .chev{transition:transform .2s;color:#94a3b8}
    .panel.open .sheet-bar .chev{transform:rotate(180deg)}
    .basemap{bottom:auto;top:12px;right:12px;left:12px;max-width:none}
  }
</style>
</head>
<body>
<div id="map"></div>
<div id="basemap" class="basemap" hidden></div>
<div class="panel" id="panel">
  <button class="sheet-bar" id="sheetBar" type="button" aria-expanded="false" aria-controls="panelBody">
    <span id="barDev">—</span>
    <span id="barSpd">—</span>
    <span id="barState">—</span>
    <span class="chev">▾</span>
  </button>
  <div class="panel-body" id="panelBody">
  <h1>الموقع الحالي</h1>
  <div class="row"><span>الجهاز</span><b id="dev">—</b></div>
  <div class="row"><span>السرعة</span><b id="spd">—</b></div>
  <div class="row"><span>الدقة (تقدير الخطأ)</span><b id="acc">—</b></div>
  <div class="row"><span>البطارية</span><b id="batt">—</b></div>
  <div class="row"><span>آخر تحديث</span><b id="age">—</b></div>
  <div class="row"><span>آخر ظهور (الخادم)</span><b id="seen">—</b></div>
  <div class="row"><span>الحالة</span><b id="online">—</b></div>
  <div class="row"><span>المسافة المقيسة</span><b id="dist">—</b></div>
  <div class="row"><span>متوسط السرعة (مقيس)</span><b id="avg">—</b></div>
  <div class="row"><span>انقطاعات</span><b id="gaps">—</b></div>
  <div class="row"><span>الإحداثيات</span><b id="ll">—</b></div>
  <div class="state" id="state">جارٍ التحميل…</div>
  </div>
</div>
<script>
const params = new URLSearchParams(location.search);
const token = params.get("token") || "";
const device = params.get("device") || "karim-phone";
const refreshMs = 5000;

// On a phone the panel is a bottom sheet: a compact bar with device, speed and state, tapped
// to open. Collapsed it covers nothing; open it takes at most half the height.
const panelEl = document.getElementById("panel");
document.getElementById("sheetBar").addEventListener("click", () => {
  const open = panelEl.classList.toggle("open");
  document.getElementById("sheetBar").setAttribute("aria-expanded", open ? "true" : "false");
});

// State first: a failure while building the map must not leave these uninitialised,
// because the panel has to keep working even when the map does not.
let marker = null, gapMarkers = [], lastTs = 0, map = null, centered = false;

// Two global basemaps, tried in order. Neither is bundled with the service: a bundled set
// of tiles only covers the city it was cut from, so a device anywhere else would sit on a
// blank canvas. The bundled Dammam tiles stay for the offline demo only.
const BASEMAPS = [
  { name: "خادمنا",
    tiles: ["/tiles/{z}/{x}/{y}.png"],
    attribution: "© OpenStreetMap contributors · Imagery © Esri, Maxar, Earthstar Geographics" },
  { name: "OpenStreetMap",
    tiles: ["https://tile.openstreetmap.org/{z}/{x}/{y}.png"],
    attribution: "© OpenStreetMap contributors" },
  { name: "Esri World Imagery",
    tiles: ["https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}"],
    attribution: "Tiles © Esri — Source: Esri, Maxar, Earthstar Geographics" }
];
let basemapIndex = 0, tileErrors = 0, switched = false;

function basemapBanner(text, kind) {
  const el = document.getElementById("basemap");
  el.hidden = !text;
  el.textContent = text || "";
  el.className = "basemap" + (kind ? " " + kind : "");
}

function styleFor(b) {
  return {
    version: 8,
    sources: { base: { type: "raster", tiles: b.tiles, tileSize: 256, attribution: b.attribution } },
    // A light background layer, so a tile that never arrives shows as an empty map rather
    // than the page's dark colour, which reads as "the app is broken" instead of "no tiles".
    layers: [
      { id: "bg", type: "background", paint: { "background-color": "#e8e6e1" } },
      { id: "base", type: "raster", source: "base" }
    ]
  };
}

function initMap() {
  if (map || typeof maplibregl === "undefined") return;
  try {
    map = new maplibregl.Map({
      container: "map",
      style: styleFor(BASEMAPS[basemapIndex]),
      center: [50.0888, 26.4207],
      zoom: 13
    });
    map.addControl(new maplibregl.NavigationControl({}), "top-left");
    map.on("load", () => basemapBanner("", ""));
    map.on("error", (e) => {
      const msg = (e && e.error && e.error.message) || "";
      const aboutTiles = (e && e.sourceId === "base") || /tile|Tile|403|429|401|NetworkError|Failed to fetch/i.test(msg);
      if (!aboutTiles) return;
      tileErrors++;
      if (tileErrors === 1) {
        basemapBanner("تعذّر تحميل بعض بلاطات " + BASEMAPS[basemapIndex].name + "…", "warn");
      }
      if (tileErrors >= 3 && !switched && basemapIndex + 1 < BASEMAPS.length) {
        switched = true;
        basemapIndex++;
        map.setStyle(styleFor(BASEMAPS[basemapIndex]));
        basemapBanner("خريطة الأساس: " + BASEMAPS[basemapIndex].name + " — تعذّر تحميل " +
          BASEMAPS[0].name + " من هذه الشبكة.", "warn");
      } else if (tileErrors >= 8) {
        basemapBanner("تعذّر تحميل خريطة الأساس من هذه الشبكة. النقطة والأرقام صحيحة، والخريطة وحدها غير متاحة.", "err");
      }
    });
  } catch (e) {
    // Keep whatever reference we have: a failing control must not throw away a map that
    // is already drawing, which is exactly what an invalid control position used to do.
    console.warn("map setup incomplete", e);
  }
}

// The map library comes from a CDN. If that CDN is slow or blocked, the page used to sit
// there dark with no explanation, so the library gets a second CDN and the user gets a
// sentence either way. The panel keeps working throughout: it never needed the map.
let libTries = 0;
function ensureMapLib() {
  if (typeof maplibregl !== "undefined") { initMap(); return true; }
  return false;
}
if (!ensureMapLib()) {
  basemapBanner("جارٍ تحميل مكتبة الخريطة…", "warn");
  const iv = setInterval(() => {
    libTries++;
    if (ensureMapLib()) { clearInterval(iv); basemapBanner("", ""); return; }
    if (libTries === 16) {
      const s = document.createElement("script");
      s.src = "https://cdn.jsdelivr.net/npm/maplibre-gl@4.7.1/dist/maplibre-gl.js";
      s.onerror = () => basemapBanner("تعذّر تحميل مكتبة الخريطة. الأرقام في اللوحة صحيحة، والخريطة لن تُرسم.", "err");
      document.head.appendChild(s);
    }
    if (libTries > 40) {
      clearInterval(iv);
      basemapBanner("تعذّر تحميل مكتبة الخريطة. الأرقام في اللوحة صحيحة، والخريطة لن تُرسم.", "err");
    }
  }, 500);
}

function setState(text, kind) {
  const el = document.getElementById("state");
  el.textContent = text;
  el.className = "state" + (kind ? " " + kind : "");
}

function fmtAge(seconds) {
  if (seconds < 60) return "قبل " + Math.round(seconds) + " ثانية";
  if (seconds < 3600) return "قبل " + Math.round(seconds / 60) + " دقيقة";
  return "قبل " + Math.round(seconds / 3600) + " ساعة";
}

function fmtSeen(tsMs) {
  const d = new Date(tsMs);
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  return hh + ":" + mm + " — " + fmtAge((Date.now() - tsMs) / 1000);
}

// The offline rule is not a second copy of a number in the page: the server publishes the
// threshold it actually applies (offline_after_seconds) and when it last heard from each
// device, and the page repeats both. A hardcoded copy here would drift from the server.
async function refreshStatus() {
  try {
    const res = await fetch("/api/devices/status?token=" + encodeURIComponent(token), { cache: "no-store" });
    if (!res.ok) return null;
    const data = await res.json();
    const row = (data.devices || []).find(d => d.device === device);
    return { row: row || null, offlineAfter: data.offline_after_seconds || 0 };
  } catch (e) { console.warn("status unavailable", e); return null; }
}

function placeMarker(latest) {
  if (!map) return;
  const coords = [latest.Lon, latest.Lat];
  if (!marker) {
    marker = new maplibregl.Marker({ color: "#0ea5e9" }).setLngLat(coords).addTo(map);
    map.jumpTo({ center: coords, zoom: 15 });
  } else {
    marker.setLngLat(coords);
  }
}

// Draws what was measured as a solid line and every silence as a dashed red line with a
// label. The dashed line is never presented as a road the vehicle drove: it says how long
// the platform heard nothing, and the panel keeps that distance out of the totals.
function setTripNumbers(t) {
  const legs = (t.legs || []).filter(l => (l.coords || []).length > 1);
  const gaps = t.gaps || [];
  if (legs.length === 0) {
    // Nothing measured is not the same as zero metres. With no leg there is no distance to
    // report, and a bare dash reads as a broken page rather than an honest empty state.
    document.getElementById("dist").textContent = "لا يوجد مقطع مقيس بعد";
    document.getElementById("avg").textContent = "لا يوجد مقطع مقيس";
  } else {
    document.getElementById("dist").textContent = (t.measured_m / 1000).toFixed(2) + " كم";
    document.getElementById("avg").textContent = (t.avg_kmh || 0).toFixed(1) + " كم/س";
  }
  document.getElementById("gaps").textContent = gaps.length === 0
    ? "لا يوجد" : gaps.length + " (" + (t.hidden_m / 1000).toFixed(0) + " كم غير مقيسة)";
}

function drawTrips(t) {
  // The numbers are the point, so they are set before anything that can fail: a basemap that
  // never finishes loading used to leave distance and average as a bare dash.
  setTripNumbers(t);
  if (!map || !map.isStyleLoaded()) return;
  const legs = (t.legs || []).filter(l => (l.coords || []).length > 1);
  const measured = {
    type: "FeatureCollection",
    features: legs.map(l => ({ type: "Feature", geometry: { type: "LineString", coordinates: l.coords } }))
  };
  const gapFeatures = (t.gaps || []).map(g => ({
    type: "Feature",
    geometry: { type: "LineString", coordinates: [[g.from_lon, g.from_lat], [g.to_lon, g.to_lat]] }
  }));
  const gaps = { type: "FeatureCollection", features: gapFeatures };

  if (!map.getSource("measured")) {
    map.addSource("measured", { type: "geojson", data: measured });
    map.addLayer({ id: "measured", type: "line", source: "measured",
      paint: { "line-color": "#38bdf8", "line-width": 4, "line-opacity": 0.85 } });
    map.addSource("gaps", { type: "geojson", data: gaps });
    map.addLayer({ id: "gaps", type: "line", source: "gaps",
      paint: { "line-color": "#f87171", "line-width": 2, "line-dasharray": [2, 2], "line-opacity": 0.9 } });
  } else {
    map.getSource("measured").setData(measured);
    map.getSource("gaps").setData(gaps);
  }

  gapMarkers.forEach(m => m.remove());
  gapMarkers = (t.gaps || []).map(g => new maplibregl.Marker({ color: "#f87171" })
    .setLngLat([g.from_lon, g.from_lat])
    .setPopup(new maplibregl.Popup({ offset: 16 }).setText("لا بيانات لمدة " + g.label))
    .addTo(map));

}

async function refreshTrips() {
  try {
    const res = await fetch("/api/trips?limit=500&device=" + encodeURIComponent(device) +
      "&token=" + encodeURIComponent(token), { cache: "no-store" });
    if (!res.ok) { document.getElementById("dist").textContent = "تعذّر جلب المسافة"; return; }
    drawTrips(await res.json());
  } catch (e) {
    console.warn("trips unavailable", e);
    document.getElementById("dist").textContent = "تعذّر جلب المسافة";
  }
}

async function tick() {
  if (!token) { setState("الرابط لا يحتوي على رمز القراءة. أضف ?token=…", "err"); return; }
  try {
    const res = await fetch("/api/positions/latest?limit=200&token=" + encodeURIComponent(token), { cache: "no-store" });
    if (res.status === 401) { setState("الرمز غير صحيح.", "err"); return; }
    if (!res.ok) { setState("الخدمة لم تُجب (" + res.status + ").", "err"); return; }
    const data = await res.json();
    const mine = (data.positions || []).filter(p => p.DeviceID === device);
    if (mine.length === 0) {
      setState("لم يصل أي موقع من " + device + " بعد.", "warn");
      document.getElementById("dev").textContent = device;
    document.getElementById("barDev").textContent = device;
    document.getElementById("barSpd").textContent = latest.SpeedKmh.toFixed(1) + " كم/س";
      return;
    }
    const latest = mine[0];
    // The basemap follows the data: the first real report moves the view to wherever the
    // device actually is, instead of leaving the operator looking at a default city.
    if (!centered && map) {
      map.jumpTo({ center: [latest.Lon, latest.Lat], zoom: 15 });
      centered = true;
    }
    // The panel must update even if the map cannot: drawing is the fragile part, the
    // numbers are the point. Sources and layers also throw before the style has loaded,
    // so drawing is skipped until the map is ready rather than blocking the update.
    try {
      placeMarker(latest);
    } catch (e) {
      // Drawing is the fragile part; the numbers below must update regardless.
      console.warn("map draw skipped", e);
    }
    await refreshTrips();
    document.getElementById("dev").textContent = device;
    document.getElementById("spd").textContent = latest.SpeedKmh.toFixed(1) + " كم/س";
    // Labelled, not just "lat, lon": in a right-to-left layout a bare pair of numbers reads
    // backwards, and reading a position to someone in the wrong order is a real mistake.
    document.getElementById("ll").textContent =
      "خط العرض " + latest.Lat.toFixed(5) + " · خط الطول " + latest.Lon.toFixed(5);
    // A device that does not send accuracy or battery is shown as not sending it, never as
    // zero: zero would read as a perfect fix and a flat battery.
    document.getElementById("acc").textContent = latest.AccuracyM > 0
      ? "±" + latest.AccuracyM.toFixed(1) + " م" : "لم يرسلها الجهاز";
    document.getElementById("batt").textContent = latest.Battery > 0
      ? latest.Battery.toFixed(0) + "%" : "لم يرسلها الجهاز";
    lastTs = latest.Timestamp * 1000;
    const age = (Date.now() - lastTs) / 1000;
    document.getElementById("age").textContent = fmtAge(age);

    const st = await refreshStatus();
    const offlineAfter = (st && st.offlineAfter) ? st.offlineAfter : 300;
    const rule = "القاعدة: " + Math.round(offlineAfter / 60) + " دقائق بلا تقرير = غير متصل.";
    document.getElementById("seen").textContent = (st && st.row && st.row.last_seen)
      ? fmtSeen(Date.parse(st.row.last_seen)) : "لا يوجد تقرير مسجّل";
    const online = !!(st && st.row && st.row.online);
    document.getElementById("online").textContent = online ? "متصل" : "غير متصل";
    document.getElementById("barState").textContent = online ? "متصل" : "غير متصل";
    if (online) setState("يستقبل الآن — تحديث كل 5 ثوانٍ. " + rule, "ok");
    else setState("غير متصل — " + fmtAge(age) + ". " + rule, "warn");
  } catch (e) {
    setState("خطأ: " + (e && e.message ? e.message : "تعذّر الوصول إلى الخدمة"), "err");
  }
}

tick();
setInterval(tick, refreshMs);
</script>
</body>
</html>`))

func (s *Server) mapPage(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		http.Error(w, "unauthorized: this page needs ?token=…", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := mapTmpl.Execute(w, nil); err != nil {
		s.Log.Error("map render", "err", err)
	}
}
