<script lang="ts">
  import type { Snippet } from "svelte";
  import CameraFeed from "./CameraFeed.svelte";

  interface Props {
    statusBar: Snippet;
    // The drink list, shown beside the cameras when the demo isn't running.
    menu?: Snippet;
    status: string;
    leftStillImageUrl?: string | null;
    rightStillImageUrl?: string | null;
  }

  let {
    statusBar,
    menu,
    status,
    leftStillImageUrl = null,
    rightStillImageUrl = null,
  }: Props = $props();

  const detectionStatuses = new Set(["manual mode", "standby", "looking"]);
  const demoActive = $derived(!detectionStatuses.has(status));
</script>

<main class="main-content">
  <header class="status-bar">
    {@render statusBar()}
  </header>

  {#if demoActive}
    <section class="content-area cameras-only">
      <div class="cam-area cam-full-top">
        <CameraFeed
          name="left-cam"
          partID="xxx"
          label="Left Camera"
          stillImageUrl={leftStillImageUrl}
        />
      </div>
      <div class="cam-area cam-full-bottom">
        <CameraFeed
          name="right-cam"
          partID="xxx"
          label="Right Camera"
          stillImageUrl={rightStillImageUrl}
        />
      </div>
    </section>
  {:else}
    <section class="content-area debug-grid">
      <div class="menu-area">
        {#if menu}{@render menu()}{/if}
      </div>
      <div class="cam-area cam-top">
        <CameraFeed
          name="left-cam"
          partID="xxx"
          label="Left Camera"
          stillImageUrl={leftStillImageUrl}
        />
      </div>
      <div class="cam-area cam-bottom">
        <CameraFeed
          name="right-cam"
          partID="xxx"
          label="Right Camera"
          stillImageUrl={rightStillImageUrl}
        />
      </div>
    </section>
  {/if}
</main>

<style>
  .main-content {
    background-color: white;
    display: flex;
    flex-direction: column;
    gap: 10px;
    height: 90%;
    width: 95%;
    border-radius: 12px;
    overflow: hidden;
    padding: 20px;
    margin: auto 0;
  }

  .status-bar {
    display: flex;
    align-items: center;
    flex-shrink: 0;
  }

  .content-area {
    flex: 1;
    min-height: 0;
    background: #ddd;
    border-radius: 16px;
    padding: 15px;
    overflow: hidden;
  }

  .content-area.cameras-only {
    display: grid;
    grid-template-rows: 1fr 1fr;
    gap: 12px;
    align-items: stretch;
  }

  .cam-full-top { grid-row: 1; }
  .cam-full-bottom { grid-row: 2; }

  .content-area.debug-grid {
    display: grid;
    grid-template-columns: minmax(0, 35%) minmax(0, 1fr);
    grid-template-rows: 1fr 1fr;
    gap: 12px;
    align-items: stretch;
  }

  .menu-area {
    grid-column: 1;
    grid-row: 1 / span 2;
    min-height: 0;
    min-width: 0;
    overflow-y: auto;
  }

  .cam-top {
    grid-column: 2;
    grid-row: 1;
  }

  .cam-bottom {
    grid-column: 2;
    grid-row: 2;
  }

  .cam-area {
    min-height: 0;
    min-width: 0;
    display: flex;
    justify-content: center;
    align-items: center;
  }
</style>
