export interface Joint {
  index: number;
  position: number;
}

export interface SegmentedObject {
  index: number;
  totalPoints: number;
  points_x: number[];
  points_y: number[];
  points_z: number[];
  rawPCD?: Uint8Array;
  dims?: { x: number; y: number; z: number };
  position?: { x: number; y: number; z: number };
  valid?: boolean;
}

/** Matches `getCupDetails` / AnalyzeObject fields from the cart service */
export interface CupDetectionMetrics {
  valid: boolean;
  expectedHeight: number;
  observedHeight: number;
  heightDelta: number;
  heightPass: boolean;
  expectedWidth: number;
  observedWidth: number;
  widthDelta: number;
  widthPass: boolean;
  toleranceMm: number;
}

/** One option from the cart's `fridge.beverages` status. */
export interface BeverageOption {
  id: string;
  name: string;
  kind: string;
  in_fridge: number;
  staged: boolean;
  available: boolean;
}

/** The `fridge` object in the cart's status DoCommand response. */
export interface FridgeStatus {
  beverages: BeverageOption[];
  staged: string;
  desired: string;
  action: string;
  fault: string;
  staged_seconds_left?: number;
}
