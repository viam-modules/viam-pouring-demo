<script lang="ts">
  import type { Snippet } from "svelte";
  import PointCloud3D from "./PointCloud3D.svelte";
  import CameraFeed from "./CameraFeed.svelte";
  import PourWave from "./PourWave.svelte";
  import type { SegmentedObject } from "./types.js";

  interface Props {
    statusBar: Snippet;
    status: string;
    // When set, fills the panel in place of the cameras (sampling progress,
    // "glass done").
    takeover?: Snippet;
    // Camera that watches the glass during the pour (the corner webcam).
    pourCamName: string;
    // Pour progress 0-100 for the animation over the pour camera, or null.
    pourPercent?: number | null;
    // The 3D cup view is only drawn while its data is being polled; with
    // polling off it would just be an empty panel.
    showPointCloud?: boolean;
    segmentedObjects?: SegmentedObject[];
    cupHeightMm?: number;
    cupWidthMm?: number;
    leftStillImageUrl?: string | null;
    rightStillImageUrl?: string | null;
  }

  let {
    statusBar,
    status,
    takeover,
    pourCamName,
    pourPercent = null,
    showPointCloud = false,
    segmentedObjects = [],
    cupHeightMm = 0,
    cupWidthMm = 0,
    leftStillImageUrl = null,
    rightStillImageUrl = null,
  }: Props = $props();

  const pouring = $derived(status === "pouring");
</script>

<main class="main-content">
  <header class="status-bar">
    {@render statusBar()}
  </header>

  {#if takeover}
    <section class="content-area takeover">
      {@render takeover()}
    </section>
  {:else if pouring}
    <section class="content-area pour-only">
      <div class="cam-area">
        <CameraFeed name={pourCamName} partID="xxx" label="Pour Camera">
          {#snippet pictureOverlay()}
            <PourWave percent={pourPercent} />
          {/snippet}
        </CameraFeed>
      </div>
    </section>
  {:else}
    <section class="content-area cameras" class:with-pcd={showPointCloud}>
      {#if showPointCloud}
        <div class="pcd-area">
          <div class="pcd-view-wrap">
            <PointCloud3D objects={segmentedObjects} {cupHeightMm} {cupWidthMm} />
          </div>
        </div>
      {/if}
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
  /* Right column of the blueprint frame: status cell, then the content cell. */
  .main-content {
    display: flex;
    flex-direction: column;
    min-height: 0;
    min-width: 0;
  }

  .status-bar {
    position: relative;
    flex: none;
    height: var(--header-h);
    border-bottom: 1px solid var(--grey);
  }

  .content-area {
    flex: 1;
    min-height: 0;
    overflow: hidden;
  }

  .content-area.takeover {
    display: flex;
  }

  .content-area.pour-only {
    display: grid;
    grid-template-rows: 1fr;
    padding: var(--cell-pad);
  }

  /* Two cameras stacked in cells split by a 1px line, no gaps. */
  .content-area.cameras {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    grid-template-rows: 1fr 1fr;
  }

  .cam-top { grid-row: 1; border-bottom: 1px solid var(--grey); }
  .cam-bottom { grid-row: 2; }

  .content-area.cameras.with-pcd {
    grid-template-columns: minmax(0, 35%) minmax(0, 1fr);
  }

  .with-pcd .cam-top,
  .with-pcd .cam-bottom {
    grid-column: 2;
  }

  .pcd-area {
    grid-column: 1;
    grid-row: 1 / span 2;
    min-height: 0;
    min-width: 0;
    display: flex;
    flex-direction: column;
    overflow: hidden;
    border-right: 1px solid var(--grey);
  }

  .pcd-view-wrap {
    position: relative;
    flex: 1;
    min-height: 0;
    display: flex;
    flex-direction: column;
  }

  .pcd-view-wrap :global(.pcd-container) {
    flex: 1;
    min-height: 0;
  }

  .cam-area {
    min-height: 0;
    min-width: 0;
    display: flex;
    justify-content: center;
    align-items: center;
    padding: calc(var(--cell-pad) / 2) var(--cell-pad);
  }
</style>
