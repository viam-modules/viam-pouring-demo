<script lang="ts">
  import { fade } from "svelte/transition";

  // Shown in the main panel once the glass has been poured and put back,
  // until the guest takes it away.
  const message = "Remove your glass and place a new one to pour again";

  // Glass outline, shared by the clip path (closed) and the stroke (open rim).
  const BOWL = "M200,120 C158,205 132,330 158,428 C180,500 244,522 310,522 C376,522 440,500 462,428 C488,330 462,205 420,120";
</script>

<div class="done-overlay" role="status" transition:fade={{ duration: 300 }}>
  <svg class="glass" viewBox="110 40 490 500" role="img" aria-label="A poured glass of wine with a check mark">
    <defs>
      <clipPath id="pour-done-bowl"><path d="{BOWL} Z" /></clipPath>
      <linearGradient id="pour-done-wine" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="#a3123f" />
        <stop offset="1" stop-color="#5c0a26" />
      </linearGradient>
    </defs>

    <g clip-path="url(#pour-done-bowl)">
      <rect x="100" y="318" width="420" height="220" fill="url(#pour-done-wine)" />
      <ellipse cx="310" cy="318" rx="176" ry="20" fill="#c41d52" />
    </g>

    <path d={BOWL} fill="none" stroke="#fff" stroke-width="7" stroke-linecap="round" />
    <ellipse cx="310" cy="120" rx="110" ry="16" fill="none" stroke="#fff" stroke-width="7" />
    <path d="M196,210 C180,270 176,340 190,400" fill="none" stroke="#fff" stroke-opacity="0.35" stroke-width="9" stroke-linecap="round" />

    <!-- Viam wordmark on the glass -->
    <g transform="translate(238 400) scale(0.49)" fill="#fff">
      <path d="M42.69,28.8L21.27,0H0L42.69,57.16,85.39,0h-21.13l-21.56,28.8Z" />
      <path d="M293.78,0h-22.43l-23.73,28.94L224.03,0h-22.58V57.16h16.93V20.84l29.23,36.32,29.38-36.32V57.16h17.08V0h-.29Z" />
      <path d="M107,0h-17.08V57.16h17.08V0Z" />
      <path d="M111.53,57.16h21.13l21.56-28.8,21.42,28.8h21.27L154.22,0l-42.69,57.16Z" />
    </g>

    <g class="check">
      <circle cx="488" cy="150" r="92" fill="#00e38c" stroke="#000" stroke-width="12" />
      <path d="M440,152 L475,188 L538,116" fill="none" stroke="#000" stroke-width="24" stroke-linecap="round" stroke-linejoin="round" />
    </g>
  </svg>

  <p class="message">{message}</p>
</div>

<style>
  /* Fills the panel it is placed in; sizes follow the panel (cq units). */
  .done-overlay {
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
    gap: 4cqh;
    padding: 0 6cqw;
    color: #fff;
  }

  .glass {
    width: min(64cqh, 70cqw);
    height: auto;
    display: block;
  }

  .check {
    transform-box: fill-box;
    transform-origin: center;
    animation: pop 0.5s cubic-bezier(0.34, 1.56, 0.64, 1) 0.25s both;
  }

  @keyframes pop {
    from { transform: scale(0); }
    to { transform: scale(1); }
  }

  .message {
    margin: 0;
    max-width: 30ch;
    font-size: clamp(1.25rem, 5.5cqh, 3rem);
    line-height: 1.2;
    font-weight: 400;
    color: #fff;
    text-align: center;
    text-wrap: balance;
  }

  @media (prefers-reduced-motion: reduce) {
    .check { animation: none; }
  }
</style>
