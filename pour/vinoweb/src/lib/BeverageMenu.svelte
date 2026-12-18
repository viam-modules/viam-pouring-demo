<script lang="ts">
  import type { FridgeStatus } from "./types.js";

  let {
    fridge,
    onSelect,
  }: {
    fridge: FridgeStatus;
    onSelect: (id: string) => Promise<void>;
  } = $props();

  let pending = $state("");
  let error = $state("");

  const actionText: Record<string, string> = {
    swapping: "Fetching your choice from the fridge...",
    staging: "Fetching your choice from the fridge...",
    returning: "Returning the bottle to the fridge to keep it chilled",
    recovering: "Recovering after a restart...",
    looking: "Checking the fridge...",
    uncorking: "Opening your bottle...",
    recorking: "Closing the bottle...",
  };

  async function choose(id: string, available: boolean) {
    if (!available || pending) return;
    pending = id;
    error = "";
    try {
      await onSelect(id);
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      pending = "";
    }
  }

  function minutes(s?: number) {
    if (s === undefined) return "";
    const m = Math.ceil(s / 60);
    return m <= 1 ? "less than a minute" : `${m} min`;
  }
</script>

<section class="menu">
  <h2>Choose your drink</h2>

  {#if fridge.fault}
    <p class="fault">Beverage service paused, please ask a staff member.</p>
  {/if}

  <ul>
    {#each fridge.beverages as b (b.id)}
      <li>
        <button
          class="option"
          class:staged={b.staged}
          class:selected={fridge.desired === b.id}
          class:out={!b.available}
          disabled={!b.available || !!fridge.fault}
          onclick={() => choose(b.id, b.available)}
        >
          <span class="name">{b.name || b.id}</span>
          {#if b.kind}<span class="kind">{b.kind}</span>{/if}
          <span class="badge">
            {#if b.staged}
              Ready to pour
            {:else if fridge.desired === b.id || pending === b.id}
              Coming up...
            {:else if b.available}
              Chilled · {b.in_fridge} in fridge
            {:else}
              Out
            {/if}
          </span>
        </button>
      </li>
    {/each}
  </ul>

  {#if fridge.action && actionText[fridge.action]}
    <p class="action">{actionText[fridge.action]}</p>
  {:else if fridge.staged && fridge.staged_seconds_left !== undefined}
    <p class="hint">
      The staged bottle goes back to the fridge in {minutes(fridge.staged_seconds_left)}.
    </p>
  {/if}

  {#if error}
    <p class="fault">{error}</p>
  {/if}
</section>

<style>
  .menu {
    background: rgba(22, 22, 22, 0.92);
    border: 1px solid #393939;
    border-radius: 8px;
    padding: 20px;
    color: #f4f4f4;
    font-family: "IBM Plex Sans", sans-serif;
  }
  h2 {
    font-size: 1.4rem;
    margin-bottom: 16px;
    font-weight: 600;
  }
  ul {
    list-style: none;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  .option {
    width: 100%;
    min-height: 64px;
    display: grid;
    grid-template-columns: 1fr auto;
    grid-template-areas: "name badge" "kind badge";
    align-items: center;
    text-align: left;
    padding: 12px 16px;
    border-radius: 6px;
    border: 2px solid #525252;
    background: #262626;
    color: inherit;
    font-size: 1.1rem;
    cursor: pointer;
  }
  .option:active:not(:disabled) {
    background: #393939;
  }
  .name {
    grid-area: name;
    font-weight: 600;
  }
  .kind {
    grid-area: kind;
    font-size: 0.85rem;
    color: #a8a8a8;
    text-transform: capitalize;
  }
  .badge {
    grid-area: badge;
    font-size: 0.85rem;
    color: #c6c6c6;
  }
  .staged {
    border-color: #42be65;
  }
  .staged .badge {
    color: #42be65;
    font-weight: 600;
  }
  .selected {
    border-color: #4589ff;
  }
  .out {
    opacity: 0.45;
    cursor: not-allowed;
  }
  .action,
  .hint {
    margin-top: 14px;
    font-size: 0.95rem;
    color: #c6c6c6;
  }
  .fault {
    margin: 10px 0;
    color: #ff8389;
  }
</style>
