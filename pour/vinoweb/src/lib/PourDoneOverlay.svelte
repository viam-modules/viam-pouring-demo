<script lang="ts">
  import { fade } from "svelte/transition";

  // Shown in the main panel once the glass has been poured and put back,
  // until the guest takes it away.
  const message = "Remove your glass and place a new one to pour again.";

  // Drawn like a brand icon (24 grid, square caps, no fills). The line stays a
  // fixed weight as it scales, matching the 4px rule of the sampling ring.
  const BOWL = "M6.5 3.5 C5.2 9 5.6 14.6 8 18.2 C9.5 20.4 14.5 20.4 16 18.2 C18.4 14.6 18.8 9 17.5 3.5";
</script>

<div class="done" role="status" transition:fade={{ duration: 300 }}>
  <div class="art">
    <svg class="glass" viewBox="0 0 24 24" aria-hidden="true">
      <defs>
        <clipPath id="pour-done-bowl"><path d="{BOWL} Z" /></clipPath>
      </defs>
      <path d={BOWL} />
      <path d="M6.5 3.5 H17.5" />
      <!-- the pour: a level line inside the bowl -->
      <path class="level" d="M4 12.5 H20" clip-path="url(#pour-done-bowl)" />
    </svg>
    <span class="check" aria-hidden="true">
      <svg viewBox="0 0 24 24"><path d="M5 12.5 L10 17.5 L19.5 7" /></svg>
    </span>
  </div>

  <div class="caption">
    <span class="eyebrow with-square">Pour complete</span>
    <h2>{message}</h2>
  </div>
</div>

<style>
  /* Fills the panel it is placed in; sizes follow the panel (cq units). */
  .done {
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
    padding: 0 6cqw;
    color: var(--text);
  }

  .art {
    position: relative;
    width: min(46cqh, 50cqw);
    aspect-ratio: 1;
  }

  .glass {
    width: 100%;
    height: 100%;
    display: block;
    fill: none;
    stroke: var(--text);
    stroke-width: calc(3px * var(--scale));
    stroke-linecap: square;
    stroke-linejoin: miter;
  }

  .glass path {
    vector-effect: non-scaling-stroke;
  }

  .glass .level {
    stroke: var(--text-muted);
  }

  /* Tag box: lime square, black check. */
  .check {
    position: absolute;
    right: -8%;
    top: -2%;
    width: 24%;
    aspect-ratio: 1;
    background: var(--brand-1);
    display: flex;
    align-items: center;
    justify-content: center;
    transform-origin: center;
    animation: pop 0.45s cubic-bezier(0.34, 1.56, 0.64, 1) 0.2s both;
  }

  .check svg {
    width: 64%;
    height: 64%;
    fill: none;
    stroke: #000;
    stroke-width: 2.5;
    stroke-linecap: square;
    stroke-linejoin: miter;
  }

  @keyframes pop {
    from { transform: scale(0); }
    to { transform: scale(1); }
  }

  .caption {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: calc(14px * var(--scale));
    text-align: center;
  }

  .caption h2 {
    max-width: 24ch;
    text-wrap: balance;
    color: var(--text);
  }

  @media (prefers-reduced-motion: reduce) {
    .check { animation: none; }
  }
</style>
