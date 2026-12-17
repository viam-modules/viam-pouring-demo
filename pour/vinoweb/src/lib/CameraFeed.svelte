<script lang="ts">
  import { CameraStream } from "@viamrobotics/svelte-sdk";
  import type { Snippet } from "svelte";

  interface Props {
    name: string;
    partID: string;
    label: string;
    overlay?: Snippet;
    // Drawn over the whole picture (under the label), e.g. the pour animation.
    // Not named "effect": a variable with that name turns $effect into a
    // store subscription and breaks this component.
    pictureOverlay?: Snippet;
    stillImageUrl?: string | null;
  }

  let { name, partID, label, overlay, pictureOverlay, stillImageUrl }: Props = $props();

  let streamKey = $state(0);
  let reconnecting = $state(false);
  let containerRef: HTMLDivElement | undefined = $state();

  const HEALTH_CHECK_MS = 1000;
  const RECONNECT_DELAY_MS = 1500;
  const INITIAL_GRACE_MS = 4000;

  $effect(() => {
    void streamKey;
    // Still-image overlay replaces the live stream; skip reconnect health checks.
    if (stillImageUrl) return;

    let healthTimer: ReturnType<typeof setInterval> | null = null;
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
    let trackListeners: { track: MediaStreamTrack; handler: () => void }[] = [];
    const mountTime = Date.now();

    const mountDelay = setTimeout(() => {
      if (!containerRef) return;
      const video = containerRef.querySelector("video");
      if (!video) return;

      function hasLiveStream(): boolean {
        if (!video!.srcObject || !(video!.srcObject instanceof MediaStream)) return false;
        const tracks = video!.srcObject.getTracks();
        return tracks.length > 0 && tracks.some((t) => t.readyState === "live");
      }

      function doReconnect() {
        if (reconnecting) return;
        reconnecting = true;
        cleanupTrackListeners();
        if (healthTimer) clearInterval(healthTimer);
        healthTimer = null;

        reconnectTimer = setTimeout(() => {
          streamKey++;
          reconnecting = false;
        }, RECONNECT_DELAY_MS);
      }

      function attachTrackListeners() {
        cleanupTrackListeners();
        if (!video!.srcObject || !(video!.srcObject instanceof MediaStream)) return;
        for (const track of video!.srcObject.getTracks()) {
          const handler = () => doReconnect();
          track.addEventListener("ended", handler);
          trackListeners.push({ track, handler });
        }
      }

      function cleanupTrackListeners() {
        for (const { track, handler } of trackListeners) {
          track.removeEventListener("ended", handler);
        }
        trackListeners = [];
      }

      healthTimer = setInterval(() => {
        if (reconnecting) return;

        if (!hasLiveStream()) {
          if (Date.now() - mountTime > INITIAL_GRACE_MS) {
            doReconnect();
          }
          return;
        }

        attachTrackListeners();
      }, HEALTH_CHECK_MS);
    }, 1000);

    return () => {
      clearTimeout(mountDelay);
      if (healthTimer) clearInterval(healthTimer);
      if (reconnectTimer) clearTimeout(reconnectTimer);
      for (const { track, handler } of trackListeners) {
        track.removeEventListener("ended", handler);
      }
    };
  });
</script>

<div class="camera-feed" bind:this={containerRef}>
  {#if stillImageUrl}
    <img class="still-image" src={stillImageUrl} alt={label} />
  {:else}
    {#key streamKey}
      <CameraStream {name} {partID} />
    {/key}

    {#if reconnecting}
      <div class="reconnect-overlay">
        <span class="reconnect-text">Reconnecting</span>
        <div class="reconnect-bar" aria-hidden="true"><span></span></div>
      </div>
    {/if}
  {/if}

  {#if pictureOverlay}
    <div class="picture-overlay">
      {@render pictureOverlay()}
    </div>
  {/if}

  {#if overlay}
    <div class="overlay left">
      {@render overlay()}
    </div>
  {/if}
  <div class="camera-label" class:disconnected={reconnecting && !stillImageUrl}>
    <span class="label-chip">{label}</span>
  </div>
</div>

<style>
  .camera-feed {
    position: relative;
    height: 100%;
    aspect-ratio: 16/9;
    border-radius: 4px; /* radius only on photos and video */
    overflow: hidden;
    background: #000;
    display: flex;
    justify-content: center;
    align-items: center;
    max-width: 100%;
  }

  .camera-feed :global(video) {
    width: 100%;
    height: 100%;
    object-fit: cover;
  }

  .still-image {
    width: 100%;
    height: 100%;
    object-fit: cover;
    display: block;
  }

  .picture-overlay {
    position: absolute;
    inset: 0;
    z-index: 5;
    pointer-events: none;
  }

  .camera-label {
    position: absolute;
    top: calc(12px * var(--scale));
    left: calc(12px * var(--scale));
    z-index: 10;
    user-select: none;
    pointer-events: none;
  }

  /* Mono chrome chip: square, raised black, white label. */
  .label-chip {
    display: inline-block;
    font-family: var(--font-mono);
    font-size: var(--mono-chrome);
    text-transform: uppercase;
    letter-spacing: 1px;
    line-height: 1;
    padding: calc(6px * var(--scale)) calc(10px * var(--scale));
    background: var(--black-secondary);
    color: var(--text);
  }

  .camera-label.disconnected .label-chip {
    color: var(--status-error);
    box-shadow: inset 0 0 0 1px var(--status-error);
  }

  .reconnect-overlay {
    position: absolute;
    inset: 0;
    z-index: 15;
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 12px;
    background: rgba(21, 19, 22, 0.8);
  }

  .reconnect-text {
    font-family: var(--font-mono);
    font-size: var(--mono-chrome);
    text-transform: uppercase;
    letter-spacing: 1px;
    color: var(--text-muted);
  }

  .reconnect-bar {
    position: relative;
    width: 160px;
    height: 4px;
    background: var(--grey);
    overflow: hidden;
  }
  .reconnect-bar span {
    position: absolute;
    inset: 0 auto 0 0;
    width: 35%;
    background: var(--brand-1);
    animation: run 1.4s cubic-bezier(0.45, 0, 0.55, 1) infinite;
  }
  @keyframes run {
    from { transform: translateX(-100%); }
    to { transform: translateX(300%); }
  }

  .overlay.left {
    position: absolute;
    top: 16px;
    left: 16px;
    z-index: 20;
    background: var(--black-secondary);
    padding: 16px;
    color: var(--text);
    min-width: 180px;
    max-width: 260px;
    pointer-events: none;
    border: 1px solid var(--grey);
  }

  .overlay.left :global(table) {
    width: 100%;
    border-collapse: collapse;
    background: transparent;
  }

  .overlay.left :global(th),
  .overlay.left :global(td) {
    background: transparent;
    color: var(--text);
    border-bottom: 1px solid var(--grey);
    padding: 8px 16px 8px 0;
    font-family: var(--font-mono);
    font-size: 0.875rem;
    line-height: 1.125rem;
  }

  .overlay.left :global(th) {
    font-family: var(--font-sans);
    font-size: 0.8rem;
    text-transform: uppercase;
    letter-spacing: 2px;
    color: var(--text-muted);
    font-weight: 400;
  }
</style>
