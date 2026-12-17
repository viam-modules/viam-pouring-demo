<script lang="ts">
  import { onMount, onDestroy } from "svelte";
  import { useRobotClient } from "@viamrobotics/svelte-sdk";
  import { GenericServiceClient, VisionClient } from "@viamrobotics/sdk";
  import { Struct } from "@bufbuild/protobuf";
  import MainContent from "./lib/MainContent.svelte";
  import Status from "./lib/status.svelte";
  import SamplingOverlay from "./lib/SamplingOverlay.svelte";
  import PourDoneOverlay from "./lib/PourDoneOverlay.svelte";
  import PointCloud3D from "./lib/PointCloud3D.svelte";
  import BrandPanel from "./lib/BrandPanel.svelte";
  import type { SegmentedObject } from "./lib/types.js";
  import { parseVisionCupObjects } from "./lib/parseVisionCups.js";

  const CUP_VISION_SERVICE = "cup-detection";
  // Corner webcam that watches the glass during the pour (the cart's
  // glass_pour_cam). Hardcoded like the other camera names below.
  const POUR_CAM = "cam-glass";

  type StatusKey =
    | "standby"
    | "looking"
    | "multiple"
    | "sampling"
    | "picking"
    | "prepping"
    | "pouring"
    | "placing"
    | "waiting"
    | "manual mode";
  let status: StatusKey = $state("standby") as StatusKey;

  let objectCount = $state(0);
  let segmentedObjects: SegmentedObject[] = $state([]);
  let cupHeightMm = $state(0);
  let cupWidthMm = $state(0);

  const statusMessages: Record<StatusKey, string> = {
    standby: "Ready to pour!",
    looking: "Please place your glass in the indicated area",
    multiple: "One glass at a time, please: remove the extra glass",
    sampling: "Measuring your glass...",
    picking: "Thank you, just a moment",
    prepping: "Preparing to pour...",
    pouring: "Pouring...",
    placing: "Placing glass down",
    waiting: "Please enjoy!",
    "manual mode": "Manual mode active",
  };

  // Statuses where the pouring demo is actively running. In any other status
  // (standby, waiting, manual mode) we show the SAM segmenter still images
  // instead of the live camera streams.
  const demoRunningStatuses = new Set<StatusKey>([
    "looking",
    "multiple",
    "sampling",
    "picking",
    "prepping",
    "pouring",
    "placing",
  ]);
  const showStillImages = (s: StatusKey) => !demoRunningStatuses.has(s);

  // -- Pickup sampling progress (full-screen view while status is "sampling") --
  let sampleDone = $state(0);
  let sampleTotal = $state(3);
  // Why the last sampling attempt failed; shown on the progress view.
  let sampleError = $state<string | null>(null);
  let showSampling = $state(false);
  let samplingHold: ReturnType<typeof setTimeout> | null = null;
  // After the last sample the cart goes straight to "picking"; keep the full
  // ring on screen this long so the 100% step is seen.
  const SAMPLING_HOLD_MS = 900;

  function applyStatus(next: StatusKey, done?: number, total?: number) {
    if (next === "sampling") {
      // A new pickup: drop the last glass's cloud so it can't show by mistake.
      if (status !== "sampling") pickupCloud = null;
      if (samplingHold) {
        clearTimeout(samplingHold);
        samplingHold = null;
      }
      if (typeof total === "number" && total > 0) sampleTotal = total;
      if (typeof done === "number") sampleDone = done;
      showSampling = true;
    } else if (showSampling && !samplingHold) {
      if (next === "picking") {
        // Sampling found the glass: finish the ring, then return to the cameras.
        sampleDone = sampleTotal;
        samplingHold = setTimeout(() => {
          showSampling = false;
          samplingHold = null;
        }, SAMPLING_HOLD_MS);
      } else {
        // No pickup point (glass gone or still moving): back to looking.
        showSampling = false;
      }
    }
    status = next;
  }

  // The pour is done and the glass is back on the table until it is taken.
  const showPourDone = $derived(status === "waiting");

  // -- Pour progress (animation over the pour camera) --
  let pourPercent = $state<number | null>(null);

  // -- Pickup cloud: every agreeing sample of the last pickup, merged --
  let pickupCloud = $state<SegmentedObject | null>(null);
  let pickupCloudSamples = $state(0);
  let pickupCupHeightMm = $state(0);
  let pickupCupWidthMm = $state(0);
  let pickupCloudId = 0;
  let pickupCloudInFlight = false;

  const asNumbers = (v: unknown): number[] =>
    Array.isArray(v) ? v.filter((n): n is number => typeof n === "number") : [];

  async function fetchPickupCloud() {
    if (!cartClient || pickupCloudInFlight) return;
    pickupCloudInFlight = true;
    try {
      const r = (await cartClient.doCommand(Struct.fromJson({ "pickup-cloud": true }))) as any;
      if (r && typeof r.id === "number" && r.id > 0) {
        const x = asNumbers(r.x);
        const y = asNumbers(r.y);
        const z = asNumbers(r.z);
        const n = Math.min(x.length, y.length, z.length);
        pickupCloud =
          n === 0
            ? null
            : { index: 0, totalPoints: n, points_x: x.slice(0, n), points_y: y.slice(0, n), points_z: z.slice(0, n) };
        pickupCloudSamples = typeof r.samples === "number" ? r.samples : 0;
        pickupCupHeightMm = typeof r.cup_height === "number" ? r.cup_height : 0;
        pickupCupWidthMm = typeof r.cup_width === "number" ? r.cup_width : 0;
        pickupCloudId = r.id;
      }
    } catch (err) {
      console.warn("pickup-cloud failed:", err);
    } finally {
      pickupCloudInFlight = false;
    }
  }

  // While the arm picks the glass up and preps the pour, the panel shows the
  // merged pickup cloud instead of the cameras.
  const showPickupCloud = $derived(
    (status === "picking" || status === "prepping") && pickupCloud !== null
  );

  // Number keys preview each status locally (the next status poll overrides
  // it). Pressing the "sampling" key again steps the progress ring.
  function handleKeydown(event: KeyboardEvent) {
    const keys = Object.keys(statusMessages) as StatusKey[];
    const keyNum = parseInt(event.key);
    if (keyNum >= 1 && keyNum <= keys.length) {
      const next = keys[keyNum - 1];
      const done = next === "sampling" && status === "sampling" ? (sampleDone % sampleTotal) + 1 : 1;
      applyStatus(next, done, sampleTotal);
    }
  }

  onMount(() => {
    window.addEventListener("keydown", handleKeydown);
    return () => window.removeEventListener("keydown", handleKeydown);
  });

  // SAM still-image URLs for left/right camera panes
  let stillImageUrls = $state<[string | null, string | null]>([null, null]);

  // Standby stills. These resource names are hardcoded; they are not module
  // attributes. The machine's vision services must use these names.
  const visionServiceNames = ["sam3-segmenter-left", "sam3-segmenter-right"];
  // Format enum values from viam.component.camera.v1.Format
  const FORMAT_JPEG = 3;
  const FORMAT_PNG = 4;
  function imageToDataUrl(image: {
    format: number;
    image: Uint8Array;
  }): string | null {
    if (!image.image || image.image.length === 0) return null;
    const mime =
      image.format === FORMAT_PNG ? "image/png" : "image/jpeg";
    // Copy into a fresh ArrayBuffer to satisfy strict BlobPart typing
    // (the proto-generated Uint8Array has an ArrayBufferLike backing store).
    const buf = new Uint8Array(image.image.byteLength);
    buf.set(image.image);
    const blob = new Blob([buf.buffer], { type: mime });
    return URL.createObjectURL(blob);
  }
  function setStillImageUrl(index: number, url: string | null) {
    const prev = stillImageUrls[index];
    stillImageUrls[index] = url;
    stillImageUrls = stillImageUrls;
    if (prev) URL.revokeObjectURL(prev);
  }

  const robotClientStore = useRobotClient(() => "xxx");
  let cartClient: GenericServiceClient | null = null;
  let cupVisionClient: VisionClient | null = null;
  let pollingHandle: ReturnType<typeof setInterval> | null = null;
  let pollingInterval = 250;
  let cupDetailLastFetch = 0;
  // Must be slower than a cold dual merge. Faster polling without an in-flight
  // guard stacks GetObjectPointClouds until the robot hits the 100 concurrent
  // request limit and starves Touch/FindCups.
  const cupDetailRefreshMs = 2000;
  let cupDetailInFlight = false;
  // TEMPORARY: PCD polling is off. Each GetObjectPointClouds runs the SAM3 merge
  // on the same camera the cart samples before pickup, and the two callers
  // taking turns made each pickup sample ~1.5-2s instead of ~0.9s. The 3D cup
  // view stays empty while this is false. Set it back to true to re-enable.
  const PCD_POLLING_ENABLED = false;

  // -- Vision (sam3 segmenters for still-image standby view) ---
  let visionClients: (VisionClient | null)[] = [null, null];
  let imagePollingHandle: ReturnType<typeof setInterval> | null = null;
  let imagePollingInterval = 1000; // ms; segmenter capture cadence
  let imageCaptureInFlight = [false, false];
  // Per-pane failure tracking so a missing/disabled vision service doesn't
  // get hammered forever. After ERROR_THRESHOLD consecutive errors we throttle
  // retries to BACKOFF_MS; any successful call resets the counter.
  let consecutiveErrors = [0, 0];
  let nextRetryAt = [0, 0];
  const ERROR_THRESHOLD = 3;
  const BACKOFF_MS = 15000;

  async function captureStillImage(index: number) {
    const client = visionClients[index];
    if (!client) return;
    if (imageCaptureInFlight[index]) return;
    // Respect backoff window for a pane whose vision service keeps failing.
    if (
      consecutiveErrors[index] >= ERROR_THRESHOLD &&
      Date.now() < nextRetryAt[index]
    ) {
      return;
    }
    imageCaptureInFlight[index] = true;
    try {
      const result = await client.captureAllFromCamera(
        // The vision service config already specifies its camera_name; passing
        // an empty string lets the service use its own configured camera.
        "",
        {
          returnImage: true,
          // We ask for detections only so we can gate on their presence --
          // they're never drawn on the image.
          returnDetections: true,
          returnClassifications: false,
          returnObjectPointClouds: false,
        }
      );
      consecutiveErrors[index] = 0;
      const hasDetection = (result.detections?.length ?? 0) > 0;
      if (hasDetection && result.image) {
        const url = imageToDataUrl(result.image);
        if (url) {
          setStillImageUrl(index, url);
          return;
        }
      }
      // No detection (or no usable image) -> fall back to the live camera.
      if (stillImageUrls[index]) {
        setStillImageUrl(index, null);
      }
    } catch (err) {
      consecutiveErrors[index] += 1;
      nextRetryAt[index] = Date.now() + BACKOFF_MS;
      if (consecutiveErrors[index] === 1 || consecutiveErrors[index] === ERROR_THRESHOLD) {
        console.warn(
          `[${visionServiceNames[index]}] captureAllFromCamera failed (errors=${consecutiveErrors[index]}):`,
          err
        );
      }
      // Fall back to the live camera stream whenever the vision call fails so
      // the user never sees a stale overlay when the service is down.
      if (stillImageUrls[index]) {
        setStillImageUrl(index, null);
      }
    } finally {
      imageCaptureInFlight[index] = false;
    }
  }

  $effect(() => {
    if (!robotClientStore) return;
    const robotClient = robotClientStore.current;
    if (robotClient && !pollingHandle) {
      if (!cartClient) cartClient = new GenericServiceClient(robotClient, "cart");
      if (!cupVisionClient) cupVisionClient = new VisionClient(robotClient, CUP_VISION_SERVICE);
      for (let i = 0; i < visionServiceNames.length; i++) {
        if (!visionClients[i]) {
          visionClients[i] = new VisionClient(
            robotClient,
            visionServiceNames[i]
          );
        }
      }

      // --- Still-image capture loop (when the demo isn't actively running) ---
      if (!imagePollingHandle) {
        imagePollingHandle = setInterval(() => {
          if (!showStillImages(status)) return;
          captureStillImage(0);
          captureStillImage(1);
        }, imagePollingInterval);
      }

      pollingHandle = setInterval(async () => {
        try {
          const result = await cartClient!.doCommand(Struct.fromJson({ status: true }));
          if (result && typeof result === "object") {
            const r = result as any;
            if ("status" in r && typeof r.status === "string") {
              const s = r.status;
              pourPercent = typeof r.pour_percent === "number" ? r.pour_percent : null;
              // Any change, not just an increase: the id starts over when the module restarts.
              if (typeof r.pickup_cloud_id === "number" && r.pickup_cloud_id > 0 && r.pickup_cloud_id !== pickupCloudId) {
                fetchPickupCloud();
              }
              if ((Object.keys(statusMessages) as StatusKey[]).includes(s as StatusKey)) {
                sampleError = s === "sampling" && typeof r.sample_error === "string" ? r.sample_error : null;
                applyStatus(
                  s as StatusKey,
                  typeof r.sample === "number" ? r.sample : undefined,
                  typeof r.samples === "number" ? r.samples : undefined
                );
              }
            }
          }
        } catch (_) {}

        // Pause heavy PCD polling while Touch/demo owns the merge camera.
        if (
          PCD_POLLING_ENABLED &&
          showStillImages(status) &&
          !cupDetailInFlight &&
          Date.now() - cupDetailLastFetch >= cupDetailRefreshMs
        ) {
          cupDetailInFlight = true;
          cupDetailLastFetch = Date.now();
          try {
            const objects = await cupVisionClient!.getObjectPointClouds("");
            const parsed = parseVisionCupObjects(objects);
            cupHeightMm = parsed.summary.cupHeightMm;
            cupWidthMm = parsed.summary.cupWidthMm;
            objectCount = parsed.summary.objectCount;

            segmentedObjects = parsed.cups.length === 0 ? [] : [parsed.cups[0]];
          } catch (_) {
          } finally {
            cupDetailInFlight = false;
          }
        }
      }, pollingInterval);
    }

    return () => {
      if (pollingHandle) {
        clearInterval(pollingHandle);
        pollingHandle = null;
      }
      if (imagePollingHandle) {
        clearInterval(imagePollingHandle);
        imagePollingHandle = null;
      }
      if (samplingHold) {
        clearTimeout(samplingHold);
        samplingHold = null;
      }
      for (let i = 0; i < stillImageUrls.length; i++) {
        if (stillImageUrls[i]) {
          URL.revokeObjectURL(stillImageUrls[i] as string);
          stillImageUrls[i] = null;
        }
      }
    };
  });

  // Drop the still images as soon as the demo begins running so the live
  // camera streams take over immediately.
  $effect(() => {
    if (!showStillImages(status)) {
      for (let i = 0; i < stillImageUrls.length; i++) {
        if (stillImageUrls[i]) {
          setStillImageUrl(i, null);
        }
      }
    }
  });
</script>

<div class="app-container">
  <BrandPanel {status} />
  <MainContent
    {status}
    takeover={showSampling
      ? samplingView
      : showPickupCloud
        ? pickupCloudView
        : showPourDone
          ? pourDoneView
          : undefined}
    {pourPercent}
    pourCamName={POUR_CAM}
    showPointCloud={PCD_POLLING_ENABLED}
    {segmentedObjects}
    {cupHeightMm}
    {cupWidthMm}
    leftStillImageUrl={stillImageUrls[0]}
    rightStillImageUrl={stillImageUrls[1]}
  >
    {#snippet statusBar()}
      <Status
        message={sampleError && status === "sampling" ? "Measuring again..." : statusMessages[status]}
        {status}
        error={!!sampleError && status === "sampling"}
        {objectCount}
      />
    {/snippet}
  </MainContent>
</div>

{#snippet samplingView()}
  <SamplingOverlay done={sampleDone} total={sampleTotal} error={sampleError} />
{/snippet}

{#snippet pourDoneView()}
  <PourDoneOverlay />
{/snippet}

{#snippet pickupCloudView()}
  <div class="pickup-cloud">
    <PointCloud3D
      objects={pickupCloud ? [pickupCloud] : []}
      cupHeightMm={pickupCupHeightMm}
      cupWidthMm={pickupCupWidthMm}
    />
    <div class="pickup-cloud-caption">
      <span class="eyebrow with-square">Your glass</span>
      <span class="mono samples">{String(pickupCloudSamples).padStart(2, "0")} samples combined</span>
    </div>
  </div>
{/snippet}

<style>
  /* Blueprint frame: one box of 1px lines inside a 40px gutter. */
  .app-container {
    position: fixed;
    inset: var(--gutter);
    display: grid;
    grid-template-columns: 34.4% minmax(0, 1fr);
    grid-template-rows: minmax(0, 1fr);
    border: 1px solid var(--grey);
    overflow: hidden;
  }

  .pickup-cloud {
    position: relative;
    width: 100%;
    height: 100%;
    overflow: hidden;
    background: var(--black-secondary);
  }

  .pickup-cloud-caption {
    position: absolute;
    top: var(--cell-pad);
    left: var(--cell-pad);
    display: flex;
    flex-direction: column;
    gap: 8px;
    pointer-events: none;
  }

  .pickup-cloud-caption .samples {
    font-size: var(--mono-chrome);
    color: var(--text);
  }
</style>
