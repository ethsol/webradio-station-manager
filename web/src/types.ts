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

export type MetaMode = 'once' | '3m' | '5m';

export type MetaStatus = 'verified' | 'unverified' | 'suspicious' | 'missing' | 'offline';

export type MetaSourceKind =
  | 'none'
  | 'embedded_icy'
  | 'embedded_ogg'
  | 'icecast'
  | 'shoutcast'
  | 'radio_browser';

export type MetaMatchType = 'none' | 'exact' | 'alternative' | 'stream_only';

export type MetaJobPhase =
  | 'queued'
  | 'pass1'
  | 'waiting'
  | 'pass2'
  | 'completed'
  | 'cancelled'
  | 'failed';

export interface MetaStationInput {
  rowId: string;
  index: number;
  name: string;
  url: string;
  metaSource: string;
}

export interface MetaSampleResult {
  title?: string;
  rawTitle?: string;
  contentType?: string;
  source: MetaSourceKind;
  icyMetaInt?: number;
  redirectedUrl?: string;
  statusCode?: number;
  suspicious?: boolean;
  suspicionNote?: string;
  error?: string;
  timestamp: string;
}

export interface MetaCandidate {
  matchType: MetaMatchType;
  sourceKind: MetaSourceKind;
  label: string;
  url?: string;
  metaSource?: string;
  title?: string;
  exactName?: boolean;
  codec?: string;
  bitrate?: number;
  compatible: boolean;
  note?: string;
}

export interface MetaStationResult {
  rowId: string;
  index: number;
  name: string;
  currentUrl: string;
  currentMetaSource: string;
  protected: boolean;
  status: MetaStatus | '';
  source: MetaSourceKind;
  firstSample?: MetaSampleResult;
  secondSample?: MetaSampleResult;
  titles?: string[];
  suggestedUrl?: string;
  suggestedMetaSource: string;
  matchType: MetaMatchType;
  candidates?: MetaCandidate[];
  message?: string;
  error?: string;
  completed: boolean;
}

export interface MetaJobSnapshot {
  id: string;
  mode: MetaMode;
  phase: MetaJobPhase;
  waitSeconds: number;
  waitTotalSeconds: number;
  waitEndsAt?: string;
  total: number;
  pass1Done: number;
  pass2Done: number;
  done: number;
  etaSeconds: number;
  workers: number;
  timeoutSeconds: number;
  startedAt: string;
  updatedAt: string;
  finishedAt?: string;
  error?: string;
  results: MetaStationResult[];
  counts: Partial<Record<MetaStatus, number>>;
}

export interface StartMetaJobRequest {
  mode: MetaMode;
  stations: MetaStationInput[];
  timeoutSeconds?: number;
  workers?: number;
}

export interface MetaApplyChange {
  rowId: string;
  index: number;
  currentUrl: string;
  url?: string;
  metaSource?: string;
  applyUrl: boolean;
  applyMetaSource: boolean;
}

export interface RadioBrowserStation {
  id: string;
  name: string;
  url: string;
  originalUrl?: string;
  bitrate: number;
  codec: string;
  country: string;
  countryCode: string;
  language: string;
  tags: string[];
  favicon: string;
  homepage?: string;
  votes: number;
  clickCount: number;
  valid: boolean;
  issue?: string;
}

export interface RadioBrowserSearchParams {
  name?: string;
  country?: string;
  countrycode?: string;
  language?: string;
  tag?: string;
  limit?: number;
  order?: 'votes' | 'clickcount' | 'name' | 'bitrate';
  hidebroken?: boolean;
}

export interface RadioBrowserSearchResult {
  stations: RadioBrowserStation[];
  count: number;
  limit: number;
  query?: string;
}

export interface MyOnlineRadioCountry {
  code: string;
  domain: string;
  firmwareCompatible: boolean;
}

export interface MyOnlineRadioStation {
  id: string;
  name: string;
  country: string;
  domain: string;
  pageUrl?: string;
  logoUrl?: string;
  currentTitle?: string;
  exactMatch: boolean;
  firmwareCompatible: boolean;
  source: string;
}

export interface MyOnlineRadioSearchResult {
  stations: MyOnlineRadioStation[];
  count: number;
  query: string;
  country: string;
  domain: string;
  firmwareCompatible: boolean;
  warning?: string;
}
