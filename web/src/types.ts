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
  favorite: boolean;
  genre: string;
  metaSource: string;
  learnedGainTenthsDb?: number;
}

export interface StationsResponse {
  stations: Station[];
  count: number;
}

export type ValidationSeverity = 'error' | 'warning';

export type StationField =
  | 'row'
  | 'name'
  | 'url'
  | 'favorite'
  | 'genre'
  | 'metaSource'
  | 'learnedGainTenthsDb';

export interface ValidationIssue {
  row: number; // 0-based station index, or -1 for file-level/header issue
  line?: number; // 1-based source line number when parsed from TSV/CSV
  field: StationField;
  severity: ValidationSeverity;
  code: string;
  message: string;
}

export interface ParseResponse {
  stations: Station[];
  hasV3Header: boolean;
  schemaHeader?: string;
  issues: ValidationIssue[];
  valid: boolean;
  rowCount: number;
}

export type MergeStrategy = 'skip' | 'fill' | 'replace';

export interface DuplicateInfo {
  incomingIndex: number;
  existingIndex: number;
  name: string;
  url: string;
  action: 'skipped' | 'updated';
}

export interface MergeResponse {
  stations: Station[];
  added: number;
  skipped: number;
  updated: number;
  duplicates: DuplicateInfo[];
  issues: ValidationIssue[];
  valid: boolean;
  rowCount: number;
}

export interface ValidateResponse {
  valid: boolean;
  issues: ValidationIssue[];
}

export const EQUALIZER_GENRES = [
  '',
  'Custom',
  'Pop',
  'Blues',
  'Rock',
  'Metal',
  'Jazz',
  'Country',
  'Reggae',
  'Swing',
  'Voice',
  'Soul',
  'DrumAndBass',
  'Techno',
  'Disco',
] as const;
