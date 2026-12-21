<script lang="ts">
  // Full-screen fridge admin: the 2 x 10 grid of positions as seen from the
  // cart (back row on top, front row nearest the cart at the bottom), the
  // staging area, and actions for the selected position.
  import { onMount } from "svelte";

  interface Slot {
    name: string;
    tile: number;
    hole: number;
    row: number;
    col: number;
    beverage: string;
    disabled: boolean;
  }
  interface Bev {
    id: string;
    name: string;
    kind: string;
    bottle_height_mm: number;
    no_stopper: boolean;
    edited: boolean;
  }
  interface AdminStatus {
    rows: number;
    cols: number;
    slots: Slot[];
    beverages: Bev[];
    staged: string;
    fault: string;
    action: string;
    stopper: boolean;
    stopper_off: boolean;
    admin_move?: { from: string; to: string };
    transit?: { beverage: string; from: string; to: string };
  }

  let {
    command,
    onClose,
  }: {
    command: (cmd: Record<string, unknown>) => Promise<any>;
    onClose: () => void;
  } = $props();

  let st = $state<AdminStatus | null>(null);
  let selected = $state(""); // a hole name, or "stage"
  let busy = $state(false);
  let error = $state("");
  let notice = $state("");
  let confirmRemove = $state(false);

  // Edit / new-wine form.
  let editing = $state<"" | "edit" | "new">("");
  let form = $state({ id: "", name: "", kind: "", height: 300, noStopper: false });
  // "Placed by hand" picker.
  let pick = $state("");
  // Where the picked wine is already recorded (other than the target), and
  // whether to mark that place empty: a bottle moved by hand left it.
  let clearOld = $state(true);
  const recordedAt = (id: string, except: string) => {
    if (!st || !id) return [] as string[];
    const at = st.slots.filter((x) => x.beverage === id && x.name !== except).map((x) => x.name);
    if (st.staged === id && except !== "stage") at.push("stage");
    return at;
  };
  const placeName = (loc: string) => (loc === "stage" ? "the staging area" : loc);

  // Records pick at loc; with clearOld, also empties the one other place it
  // was recorded.
  async function placeByHand(loc: string) {
    const id = pick;
    const old = recordedAt(id, loc);
    busy = true;
    error = "";
    notice = "";
    try {
      await command({ "fridge-set": { location: loc, beverage: id } });
      if (clearOld && old.length === 1) {
        await command({ "fridge-set": { location: old[0], beverage: "" } });
      }
      notice = `${label(id)} recorded on ${placeName(loc)}` + (clearOld && old.length === 1 ? `; ${placeName(old[0])} marked empty.` : ".");
      pick = "";
      await refresh();
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }

  async function refresh() {
    try {
      st = (await command({ "fridge-admin-status": true })) as AdminStatus;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    }
  }

  onMount(() => {
    refresh();
    const h = setInterval(refresh, 1000);
    return () => clearInterval(h);
  });

  async function run(cmd: Record<string, unknown>, done?: string) {
    busy = true;
    error = "";
    notice = "";
    try {
      await command(cmd);
      if (done) notice = done;
      await refresh();
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }

  const bevById = (id: string) => st?.beverages.find((b) => b.id === id);
  const label = (id: string) => (id ? bevById(id)?.name || id : "");
  const slotAt = (row: number, col: number) =>
    st?.slots.find((s) => s.row === row && s.col === col);
  const selSlot = $derived(st?.slots.find((s) => s.name === selected));
  const moving = $derived(!!(st && (st.admin_move || st.transit || st.action)));
  const blocked = $derived(!st || !!st.fault || moving || busy);

  function select(name: string) {
    selected = name;
    editing = "";
    confirmRemove = false;
    pick = "";
    clearOld = true;
    error = "";
    notice = "";
  }

  function startEdit(id: string) {
    const b = bevById(id);
    if (!b) return;
    form = { id: b.id, name: b.name, kind: b.kind, height: Math.round(b.bottle_height_mm), noStopper: b.no_stopper };
    editing = "edit";
  }

  function startNew() {
    form = { id: "", name: "", kind: "white", height: 300, noStopper: false };
    editing = "new";
  }

  function slug(name: string) {
    let base = name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "") || "wine";
    let id = base;
    for (let i = 2; bevById(id); i++) id = `${base}-${i}`;
    return id;
  }

  async function saveForm() {
    if (!form.name.trim()) {
      error = "Give the wine a name";
      return;
    }
    const id = editing === "new" ? slug(form.name) : form.id;
    const bev = {
      id,
      name: form.name.trim(),
      kind: form.kind.trim(),
      bottle_height_mm: Number(form.height),
      no_stopper: form.noStopper,
    };
    busy = true;
    error = "";
    try {
      await command({ "fridge-beverage-set": bev });
      if (editing === "new") {
        // A new wine is set on the staging area; store it in a hole next.
        await command({ "fridge-set": { location: "stage", beverage: id } });
        notice = `${bev.name} is on the staging area. Choose an empty position and "Store staged bottle here".`;
      } else {
        notice = `Saved ${bev.name}.`;
      }
      editing = "";
      await refresh();
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }

  const rows = [0, 1];
  const cols = Array.from({ length: 10 }, (_, i) => i);
</script>

<div class="tray">
  <header>
    <h1>Fridge admin</h1>
    <div class="state">
      {#if st?.fault}
        <span class="fault">Paused: {st.fault}</span>
        <button class="small" disabled={busy} onclick={() => run({ "fridge-clear-fault": true }, "Fault cleared.")}>
          Clear fault
        </button>
      {:else if st?.admin_move}
        <span class="working">Moving {st.admin_move.from === "stage" ? "the staged bottle" : st.admin_move.from} to {st.admin_move.to === "stage" ? "the staging area" : st.admin_move.to}...</span>
      {:else if st?.action}
        <span class="working">{st.action}...</span>
      {:else if st}
        <span class="idle">Ready</span>
      {/if}
    </div>
    <button class="close" onclick={onClose}>Close</button>
  </header>

  <div class="body">
    <section class="fridge">
      <div class="edge">Back of fridge</div>
      <div class="grid">
        {#each rows as row}
          {#each cols as col}
            {@const sl = slotAt(row, col)}
            {#if sl}
              <button
                class="cell"
                class:filled={!!sl.beverage}
                class:selected={selected === sl.name}
                class:disabled={sl.disabled}
                class:pending={st?.admin_move?.from === sl.name || st?.admin_move?.to === sl.name}
                class:tile-end={col % 2 === 1 && col < 9}
                style="grid-row: {row + 1}; grid-column: {col + 1};"
                onclick={() => select(sl.name)}
              >
                <span class="pos">{sl.name}</span>
                {#if sl.beverage}
                  <span class="wine">{label(sl.beverage)}</span>
                  <span class="size">{Math.round(bevById(sl.beverage)?.bottle_height_mm ?? 0)} mm</span>
                {:else}
                  <span class="empty">{sl.disabled ? "Disabled" : "Empty"}</span>
                {/if}
              </button>
            {:else}
              <div class="cell absent" class:tile-end={col % 2 === 1 && col < 9} style="grid-row: {row + 1}; grid-column: {col + 1};">
                <span class="empty">No tile</span>
              </div>
            {/if}
          {/each}
        {/each}
      </div>
      <div class="edge">Front of fridge (cart side)</div>

      <button
        class="cell stage"
        class:filled={!!st?.staged}
        class:selected={selected === "stage"}
        onclick={() => select("stage")}
      >
        <span class="pos">Staging area</span>
        {#if st?.staged}
          <span class="wine">{label(st.staged)}</span>
          <span class="size">
            {Math.round(bevById(st.staged)?.bottle_height_mm ?? 0)} mm{#if st.stopper}{" · "}stopper {st.stopper_off ? "off (in holder)" : "on"}{/if}
          </span>
        {:else}
          <span class="empty">Empty</span>
        {/if}
      </button>
    </section>

    <aside class="panel">
      {#if !selected}
        <p class="hint">Choose a position or the staging area.</p>
      {:else if editing}
        <h2>{editing === "new" ? "New wine on the staging area" : "Edit bottle"}</h2>
        <label>Name <input bind:value={form.name} placeholder="e.g. Decoy Sauvignon Blanc" /></label>
        <label>Kind <input bind:value={form.kind} placeholder="white, red, water..." /></label>
        <label>Bottle height (mm) <input type="number" min="150" max="450" bind:value={form.height} /></label>
        {#if st?.stopper}
          <label class="check"><input type="checkbox" bind:checked={form.noStopper} /> No stopper on this bottle</label>
        {/if}
        <div class="actions">
          <button class="primary" disabled={busy} onclick={saveForm}>Save</button>
          <button disabled={busy} onclick={() => (editing = "")}>Cancel</button>
        </div>
      {:else if selected === "stage"}
        <h2>Staging area</h2>
        {#if st?.staged}
          <p class="big">{label(st.staged)}</p>
          <div class="actions col">
            <button disabled={busy} onclick={() => startEdit(st!.staged)}>Edit bottle</button>
            <button disabled={blocked} onclick={() => run({ "fridge-set": { location: "stage", beverage: "" } }, "Staging area marked empty.")}>
              Mark empty (bottle taken away)
            </button>
          </div>
          <p class="hint">To put it in the fridge, choose an empty position and "Store staged bottle here".</p>
        {:else}
          <p class="hint">Place a bottle on the staging area by hand, then say what it is.</p>
          <label>
            Bottle
            <select bind:value={pick}>
              <option value="">Choose a wine...</option>
              {#each st?.beverages ?? [] as b}<option value={b.id}>{b.name || b.id}</option>{/each}
            </select>
          </label>
          {@const oldAt = recordedAt(pick, "stage")}
          {#if oldAt.length === 1}
            <label class="check"><input type="checkbox" bind:checked={clearOld} /> Taken from {placeName(oldAt[0])}: mark it empty</label>
          {:else if oldAt.length > 1}
            <p class="hint">{label(pick)} is also recorded in {oldAt.join(", ")}. Mark the one it came from empty.</p>
          {/if}
          <div class="actions col">
            <button class="primary" disabled={!pick || blocked} onclick={() => placeByHand("stage")}>
              It's on the staging area
            </button>
            <button disabled={busy} onclick={startNew}>New wine...</button>
          </div>
        {/if}
      {:else if selSlot}
        <h2>{selSlot.name}</h2>
        {#if selSlot.beverage}
          <p class="big">{label(selSlot.beverage)}</p>
          <div class="actions col">
            <button class="primary" disabled={blocked} onclick={() => run({ "fridge-stage-from": { location: selSlot!.name } }, `Bringing ${label(selSlot!.beverage)} to the staging area.`)}>
              Move to staging area
            </button>
            <button disabled={busy} onclick={() => startEdit(selSlot!.beverage)}>Edit bottle</button>
            {#if !confirmRemove}
              <button class="danger" disabled={blocked} onclick={() => (confirmRemove = true)}>Remove from this position</button>
            {:else}
              <p class="hint">Only once the bottle has been taken out by hand.</p>
              <button class="danger" disabled={blocked} onclick={() => { confirmRemove = false; run({ "fridge-set": { location: selSlot!.name, beverage: "" } }, `${selSlot!.name} marked empty.`); }}>
                Yes, it's out: mark {selSlot.name} empty
              </button>
              <button onclick={() => (confirmRemove = false)}>Cancel</button>
            {/if}
          </div>
        {:else if selSlot.disabled}
          <p class="hint">This position is disabled in the configuration.</p>
        {:else}
          <p class="hint">Empty.</p>
          <div class="actions col">
            <button class="primary" disabled={!st?.staged || blocked} onclick={() => run({ "fridge-store": { location: selSlot!.name } }, `Storing ${label(st!.staged)} in ${selSlot!.name}.`)}>
              Store staged bottle here{st?.staged ? ` (${label(st.staged)})` : ""}
            </button>
          </div>
          <p class="hint">Or, if you placed a bottle here by hand:</p>
          <label>
            Bottle
            <select bind:value={pick}>
              <option value="">Choose a wine...</option>
              {#each st?.beverages ?? [] as b}<option value={b.id}>{b.name || b.id}</option>{/each}
            </select>
          </label>
          {@const oldAt = recordedAt(pick, selSlot.name)}
          {#if oldAt.length === 1}
            <label class="check"><input type="checkbox" bind:checked={clearOld} /> Taken from {placeName(oldAt[0])}: mark it empty</label>
          {:else if oldAt.length > 1}
            <p class="hint">{label(pick)} is also recorded in {oldAt.join(", ")}. Mark the one it came from empty.</p>
          {/if}
          <div class="actions">
            <button disabled={!pick || blocked} onclick={() => placeByHand(selSlot!.name)}>
              It's in {selSlot.name}
            </button>
          </div>
        {/if}
      {/if}

      {#if notice}<p class="notice">{notice}</p>{/if}
      {#if error}<p class="error">{error}</p>{/if}
    </aside>
  </div>
</div>

<style>
  .tray {
    position: fixed;
    inset: 0;
    z-index: 1000;
    background: #0f0f0f;
    color: #f4f4f4;
    font-family: "IBM Plex Sans", sans-serif;
    display: flex;
    flex-direction: column;
    padding: 24px 32px;
    gap: 20px;
  }
  header {
    display: flex;
    align-items: center;
    gap: 24px;
  }
  h1 {
    font-size: 1.8rem;
    font-weight: 600;
  }
  .state {
    flex: 1;
    display: flex;
    align-items: center;
    gap: 12px;
    font-size: 1rem;
  }
  .fault { color: #ff8389; }
  .working { color: #82cfff; }
  .idle { color: #42be65; }
  .body {
    flex: 1;
    min-height: 0;
    display: grid;
    grid-template-columns: 1fr 380px;
    gap: 24px;
  }
  .fridge {
    display: flex;
    flex-direction: column;
    gap: 10px;
    min-width: 0;
  }
  .edge {
    font-size: 0.85rem;
    color: #8d8d8d;
    text-transform: uppercase;
    letter-spacing: 0.06em;
    text-align: center;
  }
  .grid {
    display: grid;
    grid-template-columns: repeat(10, minmax(0, 1fr));
    grid-template-rows: repeat(2, minmax(120px, 1fr));
    column-gap: 8px;
    row-gap: 8px;
  }
  /* A wider gap between tiles (after every second column). */
  .tile-end { margin-right: 10px; }
  .cell {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    justify-content: space-between;
    gap: 4px;
    padding: 10px;
    border-radius: 8px;
    border: 2px solid #393939;
    background: #1c1c1c;
    color: inherit;
    text-align: left;
    cursor: pointer;
    min-width: 0;
    overflow: hidden;
  }
  .cell.filled {
    background: #262626;
    border-color: #525252;
  }
  .cell.selected { border-color: #4589ff; }
  .cell.pending { border-color: #82cfff; border-style: dashed; }
  .cell.disabled { opacity: 0.5; }
  .cell.absent {
    cursor: default;
    border-style: dashed;
    background: transparent;
    opacity: 0.4;
  }
  .cell.stage {
    margin-top: 12px;
    min-height: 90px;
    max-width: 420px;
    align-self: center;
    width: 100%;
  }
  .pos {
    font-family: "IBM Plex Mono", monospace;
    font-size: 0.75rem;
    color: #a8a8a8;
  }
  .wine {
    font-weight: 600;
    font-size: 0.95rem;
    line-height: 1.2;
    overflow-wrap: anywhere;
  }
  .size, .empty {
    font-size: 0.8rem;
    color: #8d8d8d;
  }
  .panel {
    background: #161616;
    border: 1px solid #393939;
    border-radius: 8px;
    padding: 20px;
    overflow-y: auto;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }
  h2 { font-size: 1.3rem; font-weight: 600; }
  .big { font-size: 1.15rem; font-weight: 600; }
  .hint { color: #a8a8a8; font-size: 0.9rem; }
  label {
    display: flex;
    flex-direction: column;
    gap: 6px;
    font-size: 0.85rem;
    color: #c6c6c6;
  }
  label.check { flex-direction: row; align-items: center; }
  input, select {
    font-size: 1rem;
    padding: 10px;
    border-radius: 4px;
    border: 1px solid #525252;
    background: #262626;
    color: #f4f4f4;
  }
  .actions { display: flex; gap: 10px; flex-wrap: wrap; }
  .actions.col { flex-direction: column; }
  button {
    font-size: 1rem;
    padding: 12px 16px;
    border-radius: 6px;
    border: 1px solid #525252;
    background: #262626;
    color: #f4f4f4;
    cursor: pointer;
  }
  button:disabled { opacity: 0.4; cursor: not-allowed; }
  button.primary { background: #0f62fe; border-color: #0f62fe; }
  button.danger { border-color: #da1e28; color: #ff8389; }
  button.small { padding: 6px 12px; font-size: 0.85rem; }
  button.close { font-weight: 600; }
  .notice { color: #42be65; }
  .error { color: #ff8389; }
</style>
