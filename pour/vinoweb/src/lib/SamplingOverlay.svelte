<script lang="ts">
  import { fade } from "svelte/transition";
  import logo from "../assets/viam.svg?raw";

  // Shown in the main panel while the cart samples the glass before pickup.
  // `done` of `total` samples are taken; the ring fills in one step per sample.
  // `error` is set after a failed attempt: the ring is back at 0 and the
  // message says what happened, until the next attempt starts.
  let {
    done = 0,
    total = 3,
    error = null,
  }: { done?: number; total?: number; error?: string | null } = $props();

  const steps = ["Pressing grapes…", "Distilling with AI…", "Measuring ABV…"];

  const fraction = $derived(total > 0 ? Math.min(Math.max(done, 0), total) / total : 0);
  // One line of text per sample. If the cart takes more samples than there are
  // lines (or than one batch), it stays on the last line.
  const stepIndex = $derived(
    Math.min(steps.length - 1, Math.max(0, Math.ceil(fraction * steps.length) - 1))
  );

  // Ring geometry in SVG user units; the SVG scales with the viewport.
  const SIZE = 400;
  const STROKE = 4; /* a 4px progress track, drawn as a ring */
  const R = (SIZE - STROKE) / 2;
  const CIRC = 2 * Math.PI * R;
  const dashOffset = $derived(CIRC * (1 - fraction));
</script>

<div
  class="sampling-overlay"
  role="progressbar"
  aria-valuemin={0}
  aria-valuemax={100}
  aria-valuenow={Math.round(fraction * 100)}
  aria-valuetext={error ?? steps[stepIndex]}
  transition:fade={{ duration: 250 }}
>
  <div class="ring-wrap">
    <svg class="ring" viewBox="0 0 {SIZE} {SIZE}" aria-hidden="true">
      <circle class="track" cx={SIZE / 2} cy={SIZE / 2} r={R} stroke-width={STROKE} />
      <circle
        class="progress"
        cx={SIZE / 2}
        cy={SIZE / 2}
        r={R}
        stroke-width={STROKE}
        stroke-dasharray={CIRC}
        stroke-dashoffset={dashOffset}
        transform="rotate(-90 {SIZE / 2} {SIZE / 2})"
      />
    </svg>
    <div class="logo" aria-label="Viam">{@html logo}</div>
  </div>

  <div class="caption">
    {#if error}
      <span class="eyebrow with-square error">Measuring again</span>
    {:else}
      <span class="eyebrow with-square">Vision check</span>
    {/if}
    <div class="step-text">
      {#key error ?? stepIndex}
        <h2 class:error-text={!!error} in:fade={{ duration: 300, delay: 150 }} out:fade={{ duration: 150 }}>
          {error ?? steps[stepIndex]}
        </h2>
      {/key}
    </div>
    <span class="mono count">
      {String(Math.min(done, total)).padStart(2, "0")} / {String(total).padStart(2, "0")}
    </span>
  </div>
</div>

<style>
  /* Fills the panel it is placed in; sizes follow the panel (cq units). */
  .sampling-overlay {
    container-type: size;
    width: 100%;
    height: 100%;
    overflow: hidden;
    background: var(--black);
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 6cqh;
    color: var(--text);
  }

  .ring-wrap {
    position: relative;
    width: min(52cqh, 56cqw);
    aspect-ratio: 1;
  }

  .ring {
    width: 100%;
    height: 100%;
    display: block;
  }

  .ring circle {
    fill: none;
  }

  .ring .track {
    stroke: var(--grey);
  }

  .ring .progress {
    stroke: var(--brand-1);
    stroke-linecap: butt; /* square, like everything else */
    transition: stroke-dashoffset 0.7s cubic-bezier(0.22, 1, 0.36, 1);
  }

  .logo {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
  }

  .logo :global(svg) {
    width: 46%;
    height: auto;
    fill: var(--text);
  }

  .caption {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: calc(14px * var(--scale));
  }

  .step-text {
    display: grid;
    text-align: center;
  }

  /* Stack the outgoing and incoming lines in one cell so they cross-fade. */
  .step-text h2 {
    grid-area: 1 / 1;
    color: var(--text);
  }

  .step-text h2.error-text {
    max-width: 26ch;
    text-wrap: balance;
  }

  .eyebrow.error {
    color: var(--status-error);
  }
  .eyebrow.error::before {
    background: var(--status-error);
  }

  .count {
    font-size: var(--caption);
    color: var(--text-muted);
  }

  @media (prefers-reduced-motion: reduce) {
    .ring .progress {
      transition: none;
    }
  }
</style>
