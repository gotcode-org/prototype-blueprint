"use strict";

(() => {
  const TASK_PRIORITIES = ["LOW", "NORMAL", "HIGH", "CRITICAL"];
  const TASK_TYPES = ["FEATURE", "BUG", "CHORE", "R&D", "MAINTENANCE", "INFRA", "TASK"];

  const state = {
    board: null,
    view: window.location.hash === "#grid" ? "grid" : "board", // "board" | "grid"
    // Shared filters preserved across view switches & editor close
    filters: {
      search: "",
      milestone: "all", // "all" | "backlog" | <milestoneID>
      itemType: "all",  // "all" | "milestone" | "task" | "pr"
      status: "all",    // "all" | <STATUS>
      priority: "all",  // "all" | <PRIORITY>
    },
    sort: {
      key: "updated_at",
      dir: "desc",
    },
    // Active selection & editor state
    selected: null,        // { type: "milestone" | "task" | "pr", id: string } | null
    editorOpen: false,
    editorTab: "edit",     // "edit" | "plan" | "markdown" | "history"
    detail: null,
    editorError: "",
    editorDirty: false,
    editorBaseline: null,  // serialized form snapshot for dirty detection
    saving: false,
    dragTaskID: null,
  };

  let toastTimer = null;

  function showToast(msg, isError = false) {
    const el = document.getElementById("toast");
    el.textContent = msg;
    el.className = "toast" + (isError ? " error" : "");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add("hidden"), 3500);
  }

  async function api(path, options = {}) {
    const opts = {
      headers: { "Content-Type": "application/json" },
      ...options,
    };
    const res = await fetch(path, opts);
    if (res.status === 204) return null;
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data.error || `Request failed (${res.status})`);
    }
    return data;
  }

  function escapeHTML(str) {
    return String(str ?? "")
      .replaceAll("&", "&amp;")
      .replaceAll("<", "&lt;")
      .replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;")
      .replaceAll("'", "&#39;");
  }

  function formatDateShort(ts) {
    if (!ts) return "—";
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return ts;
    return d.toLocaleDateString(undefined, { month: "short", day: "numeric" }) +
      " " + d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
  }

  function formatDateFull(ts) {
    if (!ts) return "—";
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return ts;
    return d.toLocaleString();
  }

  function buildTaskToMilestoneMap() {
    const map = new Map();
    if (!state.board) return map;
    for (const m of state.board.milestones) {
      for (const tid of m.tasks || []) {
        map.set(tid, m);
      }
    }
    return map;
  }

  function matchesSearch(fields) {
    const q = state.filters.search.trim().toLowerCase();
    if (!q) return true;
    return fields.some((v) => String(v || "").toLowerCase().includes(q));
  }

  function hasActiveFilters() {
    return (
      state.filters.search.trim() !== "" ||
      state.filters.milestone !== "all" ||
      state.filters.status !== "all" ||
      state.filters.priority !== "all" ||
      (state.view === "grid" && state.filters.itemType !== "all")
    );
  }

  // --- Data Loading ---

  async function loadBoard(refreshEditor = false) {
    try {
      state.board = await api("/api/board");
      document.getElementById("app-version").textContent = state.board.app_version || "";
      document.getElementById("data-root").textContent = state.board.data_root || "";
      syncStatusFilterOptions();
      renderAll();
      if (refreshEditor && state.editorOpen && state.selected && !state.editorDirty) {
        await fetchItemDetail(state.selected.type, state.selected.id, state.editorTab);
      }
    } catch (err) {
      showToast(err.message, true);
    }
  }

  function syncStatusFilterOptions() {
    if (!state.board) return;
    const vs = state.board.valid_statuses;
    let statuses = [];
    if (state.view === "board" || state.filters.itemType === "task") {
      statuses = vs.task;
    } else if (state.filters.itemType === "milestone") {
      statuses = vs.milestone;
    } else if (state.filters.itemType === "pr") {
      statuses = vs.pull_request;
    } else {
      statuses = Array.from(new Set([...vs.task, ...vs.milestone, ...vs.pull_request]));
    }

    const sel = document.getElementById("filter-status");
    const prev = state.filters.status;
    if (prev !== "all" && !statuses.includes(prev)) {
      state.filters.status = "all";
    }
    sel.innerHTML = `<option value="all">All Statuses</option>` +
      statuses.map((s) => `<option value="${escapeHTML(s)}">${escapeHTML(s)}</option>`).join("");
    sel.value = state.filters.status;
  }

  function renderAll() {
    if (!state.board) return;
    renderSidebar();
    renderCommandBar();
    if (state.view === "board") {
      document.getElementById("view-board").classList.remove("hidden");
      document.getElementById("view-grid").classList.add("hidden");
      renderAgileBoard();
    } else {
      document.getElementById("view-board").classList.add("hidden");
      document.getElementById("view-grid").classList.remove("hidden");
      renderDataGrid();
    }
    renderEditorDrawerVisibility();
  }

  // --- Sidebar ---

  function renderSidebar() {
    const { milestones, tasks, pull_requests: prs } = state.board;
    const totalItems = milestones.length + tasks.length + prs.length;

    document.getElementById("count-board").textContent = String(tasks.length);
    document.getElementById("count-grid").textContent = String(totalItems);

    document.getElementById("nav-board").classList.toggle("active", state.view === "board");
    document.getElementById("nav-grid").classList.toggle("active", state.view === "grid");
    document.getElementById("nav-board").setAttribute("aria-current", state.view === "board" ? "page" : "false");
    document.getElementById("nav-grid").setAttribute("aria-current", state.view === "grid" ? "page" : "false");

    const taskMap = new Map(tasks.map((t) => [t.id, t]));
    const claimed = new Set();
    for (const m of milestones) {
      for (const tid of m.tasks || []) claimed.add(tid);
    }
    const backlogCount = tasks.filter((t) => !claimed.has(t.id)).length;

    const msItems = [
      `<div class="ms-nav-row">
        <button class="ms-nav-btn${state.filters.milestone === "all" ? " active" : ""}" data-ms-filter="all">
          <span class="ms-nav-title">All Milestones</span>
          <span class="ms-nav-count">${tasks.length}</span>
        </button>
      </div>`,
      `<div class="ms-nav-row">
        <button class="ms-nav-btn${state.filters.milestone === "backlog" ? " active" : ""}" data-ms-filter="backlog">
          <span class="ms-nav-title">Backlog (Unlinked)</span>
          <span class="ms-nav-count">${backlogCount}</span>
        </button>
      </div>`,
    ];

    for (const m of milestones) {
      const mTasks = (m.tasks || []).map((id) => taskMap.get(id)).filter(Boolean);
      const done = mTasks.filter((t) => String(t.status).toUpperCase() === "COMPLETED").length;
      const active = state.filters.milestone === m.id;
      msItems.push(`
        <div class="ms-nav-row">
          <button class="ms-nav-btn${active ? " active" : ""}" data-ms-filter="${escapeHTML(m.id)}" title="${escapeHTML(m.title)} (${escapeHTML(m.status)})">
            <span class="ms-nav-title">${escapeHTML(m.title)}</span>
            <span class="ms-nav-count">${done}/${mTasks.length}</span>
          </button>
          <button class="ms-edit-btn" data-open-type="milestone" data-open-id="${escapeHTML(m.id)}" title="Edit milestone ${escapeHTML(m.slug)}" aria-label="Edit milestone ${escapeHTML(m.title)}">✎</button>
        </div>
      `);
    }
    document.getElementById("sidebar-milestone-list").innerHTML = msItems.join("");

    const doneTasks = tasks.filter((t) => String(t.status).toUpperCase() === "COMPLETED").length;
    document.getElementById("sidebar-telemetry").innerHTML = `
      <div class="telemetry-cell"><span class="telemetry-val">${milestones.length}</span><span class="telemetry-lbl">Milestones</span></div>
      <div class="telemetry-cell"><span class="telemetry-val">${doneTasks}/${tasks.length}</span><span class="telemetry-lbl">Tasks</span></div>
      <div class="telemetry-cell"><span class="telemetry-val">${prs.length}</span><span class="telemetry-lbl">PRs</span></div>
    `;
  }

  function renderCommandBar() {
    const heading = document.getElementById("view-heading");
    const subtitle = document.getElementById("view-subtitle");
    const typeSelect = document.getElementById("filter-type");

    if (state.view === "board") {
      heading.textContent = "Agile Board";
      const filteredCount = getFilteredTasks().length;
      subtitle.textContent = `${filteredCount} of ${state.board.tasks.length} tasks · drag cards or change status`;
      typeSelect.classList.add("hidden");
    } else {
      heading.textContent = "Data Grid";
      const rows = getFilteredGridRows();
      const total = state.board.milestones.length + state.board.tasks.length + state.board.pull_requests.length;
      subtitle.textContent = `${rows.length} of ${total} items`;
      typeSelect.classList.remove("hidden");
      typeSelect.value = state.filters.itemType;
    }

    document.getElementById("search-input").value = state.filters.search;
    document.getElementById("filter-priority").value = state.filters.priority;
    document.getElementById("btn-clear-filters").classList.toggle("hidden", !hasActiveFilters());
  }

  // --- Agile Board View ---

  function getFilteredTasks() {
    const taskToMs = buildTaskToMilestoneMap();
    return state.board.tasks.filter((t) => {
      const parentMs = taskToMs.get(t.id);
      if (state.filters.milestone === "backlog" && parentMs) return false;
      if (state.filters.milestone !== "all" && state.filters.milestone !== "backlog") {
        if (!parentMs || parentMs.id !== state.filters.milestone) return false;
      }
      if (state.filters.status !== "all" && String(t.status).toUpperCase() !== state.filters.status) {
        return false;
      }
      if (state.filters.priority !== "all" && String(t.priority).toUpperCase() !== state.filters.priority) {
        return false;
      }
      return matchesSearch([
        t.title,
        t.slug,
        t.description,
        t.assigned_to,
        t.priority,
        t.type,
        parentMs ? parentMs.title : "",
        parentMs ? parentMs.slug : "",
        ...(t.tags || []),
      ]);
    });
  }

  function renderAgileBoard() {
    const statuses = state.board.valid_statuses.task;
    const filteredTasks = getFilteredTasks();
    const taskToMs = buildTaskToMilestoneMap();

    const byStatus = new Map(statuses.map((s) => [s, []]));
    for (const t of filteredTasks) {
      const st = String(t.status || "BACKLOG").toUpperCase();
      if (!byStatus.has(st)) byStatus.set(st, []);
      byStatus.get(st).push(t);
    }

    const columnsHTML = statuses
      .map((status) => {
        const colTasks = byStatus.get(status) || [];
        const cardsHTML =
          colTasks.length === 0
            ? `<div class="col-empty">Drop task here</div>`
            : colTasks
                .map((t) => {
                  const parentMs = taskToMs.get(t.id);
                  const isSelected = state.selected && state.selected.type === "task" && state.selected.id === t.id;
                  const prio = String(t.priority || "").toUpperCase();
                  const prCount = (t.pull_requests || []).length;
                  const depCount = (t.depends_on || []).length;
                  const statusOpts = statuses
                    .map((s) => `<option value="${escapeHTML(s)}"${s === String(t.status).toUpperCase() ? " selected" : ""}>${escapeHTML(s)}</option>`)
                    .join("");

                  return `
                    <article class="task-card${isSelected ? " selected" : ""}"
                             draggable="true"
                             data-task-id="${escapeHTML(t.id)}"
                             data-open-type="task"
                             data-open-id="${escapeHTML(t.id)}">
                      <div class="card-top">
                        <span class="slug-chip">${escapeHTML(t.slug)}</span>
                        <span class="mono-cell">v${t.version || 1}</span>
                      </div>
                      <div class="card-title">${escapeHTML(t.title)}</div>
                      <div class="card-meta">
                        ${prio ? `<span class="meta-chip prio-${escapeHTML(prio)}">${escapeHTML(prio)}</span>` : ""}
                        ${t.type ? `<span class="meta-chip">${escapeHTML(t.type)}</span>` : ""}
                        ${parentMs ? `<span class="meta-chip meta-chip-ms" title="Milestone">${escapeHTML(parentMs.title)}</span>` : ""}
                        ${prCount > 0 ? `<span class="meta-chip">${prCount} PR${prCount === 1 ? "" : "s"}</span>` : ""}
                        ${depCount > 0 ? `<span class="meta-chip">${depCount} dep${depCount === 1 ? "" : "s"}</span>` : ""}
                        ${(t.tags || []).map((tag) => `<span class="meta-chip">#${escapeHTML(tag)}</span>`).join("")}
                      </div>
                      <div class="card-footer">
                        <span class="card-owner">${t.assigned_to ? `@${escapeHTML(t.assigned_to)}` : "Unassigned"}</span>
                        <select class="card-move-select" data-move-task="${escapeHTML(t.id)}" aria-label="Move task ${escapeHTML(t.slug)} to status">
                          ${statusOpts}
                        </select>
                      </div>
                    </article>
                  `;
                })
                .join("");

        return `
          <div class="kanban-col" data-drop-status="${escapeHTML(status)}">
            <div class="kanban-col-header">
              <div class="kanban-col-title">
                <span class="col-dot col-dot-${escapeHTML(status)}"></span>
                <span>${escapeHTML(status)}</span>
              </div>
              <span class="col-count">${colTasks.length}</span>
            </div>
            <div class="kanban-col-body">${cardsHTML}</div>
          </div>
        `;
      })
      .join("");

    document.getElementById("kanban-columns").innerHTML = columnsHTML;
    bindDragAndDrop();
  }

  function bindDragAndDrop() {
    document.querySelectorAll(".task-card[draggable='true']").forEach((card) => {
      card.addEventListener("dragstart", (e) => {
        state.dragTaskID = card.getAttribute("data-task-id");
        card.classList.add("dragging");
        if (e.dataTransfer) {
          e.dataTransfer.effectAllowed = "move";
          e.dataTransfer.setData("text/plain", state.dragTaskID);
        }
      });
      card.addEventListener("dragend", () => {
        card.classList.remove("dragging");
        state.dragTaskID = null;
        document.querySelectorAll(".kanban-col.drag-over").forEach((c) => c.classList.remove("drag-over"));
      });
    });

    document.querySelectorAll(".kanban-col[data-drop-status]").forEach((col) => {
      col.addEventListener("dragover", (e) => {
        e.preventDefault();
        if (e.dataTransfer) e.dataTransfer.dropEffect = "move";
        col.classList.add("drag-over");
      });
      col.addEventListener("dragleave", (e) => {
        if (!col.contains(e.relatedTarget)) {
          col.classList.remove("drag-over");
        }
      });
      col.addEventListener("drop", async (e) => {
        e.preventDefault();
        col.classList.remove("drag-over");
        const taskID = state.dragTaskID || (e.dataTransfer ? e.dataTransfer.getData("text/plain") : "");
        const targetStatus = col.getAttribute("data-drop-status");
        if (!taskID || !targetStatus) return;
        const task = state.board.tasks.find((t) => t.id === taskID);
        if (!task || String(task.status).toUpperCase() === targetStatus) return;
        await moveTaskToStatus(taskID, targetStatus);
      });
    });
  }

  async function moveTaskToStatus(taskID, newStatus) {
    try {
      const updated = await api(`/api/tasks/${encodeURIComponent(taskID)}/status`, {
        method: "PATCH",
        body: JSON.stringify({ status: newStatus }),
      });
      showToast(`Moved ${updated.slug} → ${updated.status} (v${updated.version})`);
      await loadBoard(true);
    } catch (err) {
      showToast(err.message, true);
      await loadBoard(false);
    }
  }

  // --- Data Grid View ---

  function buildAllGridRows() {
    const { milestones, tasks, pull_requests: prs } = state.board;
    const taskToMs = buildTaskToMilestoneMap();
    const taskMap = new Map(tasks.map((t) => [t.id, t]));
    const rows = [];

    for (const m of milestones) {
      const linked = (m.tasks || []).map((id) => taskMap.get(id)).filter(Boolean);
      const done = linked.filter((t) => String(t.status).toUpperCase() === "COMPLETED").length;
      rows.push({
        type: "milestone",
        typeLabel: "MILESTONE",
        id: m.id,
        slug: m.slug,
        title: m.title,
        subtitle: m.description || "",
        status: m.status,
        priority: "",
        task_type: "",
        links: `${done}/${linked.length} tasks`,
        owner: "",
        version: m.version || 1,
        updated_at: m.updated_at || "",
        milestone_id: m.id,
        searchFields: [m.title, m.slug, m.description, m.status],
      });
    }

    for (const t of tasks) {
      const parentMs = taskToMs.get(t.id);
      const prCount = (t.pull_requests || []).length;
      const linkParts = [];
      if (parentMs) linkParts.push(parentMs.title);
      else linkParts.push("Backlog");
      if (prCount > 0) linkParts.push(`${prCount} PR`);
      rows.push({
        type: "task",
        typeLabel: "TASK",
        id: t.id,
        slug: t.slug,
        title: t.title,
        subtitle: (t.tags || []).length ? (t.tags || []).map((x) => `#${x}`).join(" ") : (t.description || ""),
        status: t.status,
        priority: t.priority || "",
        task_type: t.type || "",
        links: linkParts.join(" · "),
        owner: t.assigned_to || "",
        version: t.version || 1,
        updated_at: t.updated_at || "",
        milestone_id: parentMs ? parentMs.id : "backlog",
        searchFields: [
          t.title,
          t.slug,
          t.description,
          t.status,
          t.priority,
          t.type,
          t.assigned_to,
          parentMs ? parentMs.title : "",
          ...(t.tags || []),
        ],
      });
    }

    for (const pr of prs) {
      const linkedTasks = (pr.tasks || []).map((id) => taskMap.get(id)).filter(Boolean);
      rows.push({
        type: "pr",
        typeLabel: "PR",
        id: pr.id,
        slug: pr.slug,
        title: `${pr.head_branch} → ${pr.base_branch}`,
        subtitle: pr.description || "",
        status: pr.status,
        priority: "",
        task_type: "",
        links: `${linkedTasks.length} task${linkedTasks.length === 1 ? "" : "s"}`,
        owner: pr.source_repo || pr.dest_repo || "",
        version: pr.version || 1,
        updated_at: pr.updated_at || "",
        milestone_id: null,
        searchFields: [
          pr.slug,
          pr.head_branch,
          pr.base_branch,
          pr.source_repo,
          pr.dest_repo,
          pr.description,
          pr.status,
        ],
      });
    }

    return rows;
  }

  function getFilteredGridRows() {
    const all = buildAllGridRows();
    const filtered = all.filter((r) => {
      if (state.filters.itemType !== "all" && r.type !== state.filters.itemType) return false;
      if (state.filters.status !== "all" && String(r.status).toUpperCase() !== state.filters.status) return false;
      if (state.filters.priority !== "all") {
        if (r.type !== "task" || String(r.priority).toUpperCase() !== state.filters.priority) return false;
      }
      if (state.filters.milestone === "backlog") {
        if (r.type !== "task" || r.milestone_id !== "backlog") return false;
      } else if (state.filters.milestone !== "all") {
        if (r.milestone_id !== state.filters.milestone) return false;
      }
      return matchesSearch(r.searchFields);
    });

    const { key, dir } = state.sort;
    const mult = dir === "asc" ? 1 : -1;
    filtered.sort((a, b) => {
      const va = a[key] ?? "";
      const vb = b[key] ?? "";
      if (typeof va === "number" && typeof vb === "number") {
        return (va - vb) * mult;
      }
      return String(va).localeCompare(String(vb), undefined, { numeric: true, sensitivity: "base" }) * mult;
    });

    return filtered;
  }

  function renderDataGrid() {
    const { milestones, tasks, pull_requests: prs } = state.board;
    const pills = [
      { id: "all", label: "All Items", count: milestones.length + tasks.length + prs.length },
      { id: "milestone", label: "Milestones", count: milestones.length },
      { id: "task", label: "Tasks", count: tasks.length },
      { id: "pr", label: "Pull Requests", count: prs.length },
    ];
    document.getElementById("grid-type-pills").innerHTML = pills
      .map(
        (p) => `
      <button class="type-pill-btn${state.filters.itemType === p.id ? " active" : ""}" data-grid-type="${p.id}" role="tab" aria-selected="${state.filters.itemType === p.id}">
        <span>${p.label}</span>
        <span class="type-pill-count">${p.count}</span>
      </button>`
      )
      .join("");

    document.querySelectorAll(".data-grid thead th[data-sort]").forEach((th) => {
      const k = th.getAttribute("data-sort");
      th.classList.toggle("sorted", state.sort.key === k);
      const base = th.textContent.replace(/ [▲▼]$/, "");
      th.textContent = state.sort.key === k ? `${base} ${state.sort.dir === "asc" ? "▲" : "▼"}` : base;
    });

    const rows = getFilteredGridRows();
    const tbody = document.getElementById("grid-tbody");
    if (rows.length === 0) {
      tbody.innerHTML = `<tr class="grid-empty-row"><td colspan="10">No matching project items found. Adjust your filters or create a new item.</td></tr>`;
      return;
    }

    tbody.innerHTML = rows
      .map((r) => {
        const isSelected = state.selected && state.selected.type === r.type && state.selected.id === r.id;
        const prio = String(r.priority || "").toUpperCase();
        return `
          <tr class="${isSelected ? "selected" : ""}" data-open-type="${r.type}" data-open-id="${escapeHTML(r.id)}">
            <td><span class="entity-badge entity-${r.type}">${r.typeLabel}</span></td>
            <td><span class="slug-chip">${escapeHTML(r.slug)}</span></td>
            <td class="grid-title-cell">
              <div class="grid-title-main" title="${escapeHTML(r.title)}">${escapeHTML(r.title)}</div>
              ${r.subtitle ? `<div class="grid-title-sub" title="${escapeHTML(r.subtitle)}">${escapeHTML(r.subtitle)}</div>` : ""}
            </td>
            <td><span class="status-badge status-${escapeHTML(String(r.status).toUpperCase())}">${escapeHTML(r.status)}</span></td>
            <td>${prio ? `<span class="meta-chip prio-${escapeHTML(prio)}">${escapeHTML(prio)}</span>` : `<span class="mono-cell">—</span>`}</td>
            <td class="mono-cell">${r.task_type ? escapeHTML(r.task_type) : "—"}</td>
            <td>${escapeHTML(r.links)}</td>
            <td class="mono-cell">${r.owner ? escapeHTML(r.owner) : "—"}</td>
            <td class="mono-cell">v${r.version}</td>
            <td class="mono-cell" title="${escapeHTML(formatDateFull(r.updated_at))}">${escapeHTML(formatDateShort(r.updated_at))}</td>
          </tr>
        `;
      })
      .join("");
  }

  // --- Unsaved-Change Guard ---

  function guardUnsavedChanges(onProceed) {
    if (!state.editorOpen || !state.editorDirty) {
      onProceed();
      return;
    }
    openModal(
      "Unsaved Changes",
      `<p>You have unsaved changes in the open editor. Discard them and continue?</p>
       <div class="modal-actions">
         <button type="button" class="cmd-btn" id="confirm-keep">Keep Editing</button>
         <button type="button" class="cmd-btn cmd-danger" id="confirm-discard">Discard Changes</button>
       </div>`
    );
    document.getElementById("confirm-keep").addEventListener("click", closeModal);
    document.getElementById("confirm-discard").addEventListener("click", () => {
      closeModal();
      state.editorDirty = false;
      onProceed();
    });
  }

  window.addEventListener("beforeunload", (e) => {
    if (state.editorOpen && state.editorDirty) {
      e.preventDefault();
      e.returnValue = "";
    }
  });

  // --- Item Editor Drawer ---

  async function openEditor(type, id, tab = "edit") {
    guardUnsavedChanges(async () => {
      state.selected = { type, id };
      state.editorOpen = true;
      state.editorTab = tab;
      state.editorError = "";
      state.editorDirty = false;
      renderAll();
      await fetchItemDetail(type, id, tab);
    });
  }

  function closeEditor() {
    guardUnsavedChanges(() => {
      state.editorOpen = false;
      state.editorDirty = false;
      state.editorError = "";
      // Preserve state.selected so the user keeps their selection context on the board/grid!
      renderAll();
    });
  }

  async function fetchItemDetail(type, id, tab = "edit") {
    const ep =
      type === "milestone"
        ? `/api/milestones/${encodeURIComponent(id)}`
        : type === "task"
        ? `/api/tasks/${encodeURIComponent(id)}`
        : `/api/pullrequests/${encodeURIComponent(id)}`;
    try {
      state.detail = await api(ep);
      state.editorTab = tab;
      state.editorError = "";
      state.editorDirty = false;
      renderEditorContent();
    } catch (err) {
      state.editorOpen = false;
      state.detail = null;
      showToast(err.message, true);
      renderAll();
    }
  }

  function renderEditorDrawerVisibility() {
    const drawer = document.getElementById("editor-drawer");
    drawer.classList.toggle("hidden", !state.editorOpen);
  }

  function getActiveEditorFormSnapshot() {
    const form = document.getElementById("active-editor-form");
    if (!form) return null;
    const fd = new FormData(form);
    const entries = [];
    for (const [k, v] of fd.entries()) {
      entries.push([k, String(v)]);
    }
    return JSON.stringify(entries);
  }

  function updateDirtyState() {
    const now = getActiveEditorFormSnapshot();
    const dirty = state.editorBaseline !== null && now !== null && now !== state.editorBaseline;
    if (dirty !== state.editorDirty) {
      state.editorDirty = dirty;
      const pill = document.getElementById("editor-dirty-pill");
      if (pill) pill.classList.toggle("hidden", !dirty);
    }
  }

  function renderEditorContent() {
    renderEditorDrawerVisibility();
    const container = document.getElementById("editor-content");
    if (!state.editorOpen || !state.selected || !state.detail) {
      container.innerHTML = "";
      return;
    }

    const { type } = state.selected;
    if (type === "milestone") {
      renderMilestoneEditor(container, state.detail);
    } else if (type === "task") {
      renderTaskEditor(container, state.detail);
    } else {
      renderPREditor(container, state.detail);
    }
  }

  function renderMilestoneEditor(container, data) {
    const m = data.milestone;
    const vs = state.board.valid_statuses.milestone;
    const taskMap = new Map(state.board.tasks.map((t) => [t.id, t]));
    const linkedTasks = (m.tasks || []).map((id) => taskMap.get(id)).filter(Boolean);

    let bodyHTML = "";
    let footerHTML = "";

    if (state.editorTab === "edit") {
      bodyHTML = `
        <div id="editor-error-slot">${state.editorError ? `<div class="editor-error-banner">${escapeHTML(state.editorError)}</div>` : ""}</div>
        <div class="meta-strip">
          <div class="meta-kv"><label>ID</label><span>${escapeHTML(m.id)}</span></div>
          <div class="meta-kv"><label>Version</label><span>v${m.version}</span></div>
          <div class="meta-kv"><label>Created</label><span>${escapeHTML(formatDateFull(m.created_at))}</span></div>
          <div class="meta-kv"><label>Updated</label><span>${escapeHTML(formatDateFull(m.updated_at))}</span></div>
          <div class="meta-kv"><label>Completed</label><span>${escapeHTML(formatDateFull(m.completed_at))}</span></div>
        </div>
        <form id="active-editor-form" class="form-stack" novalidate>
          <div class="form-row">
            <div class="field" data-field="title">
              <label for="ed-title">Title *</label>
              <input id="ed-title" type="text" name="title" required value="${escapeHTML(m.title)}">
              <span class="field-error hidden"></span>
            </div>
            <div class="field" data-field="slug">
              <label for="ed-slug">Slug *</label>
              <input id="ed-slug" class="mono-input" type="text" name="slug" required value="${escapeHTML(m.slug)}">
              <span class="field-error hidden"></span>
            </div>
          </div>
          <div class="field" data-field="status">
            <label for="ed-status">Status</label>
            <select id="ed-status" name="status">
              ${vs.map((s) => `<option value="${s}"${s === m.status ? " selected" : ""}>${s}</option>`).join("")}
            </select>
          </div>
          <div class="field" data-field="description">
            <label for="ed-desc">Description</label>
            <textarea id="ed-desc" name="description">${escapeHTML(m.description || "")}</textarea>
          </div>
        </form>
        <div class="readonly-links">
          <div class="readonly-links-title">Linked Tasks (${linkedTasks.length}) — preserved on save</div>
          ${
            linkedTasks.length === 0
              ? `<span class="sidecar-note">No tasks linked.</span>`
              : `<div class="readonly-links-list">${linkedTasks
                  .map(
                    (t) => `<button type="button" class="readonly-link-btn" data-open-type="task" data-open-id="${escapeHTML(t.id)}">
                      <span>${escapeHTML(t.title)} <span class="slug-chip">${escapeHTML(t.slug)}</span></span>
                      <span class="status-badge status-${escapeHTML(t.status)}">${escapeHTML(t.status)}</span>
                    </button>`
                  )
                  .join("")}</div>`
          }
        </div>
      `;
      footerHTML = `
        <button type="button" class="cmd-btn cmd-danger cmd-sm" id="btn-editor-delete">Delete</button>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Cancel</button>
          <button type="button" class="cmd-btn cmd-primary" id="btn-editor-save">Save Changes</button>
        </div>
      `;
    } else {
      bodyHTML = renderHistoryCards(data.history || [], (h) => h.title);
      footerHTML = `
        <span></span>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Close</button>
        </div>
      `;
    }

    container.innerHTML = `
      <div class="editor-header">
        <div>
          <div class="editor-header-meta">
            <span class="entity-badge entity-milestone">MILESTONE</span>
            <span class="slug-chip">${escapeHTML(m.slug)}</span>
            <span id="editor-dirty-pill" class="dirty-pill hidden">Unsaved</span>
          </div>
          <h2 class="editor-heading">${escapeHTML(m.title)}</h2>
        </div>
        <button type="button" class="icon-btn" id="btn-editor-x" aria-label="Close editor">✕</button>
      </div>
      <div class="editor-tabs">
        <button class="editor-tab${state.editorTab === "edit" ? " active" : ""}" data-editor-tab="edit">Edit Fields</button>
        <button class="editor-tab${state.editorTab === "history" ? " active" : ""}" data-editor-tab="history">History (${(data.history || []).length})</button>
      </div>
      <div class="editor-body">${bodyHTML}</div>
      <div class="editor-footer">${footerHTML}</div>
    `;

    wireEditorEvents("milestone", m.id);
  }

  function renderTaskEditor(container, data) {
    const t = data.task;
    const vs = state.board.valid_statuses.task;
    const milestones = state.board.milestones;
    const prMap = new Map(state.board.pull_requests.map((p) => [p.id, p]));
    const linkedPRs = (t.pull_requests || []).map((id) => prMap.get(id)).filter(Boolean);

    let bodyHTML = "";
    let footerHTML = "";

    if (state.editorTab === "edit") {
      const priorities = TASK_PRIORITIES.includes(t.priority) ? TASK_PRIORITIES : [t.priority, ...TASK_PRIORITIES].filter(Boolean);
      const types = TASK_TYPES.includes(t.type) ? TASK_TYPES : [t.type, ...TASK_TYPES].filter(Boolean);
      const depSet = new Set(t.depends_on || []);
      const otherTasks = state.board.tasks.filter((x) => x.id !== t.id);

      bodyHTML = `
        <div id="editor-error-slot">${state.editorError ? `<div class="editor-error-banner">${escapeHTML(state.editorError)}</div>` : ""}</div>
        <div class="meta-strip">
          <div class="meta-kv"><label>ID</label><span>${escapeHTML(t.id)}</span></div>
          <div class="meta-kv"><label>Version</label><span>v${t.version}</span></div>
          <div class="meta-kv"><label>Created</label><span>${escapeHTML(formatDateFull(t.created_at))}</span></div>
          <div class="meta-kv"><label>Updated</label><span>${escapeHTML(formatDateFull(t.updated_at))}</span></div>
          <div class="meta-kv"><label>Completed</label><span>${escapeHTML(formatDateFull(t.completed_at))}</span></div>
        </div>
        <form id="active-editor-form" class="form-stack" novalidate>
          <div class="form-row">
            <div class="field" data-field="title">
              <label for="ed-title">Title *</label>
              <input id="ed-title" type="text" name="title" required value="${escapeHTML(t.title)}">
              <span class="field-error hidden"></span>
            </div>
            <div class="field" data-field="slug">
              <label for="ed-slug">Slug *</label>
              <input id="ed-slug" class="mono-input" type="text" name="slug" required value="${escapeHTML(t.slug)}">
              <span class="field-error hidden"></span>
            </div>
          </div>
          <div class="form-row-3">
            <div class="field" data-field="status">
              <label for="ed-status">Status</label>
              <select id="ed-status" name="status">
                ${vs.map((s) => `<option value="${s}"${s === t.status ? " selected" : ""}>${s}</option>`).join("")}
              </select>
            </div>
            <div class="field" data-field="priority">
              <label for="ed-priority">Priority</label>
              <select id="ed-priority" name="priority">
                ${priorities.map((p) => `<option value="${escapeHTML(p)}"${p === t.priority ? " selected" : ""}>${escapeHTML(p)}</option>`).join("")}
              </select>
            </div>
            <div class="field" data-field="type">
              <label for="ed-type">Type</label>
              <select id="ed-type" name="type">
                ${types.map((tp) => `<option value="${escapeHTML(tp)}"${tp === t.type ? " selected" : ""}>${escapeHTML(tp)}</option>`).join("")}
              </select>
            </div>
          </div>
          <div class="form-row">
            <div class="field" data-field="assigned_to">
              <label for="ed-assigned">Assigned To</label>
              <input id="ed-assigned" type="text" name="assigned_to" value="${escapeHTML(t.assigned_to || "")}">
            </div>
            <div class="field" data-field="milestone">
              <label for="ed-milestone">Milestone</label>
              <select id="ed-milestone" name="milestone">
                <option value="">(None / Backlog)</option>
                ${milestones.map((m) => `<option value="${escapeHTML(m.id)}"${m.id === data.milestone_id ? " selected" : ""}>${escapeHTML(m.title)} (${escapeHTML(m.slug)})</option>`).join("")}
              </select>
            </div>
          </div>
          <div class="field" data-field="tags">
            <label for="ed-tags">Tags (comma-separated)</label>
            <input id="ed-tags" class="mono-input" type="text" name="tags" value="${escapeHTML((t.tags || []).join(", "))}">
          </div>
          <div class="field" data-field="depends_on">
            <label>Depends On</label>
            <div class="checklist">
              ${
                otherTasks.length === 0
                  ? `<span class="sidecar-note">No other tasks exist.</span>`
                  : otherTasks
                      .map(
                        (ot) => `<label>
                          <input type="checkbox" name="depends_on" value="${escapeHTML(ot.slug)}"${depSet.has(ot.slug) ? " checked" : ""}>
                          <span>${escapeHTML(ot.title)} <span class="slug-chip">${escapeHTML(ot.slug)}</span></span>
                        </label>`
                      )
                      .join("")
              }
            </div>
          </div>
          <div class="field" data-field="description">
            <label for="ed-desc">Description</label>
            <textarea id="ed-desc" name="description">${escapeHTML(t.description || "")}</textarea>
          </div>
        </form>
        <div class="readonly-links">
          <div class="readonly-links-title">Linked Pull Requests (${linkedPRs.length}) — preserved on save</div>
          ${
            linkedPRs.length === 0
              ? `<span class="sidecar-note">No pull requests linked.</span>`
              : `<div class="readonly-links-list">${linkedPRs
                  .map(
                    (pr) => `<button type="button" class="readonly-link-btn" data-open-type="pr" data-open-id="${escapeHTML(pr.id)}">
                      <span>${escapeHTML(pr.head_branch)} → ${escapeHTML(pr.base_branch)} <span class="slug-chip">${escapeHTML(pr.slug)}</span></span>
                      <span class="status-badge status-${escapeHTML(pr.status)}">${escapeHTML(pr.status)}</span>
                    </button>`
                  )
                  .join("")}</div>`
          }
        </div>
      `;
      footerHTML = `
        <button type="button" class="cmd-btn cmd-danger cmd-sm" id="btn-editor-delete">Delete</button>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Cancel</button>
          <button type="button" class="cmd-btn cmd-primary" id="btn-editor-save">Save Changes</button>
        </div>
      `;
    } else if (state.editorTab === "plan") {
      bodyHTML = `
        <div id="editor-error-slot">${state.editorError ? `<div class="editor-error-banner">${escapeHTML(state.editorError)}</div>` : ""}</div>
        <p class="sidecar-note">Sidecar: ${escapeHTML(data.plan_path || "")}</p>
        ${
          !data.plan_exists
            ? `<p>No plan Markdown sidecar exists yet for this task.</p>
               <div><button type="button" class="cmd-btn cmd-primary" id="btn-init-plan">Initialize Plan from Template</button></div>`
            : `<form id="active-editor-form" class="form-stack">
                 <div class="field">
                   <label for="ed-plan-md">Plan Markdown</label>
                   <textarea id="ed-plan-md" name="content" class="md-editor">${escapeHTML(data.plan_content || "")}</textarea>
                 </div>
               </form>`
        }
      `;
      footerHTML = `
        <span></span>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">${data.plan_exists ? "Cancel" : "Close"}</button>
          ${data.plan_exists ? `<button type="button" class="cmd-btn cmd-primary" id="btn-editor-save">Save Plan</button>` : ""}
        </div>
      `;
    } else {
      bodyHTML = renderHistoryCards(data.history || [], (h) => h.title);
      footerHTML = `
        <span></span>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Close</button>
        </div>
      `;
    }

    container.innerHTML = `
      <div class="editor-header">
        <div>
          <div class="editor-header-meta">
            <span class="entity-badge entity-task">TASK</span>
            <span class="slug-chip">${escapeHTML(t.slug)}</span>
            <span id="editor-dirty-pill" class="dirty-pill hidden">Unsaved</span>
          </div>
          <h2 class="editor-heading">${escapeHTML(t.title)}</h2>
        </div>
        <button type="button" class="icon-btn" id="btn-editor-x" aria-label="Close editor">✕</button>
      </div>
      <div class="editor-tabs">
        <button class="editor-tab${state.editorTab === "edit" ? " active" : ""}" data-editor-tab="edit">Edit Fields</button>
        <button class="editor-tab${state.editorTab === "plan" ? " active" : ""}" data-editor-tab="plan">Plan (.md)${data.plan_exists ? " ●" : ""}</button>
        <button class="editor-tab${state.editorTab === "history" ? " active" : ""}" data-editor-tab="history">History (${(data.history || []).length})</button>
      </div>
      <div class="editor-body">${bodyHTML}</div>
      <div class="editor-footer">${footerHTML}</div>
    `;

    wireEditorEvents("task", t.id);
  }

  function renderPREditor(container, data) {
    const pr = data.pull_request;
    const vs = state.board.valid_statuses.pull_request;
    const selectedTaskIDs = new Set(pr.tasks || []);

    let bodyHTML = "";
    let footerHTML = "";

    if (state.editorTab === "edit") {
      bodyHTML = `
        <div id="editor-error-slot">${state.editorError ? `<div class="editor-error-banner">${escapeHTML(state.editorError)}</div>` : ""}</div>
        <div class="meta-strip">
          <div class="meta-kv"><label>ID</label><span>${escapeHTML(pr.id)}</span></div>
          <div class="meta-kv"><label>Version</label><span>v${pr.version}</span></div>
          <div class="meta-kv"><label>Created</label><span>${escapeHTML(formatDateFull(pr.created_at))}</span></div>
          <div class="meta-kv"><label>Updated</label><span>${escapeHTML(formatDateFull(pr.updated_at))}</span></div>
          <div class="meta-kv"><label>Completed</label><span>${escapeHTML(formatDateFull(pr.completed_at))}</span></div>
        </div>
        <form id="active-editor-form" class="form-stack" novalidate>
          <div class="form-row">
            <div class="field" data-field="slug">
              <label for="ed-slug">Slug *</label>
              <input id="ed-slug" class="mono-input" type="text" name="slug" required value="${escapeHTML(pr.slug)}">
              <span class="field-error hidden"></span>
            </div>
            <div class="field" data-field="status">
              <label for="ed-status">Status</label>
              <select id="ed-status" name="status">
                ${vs.map((s) => `<option value="${s}"${s === pr.status ? " selected" : ""}>${s}</option>`).join("")}
              </select>
            </div>
          </div>
          <div class="form-row">
            <div class="field" data-field="head_branch">
              <label for="ed-head">Head Branch *</label>
              <input id="ed-head" class="mono-input" type="text" name="head_branch" required value="${escapeHTML(pr.head_branch || "")}">
              <span class="field-error hidden"></span>
            </div>
            <div class="field" data-field="base_branch">
              <label for="ed-base">Base Branch *</label>
              <input id="ed-base" class="mono-input" type="text" name="base_branch" required value="${escapeHTML(pr.base_branch || "")}">
              <span class="field-error hidden"></span>
            </div>
          </div>
          <div class="form-row">
            <div class="field" data-field="source_repo">
              <label for="ed-srepo">Source Repo</label>
              <input id="ed-srepo" class="mono-input" type="text" name="source_repo" value="${escapeHTML(pr.source_repo || "")}">
            </div>
            <div class="field" data-field="dest_repo">
              <label for="ed-drepo">Dest Repo</label>
              <input id="ed-drepo" class="mono-input" type="text" name="dest_repo" value="${escapeHTML(pr.dest_repo || "")}">
            </div>
          </div>
          <div class="field" data-field="description">
            <label for="ed-desc">Description</label>
            <textarea id="ed-desc" name="description">${escapeHTML(pr.description || "")}</textarea>
          </div>
          <div class="field" data-field="tasks">
            <label>Associated Tasks</label>
            <div class="checklist">
              ${
                state.board.tasks.length === 0
                  ? `<span class="sidecar-note">No tasks exist.</span>`
                  : state.board.tasks
                      .map(
                        (t) => `<label>
                          <input type="checkbox" name="tasks" value="${escapeHTML(t.id)}"${selectedTaskIDs.has(t.id) ? " checked" : ""}>
                          <span>${escapeHTML(t.title)} <span class="slug-chip">${escapeHTML(t.slug)}</span></span>
                        </label>`
                      )
                      .join("")
              }
            </div>
          </div>
        </form>
      `;
      footerHTML = `
        <button type="button" class="cmd-btn cmd-danger cmd-sm" id="btn-editor-delete">Delete</button>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Cancel</button>
          <button type="button" class="cmd-btn cmd-primary" id="btn-editor-save">Save Changes</button>
        </div>
      `;
    } else if (state.editorTab === "markdown") {
      bodyHTML = `
        <div id="editor-error-slot">${state.editorError ? `<div class="editor-error-banner">${escapeHTML(state.editorError)}</div>` : ""}</div>
        <p class="sidecar-note">Sidecar: ${escapeHTML(data.markdown_path || "")}</p>
        <p class="sidecar-note">Saving runs ParsePullRequestMarkdown to sync headers, tasks, and Description back to JSON history.</p>
        <form id="active-editor-form" class="form-stack">
          <div class="field">
            <label for="ed-pr-md">Pull Request Markdown</label>
            <textarea id="ed-pr-md" name="content" class="md-editor">${escapeHTML(data.markdown_content || "")}</textarea>
          </div>
        </form>
      `;
      footerHTML = `
        <span></span>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Cancel</button>
          <button type="button" class="cmd-btn cmd-primary" id="btn-editor-save">Save &amp; Sync Markdown</button>
        </div>
      `;
    } else {
      bodyHTML = renderHistoryCards(data.history || [], (h) => `${h.head_branch} → ${h.base_branch}`);
      footerHTML = `
        <span></span>
        <div class="editor-footer-right">
          <button type="button" class="cmd-btn" id="btn-editor-cancel">Close</button>
        </div>
      `;
    }

    container.innerHTML = `
      <div class="editor-header">
        <div>
          <div class="editor-header-meta">
            <span class="entity-badge entity-pr">PULL REQUEST</span>
            <span class="slug-chip">${escapeHTML(pr.slug)}</span>
            <span id="editor-dirty-pill" class="dirty-pill hidden">Unsaved</span>
          </div>
          <h2 class="editor-heading">${escapeHTML(pr.head_branch)} → ${escapeHTML(pr.base_branch)}</h2>
        </div>
        <button type="button" class="icon-btn" id="btn-editor-x" aria-label="Close editor">✕</button>
      </div>
      <div class="editor-tabs">
        <button class="editor-tab${state.editorTab === "edit" ? " active" : ""}" data-editor-tab="edit">Edit Fields</button>
        <button class="editor-tab${state.editorTab === "markdown" ? " active" : ""}" data-editor-tab="markdown">Markdown (.md)</button>
        <button class="editor-tab${state.editorTab === "history" ? " active" : ""}" data-editor-tab="history">History (${(data.history || []).length})</button>
      </div>
      <div class="editor-body">${bodyHTML}</div>
      <div class="editor-footer">${footerHTML}</div>
    `;

    wireEditorEvents("pr", pr.id);
  }

  function renderHistoryCards(history, labelFn) {
    const rev = [...history].reverse();
    if (rev.length === 0) return `<p class="sidecar-note">No version history entries.</p>`;
    return `<div class="history-list">${rev
      .map(
        (h) => `
      <div class="history-card">
        <div class="history-top">
          <span class="history-ver">v${h.version || 1}</span>
          <span class="status-badge status-${escapeHTML(String(h.status || "").toUpperCase())}">${escapeHTML(h.status)}</span>
          <span class="history-time">${escapeHTML(formatDateFull(h.updated_at))}</span>
        </div>
        <div>${escapeHTML(labelFn(h))}</div>
      </div>`
      )
      .join("")}</div>`;
  }

  function setEditorError(msg) {
    state.editorError = msg;
    const slot = document.getElementById("editor-error-slot");
    if (slot) {
      slot.innerHTML = msg ? `<div class="editor-error-banner">${escapeHTML(msg)}</div>` : "";
    }
  }

  function clearFieldErrors(form) {
    form.querySelectorAll(".field.invalid").forEach((el) => el.classList.remove("invalid"));
    form.querySelectorAll(".field-error").forEach((el) => {
      el.textContent = "";
      el.classList.add("hidden");
    });
  }

  function setFieldError(form, fieldName, msg) {
    const wrap = form.querySelector(`.field[data-field="${fieldName}"]`);
    if (!wrap) return;
    wrap.classList.add("invalid");
    const errEl = wrap.querySelector(".field-error");
    if (errEl) {
      errEl.textContent = msg;
      errEl.classList.remove("hidden");
    }
  }

  function wireEditorEvents(type, id) {
    const form = document.getElementById("active-editor-form");
    state.editorBaseline = getActiveEditorFormSnapshot();
    state.editorDirty = false;

    if (form) {
      form.addEventListener("input", updateDirtyState);
      form.addEventListener("change", updateDirtyState);
      form.addEventListener("submit", (e) => {
        e.preventDefault();
        saveEditor(type, id);
      });
    }

    const cancelBtn = document.getElementById("btn-editor-cancel");
    if (cancelBtn) cancelBtn.addEventListener("click", closeEditor);

    const xBtn = document.getElementById("btn-editor-x");
    if (xBtn) xBtn.addEventListener("click", closeEditor);

    const saveBtn = document.getElementById("btn-editor-save");
    if (saveBtn) saveBtn.addEventListener("click", () => saveEditor(type, id));

    const initPlanBtn = document.getElementById("btn-init-plan");
    if (initPlanBtn) {
      initPlanBtn.addEventListener("click", async () => {
        try {
          await api(`/api/tasks/${encodeURIComponent(id)}/plan/init`, { method: "POST" });
          showToast("Task plan sidecar initialized");
          await fetchItemDetail("task", id, "plan");
        } catch (err) {
          setEditorError(err.message);
        }
      });
    }

    const delBtn = document.getElementById("btn-editor-delete");
    if (delBtn) {
      delBtn.addEventListener("click", () => {
        openModal(
          `Delete ${type}?`,
          `<p>This will permanently delete this ${escapeHTML(type)} and any associated Markdown sidecar.</p>
           <div class="modal-actions">
             <button type="button" class="cmd-btn" id="del-cancel">Cancel</button>
             <button type="button" class="cmd-btn cmd-danger" id="del-confirm">Delete</button>
           </div>`
        );
        document.getElementById("del-cancel").addEventListener("click", closeModal);
        document.getElementById("del-confirm").addEventListener("click", async () => {
          closeModal();
          const ep =
            type === "milestone"
              ? `/api/milestones/${encodeURIComponent(id)}`
              : type === "task"
              ? `/api/tasks/${encodeURIComponent(id)}`
              : `/api/pullrequests/${encodeURIComponent(id)}`;
          try {
            await api(ep, { method: "DELETE" });
            state.editorDirty = false;
            state.editorOpen = false;
            state.selected = null;
            state.detail = null;
            showToast(`Deleted ${type}`);
            await loadBoard(false);
          } catch (err) {
            setEditorError(err.message);
            showToast(err.message, true);
          }
        });
      });
    }
  }

  async function saveEditor(type, id) {
    if (state.saving) return;
    const form = document.getElementById("active-editor-form");
    if (!form) return;
    clearFieldErrors(form);
    setEditorError("");

    const fd = new FormData(form);
    const saveBtn = document.getElementById("btn-editor-save");

    try {
      if (state.editorTab === "plan" && type === "task") {
        state.saving = true;
        if (saveBtn) saveBtn.disabled = true;
        await api(`/api/tasks/${encodeURIComponent(id)}/plan`, {
          method: "PUT",
          body: JSON.stringify({ content: String(fd.get("content") ?? "") }),
        });
        state.editorDirty = false;
        showToast("Task plan Markdown saved");
        await fetchItemDetail("task", id, "plan");
        return;
      }

      if (state.editorTab === "markdown" && type === "pr") {
        state.saving = true;
        if (saveBtn) saveBtn.disabled = true;
        await api(`/api/pullrequests/${encodeURIComponent(id)}/markdown`, {
          method: "PUT",
          body: JSON.stringify({ content: String(fd.get("content") ?? "") }),
        });
        state.editorDirty = false;
        showToast("Pull request Markdown saved & synced");
        await loadBoard(true);
        await fetchItemDetail("pr", id, "markdown");
        return;
      }

      // Field validation before save
      let hasErr = false;
      if (type === "milestone" || type === "task") {
        if (!String(fd.get("title") || "").trim()) {
          setFieldError(form, "title", "Title is required.");
          hasErr = true;
        }
      }
      if (!String(fd.get("slug") || "").trim()) {
        setFieldError(form, "slug", "Slug cannot be empty.");
        hasErr = true;
      }
      if (type === "pr") {
        if (!String(fd.get("head_branch") || "").trim()) {
          setFieldError(form, "head_branch", "Head branch is required.");
          hasErr = true;
        }
        if (!String(fd.get("base_branch") || "").trim()) {
          setFieldError(form, "base_branch", "Base branch is required.");
          hasErr = true;
        }
      }
      if (hasErr) {
        setEditorError("Please fix the highlighted validation errors before saving.");
        return;
      }

      state.saving = true;
      if (saveBtn) saveBtn.disabled = true;

      if (type === "milestone") {
        // Omit tasks field so linked tasks are preserved intact by the store.
        await api(`/api/milestones/${encodeURIComponent(id)}`, {
          method: "PUT",
          body: JSON.stringify({
            title: String(fd.get("title") || "").trim(),
            slug: String(fd.get("slug") || "").trim(),
            status: String(fd.get("status") || ""),
            description: String(fd.get("description") ?? ""),
          }),
        });
      } else if (type === "task") {
        const tags = String(fd.get("tags") || "")
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean);
        // Omit pull_requests so linked PRs are preserved intact by the store.
        await api(`/api/tasks/${encodeURIComponent(id)}`, {
          method: "PUT",
          body: JSON.stringify({
            title: String(fd.get("title") || "").trim(),
            slug: String(fd.get("slug") || "").trim(),
            status: String(fd.get("status") || ""),
            priority: String(fd.get("priority") || ""),
            type: String(fd.get("type") || ""),
            assigned_to: String(fd.get("assigned_to") || "").trim(),
            milestone: String(fd.get("milestone") || ""),
            tags,
            depends_on: fd.getAll("depends_on"),
            description: String(fd.get("description") ?? ""),
          }),
        });
      } else if (type === "pr") {
        await api(`/api/pullrequests/${encodeURIComponent(id)}`, {
          method: "PUT",
          body: JSON.stringify({
            slug: String(fd.get("slug") || "").trim(),
            status: String(fd.get("status") || ""),
            head_branch: String(fd.get("head_branch") || "").trim(),
            base_branch: String(fd.get("base_branch") || "").trim(),
            source_repo: String(fd.get("source_repo") || "").trim(),
            dest_repo: String(fd.get("dest_repo") || "").trim(),
            description: String(fd.get("description") ?? ""),
            tasks: fd.getAll("tasks"),
          }),
        });
      }

      state.editorDirty = false;
      showToast(`Saved ${type} changes`);
      await loadBoard(true);
      await fetchItemDetail(type, id, "edit");
    } catch (err) {
      setEditorError(`Save failed: ${err.message}`);
      showToast(err.message, true);
    } finally {
      state.saving = false;
      if (saveBtn) saveBtn.disabled = false;
    }
  }

  // --- Create Modals ---

  function openModal(title, html) {
    document.getElementById("modal-title").textContent = title;
    document.getElementById("modal-body").innerHTML = html;
    document.getElementById("modal-backdrop").classList.remove("hidden");
  }

  function closeModal() {
    document.getElementById("modal-backdrop").classList.add("hidden");
    document.getElementById("modal-body").innerHTML = "";
  }

  function openCreateMilestoneModal() {
    const vs = state.board.valid_statuses.milestone;
    openModal(
      "Create Milestone",
      `<div id="modal-error"></div>
      <form id="form-create-milestone" class="form-stack" novalidate>
        <div class="form-row">
          <div class="field"><label>Title *</label><input type="text" name="title" required placeholder="Release v0.5.0"></div>
          <div class="field"><label>Slug (optional)</label><input class="mono-input" type="text" name="slug" placeholder="auto-generated"></div>
        </div>
        <div class="field">
          <label>Status</label>
          <select name="status">${vs.map((s) => `<option value="${s}">${s}</option>`).join("")}</select>
        </div>
        <div class="field"><label>Description</label><textarea name="description" placeholder="Milestone goals..."></textarea></div>
        <div class="modal-actions">
          <button type="button" class="cmd-btn" id="modal-cancel">Cancel</button>
          <button type="submit" class="cmd-btn cmd-primary">Create Milestone</button>
        </div>
      </form>`
    );
    document.getElementById("modal-cancel").addEventListener("click", closeModal);
    document.getElementById("form-create-milestone").addEventListener("submit", async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      const title = String(fd.get("title") || "").trim();
      if (!title) {
        document.getElementById("modal-error").innerHTML = `<div class="editor-error-banner">Title is required.</div>`;
        return;
      }
      try {
        const created = await api("/api/milestones", {
          method: "POST",
          body: JSON.stringify({
            title,
            slug: String(fd.get("slug") || "").trim(),
            status: fd.get("status"),
            description: fd.get("description"),
          }),
        });
        closeModal();
        showToast(`Created milestone ${created.slug}`);
        await loadBoard(false);
        await openEditor("milestone", created.id, "edit");
      } catch (err) {
        document.getElementById("modal-error").innerHTML = `<div class="editor-error-banner">${escapeHTML(err.message)}</div>`;
      }
    });
  }

  function openCreateTaskModal() {
    const vs = state.board.valid_statuses.task;
    const milestones = state.board.milestones;
    const tasks = state.board.tasks;
    const defaultMs =
      state.filters.milestone !== "all" && state.filters.milestone !== "backlog"
        ? state.filters.milestone
        : "";

    openModal(
      "Create Task",
      `<div id="modal-error"></div>
      <form id="form-create-task" class="form-stack" novalidate>
        <div class="form-row">
          <div class="field"><label>Title *</label><input type="text" name="title" required placeholder="Implement agile board"></div>
          <div class="field"><label>Slug (optional)</label><input class="mono-input" type="text" name="slug" placeholder="auto-generated"></div>
        </div>
        <div class="form-row-3">
          <div class="field"><label>Status</label><select name="status">${vs.map((s) => `<option value="${s}">${s}</option>`).join("")}</select></div>
          <div class="field"><label>Priority</label><select name="priority">${TASK_PRIORITIES.map((p) => `<option value="${p}"${p === "NORMAL" ? " selected" : ""}>${p}</option>`).join("")}</select></div>
          <div class="field"><label>Type</label><select name="type">${TASK_TYPES.map((t) => `<option value="${t}">${t}</option>`).join("")}</select></div>
        </div>
        <div class="form-row">
          <div class="field"><label>Assigned To</label><input type="text" name="assigned_to" placeholder="Name or handle"></div>
          <div class="field">
            <label>Milestone</label>
            <select name="milestone">
              <option value="">(None / Backlog)</option>
              ${milestones.map((m) => `<option value="${escapeHTML(m.id)}"${m.id === defaultMs ? " selected" : ""}>${escapeHTML(m.title)} (${escapeHTML(m.slug)})</option>`).join("")}
            </select>
          </div>
        </div>
        <div class="field"><label>Tags (comma-separated)</label><input class="mono-input" type="text" name="tags" placeholder="core, web"></div>
        <div class="field">
          <label>Depends On</label>
          <div class="checklist">
            ${
              tasks.length === 0
                ? `<span class="sidecar-note">No existing tasks</span>`
                : tasks
                    .map(
                      (t) => `<label><input type="checkbox" name="depends_on" value="${escapeHTML(t.slug)}"><span>${escapeHTML(t.title)} <span class="slug-chip">${escapeHTML(t.slug)}</span></span></label>`
                    )
                    .join("")
            }
          </div>
        </div>
        <div class="field"><label>Description</label><textarea name="description" placeholder="Task details..."></textarea></div>
        <div class="modal-actions">
          <button type="button" class="cmd-btn" id="modal-cancel">Cancel</button>
          <button type="submit" class="cmd-btn cmd-primary">Create Task</button>
        </div>
      </form>`
    );
    document.getElementById("modal-cancel").addEventListener("click", closeModal);
    document.getElementById("form-create-task").addEventListener("submit", async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      const title = String(fd.get("title") || "").trim();
      if (!title) {
        document.getElementById("modal-error").innerHTML = `<div class="editor-error-banner">Title is required.</div>`;
        return;
      }
      const tags = String(fd.get("tags") || "")
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      try {
        const created = await api("/api/tasks", {
          method: "POST",
          body: JSON.stringify({
            title,
            slug: String(fd.get("slug") || "").trim(),
            status: fd.get("status"),
            priority: fd.get("priority"),
            type: fd.get("type"),
            assigned_to: String(fd.get("assigned_to") || "").trim(),
            milestone: fd.get("milestone"),
            tags,
            depends_on: fd.getAll("depends_on"),
            description: fd.get("description"),
          }),
        });
        closeModal();
        showToast(`Created task ${created.slug}`);
        await loadBoard(false);
        await openEditor("task", created.id, "edit");
      } catch (err) {
        document.getElementById("modal-error").innerHTML = `<div class="editor-error-banner">${escapeHTML(err.message)}</div>`;
      }
    });
  }

  function openCreatePRModal() {
    const vs = state.board.valid_statuses.pull_request;
    const tasks = state.board.tasks;
    openModal(
      "Create Pull Request",
      `<div id="modal-error"></div>
      <form id="form-create-pr" class="form-stack" novalidate>
        <div class="form-row">
          <div class="field"><label>Head Branch *</label><input class="mono-input" type="text" name="head_branch" required placeholder="feat/web-ui"></div>
          <div class="field"><label>Base Branch *</label><input class="mono-input" type="text" name="base_branch" value="main" required></div>
        </div>
        <div class="form-row">
          <div class="field"><label>Slug (optional)</label><input class="mono-input" type="text" name="slug" placeholder="auto-generated"></div>
          <div class="field"><label>Status</label><select name="status">${vs.map((s) => `<option value="${s}"${s === "OPEN" ? " selected" : ""}>${s}</option>`).join("")}</select></div>
        </div>
        <div class="form-row">
          <div class="field"><label>Source Repo</label><input class="mono-input" type="text" name="source_repo" placeholder="github.com/org/repo"></div>
          <div class="field"><label>Dest Repo</label><input class="mono-input" type="text" name="dest_repo" placeholder="github.com/org/repo"></div>
        </div>
        <div class="field"><label>Description</label><textarea name="description" placeholder="Summary of changes..."></textarea></div>
        <div class="field">
          <label>Associated Tasks</label>
          <div class="checklist">
            ${
              tasks.length === 0
                ? `<span class="sidecar-note">No tasks available</span>`
                : tasks
                    .map(
                      (t) => `<label><input type="checkbox" name="tasks" value="${escapeHTML(t.id)}"><span>${escapeHTML(t.title)} <span class="slug-chip">${escapeHTML(t.slug)}</span></span></label>`
                    )
                    .join("")
            }
          </div>
        </div>
        <div class="modal-actions">
          <button type="button" class="cmd-btn" id="modal-cancel">Cancel</button>
          <button type="submit" class="cmd-btn cmd-primary">Create Pull Request</button>
        </div>
      </form>`
    );
    document.getElementById("modal-cancel").addEventListener("click", closeModal);
    document.getElementById("form-create-pr").addEventListener("submit", async (e) => {
      e.preventDefault();
      const fd = new FormData(e.target);
      const head = String(fd.get("head_branch") || "").trim();
      const base = String(fd.get("base_branch") || "").trim();
      if (!head || !base) {
        document.getElementById("modal-error").innerHTML = `<div class="editor-error-banner">Head branch and Base branch are required.</div>`;
        return;
      }
      try {
        const created = await api("/api/pullrequests", {
          method: "POST",
          body: JSON.stringify({
            slug: String(fd.get("slug") || "").trim(),
            status: fd.get("status"),
            head_branch: head,
            base_branch: base,
            source_repo: String(fd.get("source_repo") || "").trim(),
            dest_repo: String(fd.get("dest_repo") || "").trim(),
            description: fd.get("description"),
            tasks: fd.getAll("tasks"),
          }),
        });
        closeModal();
        showToast(`Created pull request ${created.slug}`);
        await loadBoard(false);
        await openEditor("pr", created.id, "edit");
      } catch (err) {
        document.getElementById("modal-error").innerHTML = `<div class="editor-error-banner">${escapeHTML(err.message)}</div>`;
      }
    });
  }

  // --- View Switching & Event Wiring ---

  function switchView(nextView) {
    if (nextView !== "board" && nextView !== "grid") return;
    state.view = nextView;
    window.history.replaceState(null, "", `#${nextView}`);
    syncStatusFilterOptions();
    renderAll();
  }

  document.addEventListener("click", (e) => {
    if (e.target.closest("select.card-move-select")) return;

    const viewBtn = e.target.closest("[data-view]");
    if (viewBtn) {
      switchView(viewBtn.getAttribute("data-view"));
      return;
    }

    const msFilterBtn = e.target.closest("[data-ms-filter]");
    if (msFilterBtn) {
      state.filters.milestone = msFilterBtn.getAttribute("data-ms-filter");
      renderAll();
      return;
    }

    const gridTypeBtn = e.target.closest("[data-grid-type]");
    if (gridTypeBtn) {
      state.filters.itemType = gridTypeBtn.getAttribute("data-grid-type");
      syncStatusFilterOptions();
      renderAll();
      return;
    }

    const sortTh = e.target.closest(".data-grid thead th[data-sort]");
    if (sortTh) {
      const k = sortTh.getAttribute("data-sort");
      if (state.sort.key === k) {
        state.sort.dir = state.sort.dir === "asc" ? "desc" : "asc";
      } else {
        state.sort.key = k;
        state.sort.dir = k === "updated_at" ? "desc" : "asc";
      }
      renderDataGrid();
      return;
    }

    const editorTabBtn = e.target.closest("[data-editor-tab]");
    if (editorTabBtn) {
      const nextTab = editorTabBtn.getAttribute("data-editor-tab");
      if (nextTab !== state.editorTab && state.selected) {
        guardUnsavedChanges(() => {
          state.editorTab = nextTab;
          state.editorError = "";
          renderEditorContent();
        });
      }
      return;
    }

    const openEl = e.target.closest("[data-open-type]");
    if (openEl) {
      const type = openEl.getAttribute("data-open-type");
      const id = openEl.getAttribute("data-open-id");
      if (type && id) {
        openEditor(type, id, "edit");
      }
    }
  });

  document.addEventListener("change", async (e) => {
    const moveSel = e.target.closest("select[data-move-task]");
    if (moveSel) {
      e.stopPropagation();
      const taskID = moveSel.getAttribute("data-move-task");
      await moveTaskToStatus(taskID, moveSel.value);
    }
  });

  document.getElementById("search-input").addEventListener("input", (e) => {
    state.filters.search = e.target.value;
    renderAll();
  });

  document.getElementById("filter-type").addEventListener("change", (e) => {
    state.filters.itemType = e.target.value;
    syncStatusFilterOptions();
    renderAll();
  });

  document.getElementById("filter-status").addEventListener("change", (e) => {
    state.filters.status = e.target.value;
    renderAll();
  });

  document.getElementById("filter-priority").addEventListener("change", (e) => {
    state.filters.priority = e.target.value;
    renderAll();
  });

  document.getElementById("btn-clear-filters").addEventListener("click", () => {
    state.filters = {
      search: "",
      milestone: "all",
      itemType: "all",
      status: "all",
      priority: "all",
    };
    syncStatusFilterOptions();
    renderAll();
  });

  document.getElementById("btn-new-task").addEventListener("click", () => guardUnsavedChanges(openCreateTaskModal));
  document.getElementById("btn-new-milestone").addEventListener("click", () => guardUnsavedChanges(openCreateMilestoneModal));
  document.getElementById("btn-new-pr").addEventListener("click", () => guardUnsavedChanges(openCreatePRModal));
  document.getElementById("btn-refresh").addEventListener("click", () => loadBoard(true));

  document.getElementById("modal-close").addEventListener("click", closeModal);
  document.getElementById("modal-backdrop").addEventListener("click", (e) => {
    if (e.target.id === "modal-backdrop") closeModal();
  });

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      if (!document.getElementById("modal-backdrop").classList.contains("hidden")) {
        closeModal();
      } else if (state.editorOpen) {
        closeEditor();
      }
    }
  });

  window.addEventListener("hashchange", () => {
    if (window.location.hash === "#grid" && state.view !== "grid") {
      switchView("grid");
    } else if (window.location.hash === "#board" && state.view !== "board") {
      switchView("board");
    }
  });

  loadBoard(false);
})();
