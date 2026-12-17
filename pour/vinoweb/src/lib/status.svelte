<script lang="ts">
  // Status bar: a tag box with the state, the message for the guest, and a
  // 4px lime bar that runs while the cart is working.
  let {
    message = "",
    status = "standby",
    error = false,
  }: {
    message?: string;
    status?: string;
    // Show the tag in the error tone (a failed sampling attempt).
    error?: boolean;
    objectCount?: number;
  } = $props();

  // tone: "active" lime tag; "idle" grey tag; "error" red outline.
  const tones: Record<string, { tone: "active" | "idle" | "error"; busy?: boolean }> = {
    standby: { tone: "active" },
    looking: { tone: "active" },
    multiple: { tone: "error" },
    sampling: { tone: "active", busy: true },
    picking: { tone: "active", busy: true },
    prepping: { tone: "active", busy: true },
    pouring: { tone: "active", busy: true },
    placing: { tone: "active", busy: true },
    waiting: { tone: "active" },
    "manual mode": { tone: "idle" },
  };

  const current = $derived(
    error ? { tone: "error" as const, busy: true } : (tones[status] ?? { tone: "idle" as const })
  );
</script>

<div class="status">
  <div class="row">
    <span class="tag mono {current.tone}">{status}</span>
    <h3 class="message">{message}</h3>
  </div>
  <div class="bar" class:busy={current.busy} class:error={current.tone === "error"} aria-hidden="true"><span></span></div>
</div>

<style>
  .status {
    width: 100%;
    height: 100%;
  }

  .row {
    height: 100%;
    display: flex;
    align-items: center;
    gap: calc(20px * var(--scale));
    padding: 0 var(--cell-pad);
  }

  .tag {
    flex: none;
    font-size: var(--mono-chrome);
    letter-spacing: 1px;
    padding: calc(6px * var(--scale)) calc(10px * var(--scale));
    line-height: 1;
  }
  .tag.active {
    background: var(--brand-1);
    color: #000;
  }
  .tag.idle {
    background: var(--grey-raised);
    color: var(--text);
  }
  .tag.error {
    border: 1px solid var(--status-error);
    color: var(--status-error);
  }

  .message {
    color: var(--text);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  /* An indeterminate lime run on the header's bottom line while the cart
     works; no track of its own, so the row has a single 1px line. */
  .bar {
    position: absolute;
    left: 0;
    right: 0;
    bottom: -1px;
    height: 3px;
    overflow: hidden;
    pointer-events: none;
  }
  .bar span {
    position: absolute;
    inset: 0 auto 0 0;
    width: 30%;
    background: var(--brand-1);
    transform: translateX(-100%);
    opacity: 0;
  }
  .bar.busy span {
    opacity: 1;
    animation: run 1.6s cubic-bezier(0.45, 0, 0.55, 1) infinite;
  }
  .bar.error span {
    background: var(--status-error);
  }
  @keyframes run {
    from { transform: translateX(-100%); }
    to { transform: translateX(340%); }
  }

  @media (prefers-reduced-motion: reduce) {
    .bar.busy span {
      animation: none;
      transform: none;
      width: 100%;
      opacity: 0.6;
    }
  }
</style>
