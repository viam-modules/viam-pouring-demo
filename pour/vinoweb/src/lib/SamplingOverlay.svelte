<script lang="ts">
  import { fade } from "svelte/transition";
  import logo from "../assets/viam.svg?raw";

  // Shown in the main panel while the cart samples the glass before pickup.
  // `done` of `total` samples are taken; the ring fills in one step per sample.
  let { done = 0, total = 3 }: { done?: number; total?: number } = $props();

  const steps = ["Pressing Grapes...", "Distilling with AI...", "Measuring ABV..."];

  const fraction = $derived(total > 0 ? Math.min(Math.max(done, 0), total) / total : 0);
  // One line of text per sample. If the cart takes more samples than there are
  // lines (or than one batch), it stays on the last line.
  const stepIndex = $derived(
    Math.min(steps.length - 1, Math.max(0, Math.ceil(fraction * steps.length) - 1))
  );

  // Ring geometry in SVG user units; the SVG scales with the viewport.
  const SIZE = 400;
  const STROKE = 10;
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
  aria-valuetext={steps[stepIndex]}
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

  <div class="step-text">
    {#key stepIndex}
      <p in:fade={{ duration: 300, delay: 150 }} out:fade={{ duration: 150 }}>{steps[stepIndex]}</p>
    {/key}
  </div>
</div>

<style>
  /* Fills the panel it is placed in; sizes follow the panel (cq units). */
  .sampling-overlay {
    container-type: size;
    width: 100%;
    height: 100%;
    border-radius: 12px;
    overflow: hidden;
    background: #000;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 6cqh;
    color: #fff;
  }

  .ring-wrap {
    position: relative;
    width: min(58cqh, 60cqw);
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
    stroke: rgba(255, 255, 255, 0.15);
  }

  .ring .progress {
    stroke: #fff;
    stroke-linecap: round;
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
    width: 52%;
    height: auto;
    fill: #fff;
  }

  .step-text {
    display: grid;
    text-align: center;
  }

  /* Stack the outgoing and incoming lines in one cell so they cross-fade.
     Size is set on the <p> itself: Carbon's stylesheet sizes every <p>. */
  .step-text p {
    grid-area: 1 / 1;
    margin: 0;
    color: #fff;
    font-size: clamp(1.25rem, 6cqh, 3rem);
    line-height: 1.2;
    font-weight: 400;
    letter-spacing: 0.01em;
  }

  @media (prefers-reduced-motion: reduce) {
    .ring .progress {
      transition: none;
    }
  }
</style>
