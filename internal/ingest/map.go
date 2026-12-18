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
  #map{position:absolute;inset:0}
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
</style>
</head>
<body>
<div id="map"></div>
<div class="panel">
  <h1>الموقع الحالي</h1>
  <div class="row"><span>الجهاز</span><b id="dev">—</b></div>
  <div class="row"><span>السرعة</span><b id="spd">—</b></div>
  <div class="row"><span>آخر تحديث</span><b id="age">—</b></div>
  <div class="row"><span>الحالة</span><b id="online">—</b></div>
  <div class="row"><span>الإحداثيات</span><b id="ll">—</b></div>
  <div class="state" id="state">جارٍ التحميل…</div>
</div>
<script>
const params = new URLSearchParams(location.search);
const token = params.get("token") || "";
const device = params.get("device") || "karim-phone";
const refreshMs = 5000;

// State first: a failure while building the map must not leave these uninitialised,
// because the panel has to keep working even when the map does not.
let marker = null, trail = null, lastTs = 0, map = null, centered = false;

try {
  map = new maplibregl.Map({
  container: "map",
  style: {
    version: 8,
    sources: {
      osm: {
        type: "raster",
        tiles: ["https://tile.openstreetmap.org/{z}/{x}/{y}.png"],
        tileSize: 256,
        attribution: "© OpenStreetMap contributors"
      }
    },
    layers: [{ id: "osm", type: "raster", source: "osm" }]
  },
  center: [50.0888, 26.4207],
  zoom: 13
});
  map.addControl(new maplibregl.NavigationControl({}), "top-left");
} catch (e) {
  // Keep whatever reference we have: a failing control must not throw away a map that
  // is already drawing, which is exactly what an invalid control position used to do.
  console.warn("map setup incomplete", e);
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

function drawOnMap(mine, latest) {
  if (!map) return;
  const coords = [latest.Lon, latest.Lat];
  if (!marker) {
    // Default marker: the custom-element path depends on the style being ready, the
    // built-in one does not. A visible dot beats a styled one.
    marker = new maplibregl.Marker({ color: "#0ea5e9" }).setLngLat(coords).addTo(map);
    map.jumpTo({ center: coords, zoom: 15 });
  } else {
    marker.setLngLat(coords);
  }
  if (!map.isStyleLoaded()) return; // the trail is a style source; the marker is not
  const line = mine.slice().reverse().map(p => [p.Lon, p.Lat]);
  const geojson = { type: "Feature", geometry: { type: "LineString", coordinates: line } };
  if (!trail) {
    map.addSource("trail", { type: "geojson", data: geojson });
    map.addLayer({ id: "trail", type: "line", source: "trail",
      paint: { "line-color": "#38bdf8", "line-width": 3, "line-opacity": 0.55 } });
    trail = true;
  } else {
    map.getSource("trail").setData(geojson);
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
      drawOnMap(mine, latest);
    } catch (e) {
      setState("تعذّر رسم النقطة: " + (e && e.message ? e.message : "خطأ"), "err");
      console.warn("map draw skipped", e);
      return;
    }
    document.getElementById("dev").textContent = device;
    document.getElementById("spd").textContent = latest.SpeedKmh.toFixed(1) + " كم/س";
    document.getElementById("ll").textContent = latest.Lat.toFixed(5) + ", " + latest.Lon.toFixed(5);
    lastTs = latest.Timestamp * 1000;
    const age = (Date.now() - lastTs) / 1000;
    document.getElementById("age").textContent = fmtAge(age);
    if (age > 300) setState("الموقع قديم: " + fmtAge(age) + ".", "warn");
    else setState("يستقبل الآن — تحديث كل 5 ثوانٍ.", "ok");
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
