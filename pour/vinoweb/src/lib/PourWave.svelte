<script lang="ts">
  // A translucent wine level that rises over the pour camera as the pour
  // progresses. `percent` is the cart's pour_percent (0-100), or null when the
  // pour has no progress measure; then a low, gently moving level is shown.
  let { percent = null }: { percent?: number | null } = $props();

  const known = $derived(typeof percent === "number" && Number.isFinite(percent));
  const clamped = $derived(known ? Math.min(100, Math.max(0, percent as number)) : 0);
  // Height of the liquid as a share of the frame: a sliver at 0%, about a
  // third of the frame at 100%, so the glass stays visible.
  const level = $derived(known ? 6 + clamped * 0.3 : 9);

  // One seamless wave tile (whole periods over its width), drawn twice side by
  // side so sliding it by one tile width loops without a seam.
  const TILE = 1200;
  const HEIGHT = 100;
  function wavePath(amp: number, periods: number, phase: number): string {
    const steps = 96;
    let d = `M0,${HEIGHT}`;
    for (let i = 0; i <= steps; i++) {
      const t = i / steps;
      const x = t * TILE;
      const y = HEIGHT - amp - amp * Math.sin(t * periods * 2 * Math.PI + phase);
      d += ` L${x.toFixed(1)},${y.toFixed(1)}`;
    }
    return `${d} L${TILE},${HEIGHT} Z`;
  }
  const backWave = wavePath(34, 3, 1.2);
  const frontWave = wavePath(26, 2, 0);
</script>

<div class="pour-wave" class:indeterminate={!known} aria-hidden="true">
  <div class="liquid" style="height: {level}%">
    <svg class="wave back" viewBox="0 0 {TILE * 2} {HEIGHT}" preserveAspectRatio="none">
      <path d={backWave} />
      <path d={backWave} transform="translate({TILE} 0)" />
    </svg>
    <svg class="wave front" viewBox="0 0 {TILE * 2} {HEIGHT}" preserveAspectRatio="none">
      <path d={frontWave} />
      <path d={frontWave} transform="translate({TILE} 0)" />
    </svg>
    <div class="body">
      <span class="bubble b1"></span>
      <span class="bubble b2"></span>
      <span class="bubble b3"></span>
      <span class="bubble b4"></span>
    </div>
    {#if known}
      <span class="label">{Math.round(clamped)}%</span>
    {/if}
  </div>
</div>

<style>
  .pour-wave {
    position: absolute;
    inset: 0;
    pointer-events: none;
    overflow: hidden;
  }

  .liquid {
    position: absolute;
    left: 0;
    right: 0;
    bottom: 0;
    transition: height 0.9s cubic-bezier(0.22, 1, 0.36, 1);
  }

  .body {
    position: absolute;
    inset: 0;
    background: linear-gradient(to bottom, rgba(196, 29, 82, 0.34), rgba(92, 10, 38, 0.52));
    overflow: hidden;
  }

  .wave {
    position: absolute;
    left: 0;
    bottom: 100%;
    width: 200%;
    height: 44px;
    animation: slide 7s linear infinite;
  }

  .wave.back {
    animation-duration: 11s;
    animation-direction: reverse;
  }
  .wave.back path { fill: rgba(240, 70, 120, 0.2); }
  .wave.front path { fill: rgba(196, 29, 82, 0.34); }

  @keyframes slide {
    from { transform: translateX(0); }
    to { transform: translateX(-50%); }
  }

  .indeterminate .liquid {
    animation: breathe 3.2s ease-in-out infinite;
  }
  @keyframes breathe {
    0%, 100% { transform: translateY(0); }
    50% { transform: translateY(-4%); }
  }

  .bubble {
    position: absolute;
    bottom: -8px;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: rgba(255, 255, 255, 0.28);
    animation: rise 3.6s ease-in infinite;
  }
  .b1 { left: 18%; animation-delay: 0s; }
  .b2 { left: 41%; width: 4px; height: 4px; animation-delay: 1.3s; animation-duration: 4.4s; }
  .b3 { left: 66%; animation-delay: 2.1s; animation-duration: 3.1s; }
  .b4 { left: 84%; width: 5px; height: 5px; animation-delay: 0.7s; animation-duration: 4s; }
  @keyframes rise {
    0% { transform: translateY(0); opacity: 0; }
    15% { opacity: 1; }
    100% { transform: translateY(-120px); opacity: 0; }
  }

  .label {
    position: absolute;
    right: 16px;
    bottom: 12px;
    font-family: "IBM Plex Mono", monospace;
    font-size: 0.9rem;
    font-weight: 600;
    color: rgba(255, 255, 255, 0.85);
    text-shadow: 0 1px 3px rgba(0, 0, 0, 0.6);
    letter-spacing: 0.04em;
  }

  @media (prefers-reduced-motion: reduce) {
    .wave, .bubble, .indeterminate .liquid { animation: none; }
    .liquid { transition: none; }
  }
</style>
