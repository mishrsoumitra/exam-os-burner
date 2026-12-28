"use strict";
const $ = (id) => document.getElementById(id);
const chosen = new Map();   // drive key: drive
const assigned = new Map(); // drive key: student number typed or proposed
let people = null, byId = new Map();
let drives = [], state = null, token = sessionStorage.getItem("token"), gone = false, localError = "";

const key = (d) => [d.id, d.name, d.serial, d.size, d.port].join("\n");
const gb = (n) => n >= 1e9 ? (n / 1e9).toFixed(1) + " GB" : Math.round(n / 1e6) + " MB";
const many = (n) => n + (n === 1 ? " drive" : " drives");

function el(tag, text, cls) {
  const e = document.createElement(tag);
  if (text !== undefined) e.textContent = text; // drive names are never read as HTML
  if (cls) e.className = cls;
  return e;
}

async function api(path, body) {
  const r = await fetch("/api/" + path, { method: "POST", headers: { "X-Token": token || "" }, body: JSON.stringify(body || {}) });
  if (r.status === 403) throw new Error("This page has lost its connection. Quit Exam Burner and open it again.");
  const v = await r.json();
  if (!r.ok) throw new Error(v.error);
  return v;
}

const natural = new Intl.Collator("en", { numeric: true }).compare;

// Gives a chosen drive the first student who has no drive yet.
function choose(d) {
  const k = key(d);
  chosen.set(k, d);
  if (!people || assigned.has(k)) return;
  const taken = new Set(assigned.values());
  const next = people.find((p) => !p.done && !taken.has(p.id));
  assigned.set(k, next ? next.id : "");
}
function unchoose(k) { chosen.delete(k); assigned.delete(k); }
function unchooseAll() { chosen.clear(); assigned.clear(); }

async function loadPeople() {
  people = state.students ? await api("roster") : null;
  byId = new Map((people || []).map((p) => [p.id, p]));
}

const targets = () => [...chosen].map(([k, d]) => ({ ...d, student_id: people ? assigned.get(k) || "" : "" }));

function studentCell(cell, k, j, busy) {
  if (chosen.has(k) && people && !busy) {
    const i = el("input"), n = el("div", "", "serial");
    const show = () => {
      const p = byId.get(i.value.trim());
      n.textContent = p ? p.name + (p.done ? " (already has a drive)" : "") : i.value.trim() ? "Not on the list" : "Type a student number";
      n.classList.toggle("bad", !p);
    };
    i.value = assigned.get(k) || "";
    i.setAttribute("aria-label", "Student number");
    i.oninput = () => { assigned.set(k, i.value.trim()); show(); };
    show();
    return cell.append(i, n);
  }
  if (j && j.student_id) return cell.append(el("div", j.student_name), el("div", j.student_id, "serial"));
  cell.append(j && j.stage === "done" ? "No student" : "-");
}

async function act(f) {
  localError = "";
  try { await f(); } catch (e) { localError = e.message; }
  await refresh();
}

function status(cell, j) {
  if (!j) return;
  if (j.stage === "done") return cell.append(el("span", state.mode === "check" ? "Matches the image" : "Written and checked", "good"));
  if (j.stage === "failed") return cell.append(el("span", "Failed: " + (j.error || "unknown"), "bad"));
  const names = { waiting: "Waiting", preparing: "Preparing", writing: "Writing", checking: "Checking" };
  cell.append(el("div", names[j.stage] || j.stage));
  if (j.total) {
    const p = el("progress");
    p.max = j.total; p.value = j.done || 0;
    cell.append(p);
  }
}

function render() {
  const s = state;
  $("demo").hidden = !s.demo;
  $("who").textContent = s.email || "";
  $("signout").hidden = !s.email && s.phase !== "error";
  const problem = localError || (s.phase === "error" ? s.message : s.phase === "ready" ? s.message : "");
  $("problem").textContent = problem;
  $("problem").hidden = !problem;
  $("signin").hidden = !(s.phase === "signedout" || s.phase === "error");
  $("work").hidden = s.phase !== "working";
  $("ready").hidden = s.phase !== "ready";
  if (s.phase === "working") {
    $("worktext").textContent = s.message;
    const down = s.release && s.done < s.release.size;
    if (down) $("workbar").value = s.done / s.release.size; else $("workbar").removeAttribute("value");
    $("worknum").textContent = down ? gb(s.done) + " of " + gb(s.release.size) : "";
  }
  if (s.phase !== "ready") return;
  $("image").textContent = `Image ${s.release.version} (release ${s.release.release}) is downloaded and its signature is good.`;

  const jobs = new Map(s.jobs.map((j) => [key(j.drive), j]));
  const rows = drives.slice();
  for (const j of s.jobs) if (!rows.some((d) => key(d) === key(j.drive))) rows.push({ ...j.drive, gone: true });
  $("none").hidden = rows.length > 0;
  $("table").hidden = rows.length === 0;
  $("liststate").textContent = s.students
    ? `${s.students.total} students, ${s.students.done} have a drive with this image.`
    : "No list loaded. Drives are written without a student.";
  $("load").disabled = $("unload").disabled = s.burning;
  $("unload").hidden = !s.students;
  const typing = document.activeElement && document.activeElement.getAttribute("aria-label") === "Student number";
  const had = document.activeElement && document.activeElement.dataset.key;
  if (!typing) $("rows").replaceChildren(...rows.map((d) => {
    const tr = el("tr"), box = el("input"), k = key(d);
    box.type = "checkbox"; box.dataset.key = k;
    box.checked = chosen.has(k); box.disabled = s.burning || !!d.gone;
    box.setAttribute("aria-label", "Choose " + (d.name || d.id));
    box.onchange = () => { box.checked ? choose(d) : unchoose(k); render(); };
    const c0 = el("td"), c1 = el("td"), c5 = el("td"), c6 = el("td");
    c0.append(box);
    c1.append(el("div", d.name || "USB drive"), el("div", d.serial || "no serial number", "serial"));
    studentCell(c6, k, jobs.get(k), s.burning);
    status(c5, jobs.get(k));
    tr.append(c0, c1, el("td", gb(d.size)), el("td", d.labels || "-"), el("td", d.port || "-", "serial"), c6, c5);
    return tr;
  }));
  if (had) for (const b of $("rows").querySelectorAll("input")) if (b.dataset.key === had) b.focus();
  $("all").checked = drives.length > 0 && chosen.size === drives.length;
  $("all").disabled = s.burning;
  $("write").disabled = $("check").disabled = s.burning || chosen.size === 0;
  $("write").textContent = chosen.size ? "Write " + many(chosen.size) : "Write drives";
  $("cancel").hidden = !s.burning;
  $("count").textContent = s.written ? many(s.written) + " written since you opened the app" : "";
  $("log").textContent = "Every result is saved in " + s.log;
}

async function refresh() {
  if (gone) return;
  try {
    const was = state && state.burning;
    state = await api("state");
    if (was && !state.burning) unchooseAll(); // so finished drives are not erased again by mistake
    if (!!state.students !== !!people || (was && !state.burning)) await loadPeople();
    if (state.phase === "ready" && !state.burning) {
      drives = ((await api("drives")) || []).sort((a, b) => natural(a.port + a.id, b.port + b.id));
      const now = new Set(drives.map(key));
      for (const k of chosen.keys()) if (!now.has(k)) unchoose(k);
    }
    render();
  } catch (e) {
    $("problem").textContent = e instanceof TypeError ? "Exam Burner is not running. Open it again." : e.message;
    $("problem").hidden = false;
  }
}

$("google").onclick = () => act(async () => { location.href = (await api("signin")).url; });
$("signout").onclick = () => act(async () => { unchooseAll(); await api("signout"); });
$("quit").onclick = () => act(async () => {
  await api("quit");
  gone = true;
  document.querySelector("main").replaceChildren(el("p", "Exam Burner is closed and the image was deleted from this computer. You can close this tab.", "note"));
});
$("cancel").onclick = () => act(() => api("cancel"));
$("all").onchange = () => {
  if ($("all").checked) drives.forEach(choose); else unchooseAll();
  render();
};
$("check").onclick = () => act(() => api("start", { mode: "check", drives: targets() }));
$("write").onclick = () => {
  const n = chosen.size;
  $("asktitle").textContent = "Erase " + many(n) + "?";
  $("asklist").replaceChildren(...targets().map((d) => {
    const p = byId.get(d.student_id);
    return el("li", `${d.name || "USB drive"}, ${gb(d.size)}, port ${d.port || "unknown"}${d.labels ? ", holds " + d.labels : ""}` +
      (people ? `: for ${p ? p.name + " (" + p.id + ")" + (p.done ? ", who already has a drive" : "") : "nobody"}` : ""));
  }));
  $("typedlabel").textContent = `Type ${n} to confirm the number of drives:`;
  $("typed").value = ""; $("go").disabled = true;
  $("typed").oninput = () => { $("go").disabled = $("typed").value.trim() !== String(n); };
  $("ask").showModal();
};
$("no").onclick = () => $("ask").close();
$("go").onclick = () => { $("ask").close(); act(() => api("start", { mode: "write", drives: targets() })); };

$("load").onclick = () => $("file").click();
$("file").onchange = () => act(async () => {
  const f = $("file").files[0];
  if (!f) return;
  let csv;
  try { csv = new TextDecoder("utf-8", { fatal: true }).decode(await f.arrayBuffer()); }
  catch { throw new Error('Save the list as "CSV UTF-8" and try again.'); }
  finally { $("file").value = ""; }
  if (!csv) throw new Error("The list is empty.");
  await api("students", { csv });
  unchooseAll();
  state = await api("state");
  await loadPeople();
});
$("unload").onclick = () => act(async () => { await api("students", { csv: "" }); unchooseAll(); });

(async () => {
  const launch = location.hash.slice(1);
  if (launch) {
    history.replaceState(null, "", "/");
    const r = await fetch("/api/session", { method: "POST", headers: { "X-Launch": launch } });
    if (r.ok) { token = (await r.json()).token; sessionStorage.setItem("token", token); }
  }
  for (;;) { await refresh(); if (gone) return; await new Promise((r) => setTimeout(r, state && state.burning ? 700 : 1500)); }
})();
