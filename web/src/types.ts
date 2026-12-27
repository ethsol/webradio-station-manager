export interface HealthResponse {
  status: string;
  version: string;
  radioMode: string;
  yobbradioEnabled?: boolean;
  connected: boolean;
  uptimeSeconds: number;
  timestamp: string;
}

export interface StorageInfo {
  totalBytes: number;
  usedBytes: number;
  freeBytes: number;
  reserveBytes: number;
}

export interface RadioStatus {
  mode: string;
  target: string;
  connected: boolean;
  stationCount: number;
  logoCount: number;
  updatedAt: string;
  playing?: boolean;
  paused?: boolean;
  stationManager?: boolean;
  stationName?: string;
  playlistRevision?: number;
  logoRevision?: number;
  storage?: StorageInfo;
  error?: string;
}

export type RadioMode = 'local' | 'fusionbeat' | 'yobbradio';

export type Language = 'hu' | 'en';

export function normalizeRadioMode(raw?: string | null): RadioMode {
  switch ((raw ?? '').trim().toLowerCase()) {
    case 'fusionbeat':
    case 'esp32':
      return 'fusionbeat';
    case 'yobbradio':
      return 'yobbradio';
    case 'local':
    case 'mock':
    default:
      return 'local';
  }
}

export interface AppSettingsResponse {
  radioMode: RadioMode;
  radioIp: string;
  language?: Language;
  yobbradioEnabled?: boolean;
  lastStatus?: RadioStatus | null;
  lastSyncedAt?: string | null;
  syncJob?: SyncJobSnapshot | null;
}

export type SyncJobPhase = 'queued' | 'running' | 'completed' | 'failed';

export interface SyncResult {
  operation: 'read' | 'write';
  stationCount: number;
  logoCount: number;
  uploaded: number;
  downloaded: number;
  deleted: number;
  skipped: number;
  storage?: StorageInfo;
  syncedAt: string;
}

export interface SyncJobSnapshot {
  id: string;
  operation: 'read' | 'write';
  target: string;
  phase: SyncJobPhase;
  step: string;
  message: string;
  params?: Record<string, string>;
  current: number;
  total: number;
  percent: number;
  startedAt: string;
  updatedAt: string;
  finishedAt?: string;
  result?: SyncResult;
  error?: string;
}

export interface Station {
  name: string;
  url: string;
  favorite: boolean;
  genre: string;
  metaSource: string;
  learnedGainTenthsDb?: number;
  extraFields?: string[];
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
  suspicionCode?: string;
  suspicionNote?: string;
  error?: string;
  timestamp: string;
}

export interface MetaCandidate {
  matchType: MetaMatchType;
  sourceKind: MetaSourceKind;
  label: string;
  labelCode?: string;
  url?: string;
  metaSource?: string;
  title?: string;
  exactName?: boolean;
  codec?: string;
  bitrate?: number;
  countryCode?: string;
  compatible: boolean;
  note?: string;
  noteCode?: string;
  noteParams?: Record<string, string>;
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
  messageCode?: string;
  messageParams?: Record<string, string>;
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

export type LogoFitMode = 'contain' | 'cover' | 'stretch';

export type LogoColorMode =
  | 'palette16'
  | 'palette64'
  | 'palette128'
  | 'palette256'
  | 'rgba32'
  | 'rgb24';

export interface LogoOptions {
  size: number;
  fit: LogoFitMode;
  colorMode: LogoColorMode;
  quality: number;
  background: string; // "" for transparent, or "#rrggbb"
}

export interface LogoLimits {
  maxDimension: number;
  artworkDimension: number;
  maxFileBytes: number;
  maxFilenameLen: number;
  maxStationNameBytes: number;
  maxMapEntries: number;
  maxUploadBytes: number;
}

export interface LogoOptionsResponse {
  options: LogoOptions;
  limits: LogoLimits;
}

export interface LogoMapEntry {
  stationName: string;
  sourceUrl?: string;
  filename: string;
  remoteOnly?: boolean;
}

export interface LogoFileInfo {
  name: string;
  size: number;
  updatedAt: string;
}

export interface LogoMapResponse {
  entries: LogoMapEntry[];
  files: LogoFileInfo[];
  count: number;
}

export type LogoSourceKind =
  | 'radio_browser'
  | 'tunein'
  | 'myonlineradio'
  | 'image_search'
  | 'html_meta'
  | 'origin_icon'
  | 'manual_url'
  | 'upload';

export interface LogoCandidateAttempt {
  url: string;
  source: LogoSourceKind;
  label: string;
  finalHost?: string;
  finalUrl?: string;
  statusCode?: number;
  stage: string;
  error: string;
}

export interface LogoCandidate {
  url: string;
  source: LogoSourceKind;
  label: string;
  score: number;
  sizeHint?: number;
  matchExact?: boolean;
  generic?: boolean;
}

export interface LogoProcessResult {
  width: number;
  height: number;
  colorMode: LogoColorMode;
  quality: number;
  paletteColors?: number;
  sizeBytes: number;
  sourceFormat: string;
  sourceWidth: number;
  sourceHeight: number;
  adjusted?: boolean;
  warning?: string;
}

export interface LogoUploadResult {
  stationName: string;
  filename: string;
  sourceKind: LogoSourceKind;
  sourceUrl?: string;
  process: LogoProcessResult;
}

export interface LogoStationTarget {
  rowId?: string;
  index: number;
  name: string;
  url: string;
  metaSource?: string;
}

export type LogoResultStatus =
  | 'pending'
  | 'saved'
  | 'suggested'
  | 'skipped'
  | 'not_found'
  | 'failed';

export interface LogoStationResult {
  rowId?: string;
  index: number;
  name: string;
  url: string;
  status: LogoResultStatus;
  filename?: string;
  sourceUrl?: string;
  sourceKind?: LogoSourceKind;
  sizeBytes?: number;
  width?: number;
  height?: number;
  colorMode?: LogoColorMode;
  candidates?: LogoCandidate[];
  attempts?: LogoCandidateAttempt[];
  message?: string;
  messageCode?: string;
  messageParams?: Record<string, string>;
  error?: string;
  completed: boolean;
}

export type LogoJobPhase = 'queued' | 'running' | 'completed' | 'cancelled' | 'failed';

export interface LogoJobSnapshot {
  id: string;
  scope: 'missing' | 'selected';
  phase: LogoJobPhase;
  options: LogoOptions;
  total: number;
  done: number;
  saved: number;
  suggested: number;
  skipped: number;
  notFound: number;
  failed: number;
  startedAt: string;
  updatedAt: string;
  finishedAt?: string;
  error?: string;
  results: LogoStationResult[];
}

export interface StartLogoJobRequest {
  scope: 'missing' | 'selected';
  stations: LogoStationTarget[];
  options?: LogoOptions;
  onlyMissing?: boolean;
}

export const LOGO_SIZE_PRESETS = [80, 96, 120, 136, 160, 200, 256] as const;

export const LOGO_COLOR_MODE_LABELS: Record<LogoColorMode, string> = {
  palette16: 'Indexed PNG - 16 colors (4-bit)',
  palette64: 'Indexed PNG - 64 colors (6-bit)',
  palette128: 'Indexed PNG - 128 colors (7-bit)',
  palette256: 'Indexed PNG - 256 colors (8-bit, recommended)',
  rgba32: 'Truecolor PNG - 32-bit RGBA (transparent)',
  rgb24: 'Truecolor PNG - 24-bit RGB (opaque)',
};

export const DEFAULT_LOGO_OPTIONS: LogoOptions = {
  size: 136,
  fit: 'contain',
  colorMode: 'palette256',
  quality: 85,
  background: '',
};

export function normalizeLogoKey(name: string): string {
  const trimmed = name.trim();
  return trimmed.startsWith('.') ? trimmed.slice(1).trim() : trimmed;
}
