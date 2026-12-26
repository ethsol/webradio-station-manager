export interface HealthResponse {
  status: string;
  version: string;
  radioMode: string;
  connected: boolean;
  uptimeSeconds: number;
  timestamp: string;
}

export interface RadioStatus {
  mode: string;
  target: string;
  connected: boolean;
  stationCount: number;
  logoCount: number;
  updatedAt: string;
}

export interface Station {
  name: string;
  url: string;
  genre?: string;
  metaSource?: string;
  favorite?: boolean;
  learnedGainValid?: boolean;
  learnedGainTenthsDb?: number;
}

export interface StationsResponse {
  stations: Station[];
  count: number;
}
