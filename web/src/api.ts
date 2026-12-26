import type {
  AppSettingsResponse,
  HealthResponse,
  Language,
  LogoCandidate,
  LogoJobSnapshot,
  LogoMapResponse,
  LogoOptions,
  LogoOptionsResponse,
  LogoUploadResult,
  MergeResponse,
  MergeStrategy,
  MetaJobSnapshot,
  MyOnlineRadioCountry,
  MyOnlineRadioSearchResult,
  ParseResponse,
  RadioBrowserSearchParams,
  RadioBrowserSearchResult,
  RadioMode,
  RadioStatus,
  StartLogoJobRequest,
  StartMetaJobRequest,
  Station,
  StationsResponse,
  SyncJobSnapshot,
  ValidationIssue,
} from './types';

export class ApiError extends Error {
  status: number;
  issues?: ValidationIssue[];

  constructor(message: string, status: number, issues?: ValidationIssue[]) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.issues = issues;
  }
}

async function parseErrorResponse(res: Response): Promise<ApiError> {
  try {
    const body = (await res.json()) as { error?: string; issues?: ValidationIssue[] };
    return new ApiError(body.error || `HTTP ${res.status}`, res.status, body.issues);
  } catch {
    return new ApiError(`HTTP ${res.status}`, res.status);
  }
}

const BACKEND_UNREACHABLE_MESSAGE =
  'Local backend server is unreachable or the connection was lost.';

function isNetworkFetchError(err: unknown): boolean {
  if (!(err instanceof Error)) return false;
  if (err.name === 'AbortError') return false;
  const msg = err.message.toLowerCase();
  return (
    err instanceof TypeError ||
    msg.includes('failed to fetch') ||
    msg.includes('networkerror') ||
    msg.includes('load failed') ||
    msg.includes('network request failed')
  );
}

async function safeFetch(url: string, init?: RequestInit): Promise<Response> {
  try {
    return await fetch(url, { cache: 'no-store', ...init });
  } catch (err) {
    if (isNetworkFetchError(err)) {
      throw new ApiError(BACKEND_UNREACHABLE_MESSAGE, 0);
    }
    throw err;
  }
}

async function fetchJson<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await safeFetch(url, init);
  if (!res.ok) {
    throw await parseErrorResponse(res);
  }
  return (await res.json()) as T;
}

export function fetchHealth(): Promise<HealthResponse> {
  return fetchJson<HealthResponse>('/api/health');
}

export function fetchSettings(): Promise<AppSettingsResponse> {
  return fetchJson<AppSettingsResponse>('/api/settings');
}

export function saveSettings(
  radioMode: RadioMode,
  radioIp: string,
  language?: Language
): Promise<AppSettingsResponse> {
  const payload: { radioMode: RadioMode; radioIp: string; language?: Language } = {
    radioMode,
    radioIp,
  };
  if (language) {
    payload.language = language;
  }
  return fetchJson<AppSettingsResponse>('/api/settings', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export function testRadioConnection(radioIp: string): Promise<RadioStatus> {
  return fetchJson<RadioStatus>('/api/radio/test', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ radioIp }),
  });
}

export function startRadioRead(
  radioIp?: string
): Promise<SyncJobSnapshot | { mode: 'local' | 'mock'; stations: Station[]; count: number }> {
  return fetchJson('/api/radio/read', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ radioIp: radioIp ?? '' }),
  });
}

export function startRadioWrite(
  stations: Station[],
  radioIp?: string
): Promise<SyncJobSnapshot | { mode: 'local' | 'mock'; stations: Station[]; count: number }> {
  return fetchJson('/api/radio/write', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ stations, radioIp: radioIp ?? '' }),
  });
}

export function fetchCurrentSyncJob(): Promise<{ job: SyncJobSnapshot | null }> {
  return fetchJson<{ job: SyncJobSnapshot | null }>('/api/radio/sync/current');
}

export function syncJobEventsUrl(id: string): string {
  return `/api/radio/sync/${encodeURIComponent(id)}/events`;
}

export function fetchRadioStatus(): Promise<RadioStatus> {
  return fetchJson<RadioStatus>('/api/radio/status');
}

export function fetchRadioStations(): Promise<StationsResponse> {
  return fetchJson<StationsResponse>('/api/radio/stations');
}

export function writeRadioStations(stations: Station[]): Promise<StationsResponse> {
  return fetchJson<StationsResponse>('/api/radio/stations', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ stations }),
  });
}

export function importPlaylistFile(file: File): Promise<ParseResponse> {
  const form = new FormData();
  form.append('file', file);
  return fetchJson<ParseResponse>('/api/playlist/import', {
    method: 'POST',
    body: form,
  });
}

export function mergePlaylistFile(
  existing: Station[],
  file: File,
  strategy: MergeStrategy
): Promise<MergeResponse> {
  const form = new FormData();
  form.append('existing', JSON.stringify(existing));
  form.append('strategy', strategy);
  form.append('file', file);
  return fetchJson<MergeResponse>('/api/playlist/merge', {
    method: 'POST',
    body: form,
  });
}

export async function exportPlaylist(
  stations: Station[],
  filename = 'fusionbeat_playlist.csv'
): Promise<{ blob: Blob; filename: string }> {
  const res = await safeFetch('/api/playlist/export', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ stations, filename }),
    cache: 'no-store',
  });
  if (!res.ok) {
    throw await parseErrorResponse(res);
  }
  const cd = res.headers.get('Content-Disposition') ?? '';
  const match = /filename="([^"]+)"/.exec(cd);
  const resolvedName = match ? match[1] : filename;
  const blob = await res.blob();
  return { blob, filename: resolvedName };
}

export function startMetaJob(req: StartMetaJobRequest): Promise<MetaJobSnapshot> {
  return fetchJson<MetaJobSnapshot>('/api/meta/jobs', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(req),
  });
}

export function fetchCurrentMetaJob(): Promise<{ job: MetaJobSnapshot | null }> {
  return fetchJson<{ job: MetaJobSnapshot | null }>('/api/meta/jobs/current');
}

export function fetchMetaJob(id: string): Promise<MetaJobSnapshot> {
  return fetchJson<MetaJobSnapshot>(`/api/meta/jobs/${encodeURIComponent(id)}`);
}

export function cancelMetaJob(id: string): Promise<MetaJobSnapshot> {
  return fetchJson<MetaJobSnapshot>(`/api/meta/jobs/${encodeURIComponent(id)}/cancel`, {
    method: 'POST',
  });
}

export function metaJobEventsUrl(id: string): string {
  return `/api/meta/jobs/${encodeURIComponent(id)}/events`;
}

export function searchRadioBrowser(
  params: RadioBrowserSearchParams,
  signal?: AbortSignal
): Promise<RadioBrowserSearchResult> {
  const qs = new URLSearchParams();
  if (params.name?.trim()) qs.set('name', params.name.trim());
  if (params.country?.trim()) qs.set('country', params.country.trim());
  if (params.countrycode?.trim()) qs.set('countrycode', params.countrycode.trim());
  if (params.language?.trim()) qs.set('language', params.language.trim());
  if (params.tag?.trim()) qs.set('tag', params.tag.trim());
  if (params.limit && params.limit > 0) qs.set('limit', String(params.limit));
  if (params.order) qs.set('order', params.order);
  if (params.hidebroken !== undefined) qs.set('hidebroken', String(params.hidebroken));
  const suffix = qs.toString();
  return fetchJson<RadioBrowserSearchResult>(
    `/api/search/radiobrowser${suffix ? `?${suffix}` : ''}`,
    { signal }
  );
}

export function searchMyOnlineRadio(
  query: string,
  country = 'HU',
  limit = 20,
  signal?: AbortSignal
): Promise<MyOnlineRadioSearchResult> {
  const qs = new URLSearchParams();
  qs.set('q', query.trim());
  if (country.trim()) qs.set('country', country.trim());
  if (limit > 0) qs.set('limit', String(limit));
  return fetchJson<MyOnlineRadioSearchResult>(`/api/search/myonlineradio?${qs.toString()}`, {
    signal,
  });
}

export function fetchMyOnlineRadioCountries(): Promise<{ countries: MyOnlineRadioCountry[] }> {
  return fetchJson<{ countries: MyOnlineRadioCountry[] }>(
    '/api/search/myonlineradio/countries'
  );
}

// --- Logo API ---

export function logoFileUrl(filename: string, revision = 0): string {
  const base = `/api/radio/logos/${encodeURIComponent(filename)}`;
  return revision > 0 ? `${base}?v=${revision}` : base;
}

export function fetchLogoOptions(): Promise<LogoOptionsResponse> {
  return fetchJson<LogoOptionsResponse>('/api/logos/options');
}

export function saveLogoOptions(options: LogoOptions): Promise<LogoOptionsResponse> {
  return fetchJson<LogoOptionsResponse>('/api/logos/options', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(options),
  });
}

export function fetchLogoMap(): Promise<LogoMapResponse> {
  return fetchJson<LogoMapResponse>('/api/logos/map');
}

export function fetchLogoCandidates(
  name: string,
  url: string,
  metaSource?: string
): Promise<{ candidates: LogoCandidate[]; count: number }> {
  const payload: { name: string; url: string; metaSource?: string } = { name, url };
  if (metaSource?.trim()) {
    payload.metaSource = metaSource.trim();
  }
  return fetchJson<{ candidates: LogoCandidate[]; count: number }>('/api/logos/candidates', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
}

export async function prepareLogoFileForUpload(file: File): Promise<File> {
  const isWebP =
    file.type === 'image/webp' || file.name.toLowerCase().endsWith('.webp');
  if (!isWebP) {
    return file;
  }
  // Convert WebP to PNG in the browser so pure-stdlib Go backend can run full quantization pipeline.
  const bitmap = await createImageBitmap(file);
  try {
    const canvas = document.createElement('canvas');
    canvas.width = bitmap.width;
    canvas.height = bitmap.height;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('Canvas is unavailable for WebP conversion.');
    ctx.drawImage(bitmap, 0, 0);
    const pngBlob = await new Promise<Blob>((resolve, reject) => {
      canvas.toBlob(
        (b) => (b ? resolve(b) : reject(new Error('WebP to PNG conversion failed.'))),
        'image/png'
      );
    });
    const baseName = file.name.replace(/\.webp$/i, '') || 'logo';
    return new File([pngBlob], `${baseName}.png`, { type: 'image/png' });
  } finally {
    bitmap.close();
  }
}

export async function uploadStationLogo(
  stationName: string,
  file: File,
  options?: LogoOptions
): Promise<LogoUploadResult> {
  const prepared = await prepareLogoFileForUpload(file);
  const form = new FormData();
  form.append('stationName', stationName);
  form.append('file', prepared);
  if (options) {
    form.append('options', JSON.stringify(options));
  }
  return fetchJson<LogoUploadResult>('/api/logos/upload', {
    method: 'POST',
    body: form,
  });
}

export function importStationLogoFromUrl(
  stationName: string,
  imageUrl: string,
  options?: LogoOptions
): Promise<LogoUploadResult> {
  return fetchJson<LogoUploadResult>('/api/logos/from-url', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ stationName, imageUrl, options }),
  });
}

export interface LogoPreviewResponse {
  blob: Blob;
  width: number;
  height: number;
  sizeBytes: number;
  colorMode: string;
  paletteColors: number;
  sourceFormat: string;
  sourceSize: string;
  adjusted: boolean;
}

export async function previewLogo(
  file: File,
  options: LogoOptions
): Promise<LogoPreviewResponse> {
  const prepared = await prepareLogoFileForUpload(file);
  const form = new FormData();
  form.append('file', prepared);
  form.append('options', JSON.stringify(options));
  const res = await safeFetch('/api/logos/preview', {
    method: 'POST',
    body: form,
    cache: 'no-store',
  });
  if (!res.ok) {
    throw await parseErrorResponse(res);
  }
  const blob = await res.blob();
  return {
    blob,
    width: Number(res.headers.get('X-Logo-Width') || options.size),
    height: Number(res.headers.get('X-Logo-Height') || options.size),
    sizeBytes: Number(res.headers.get('X-Logo-Size') || blob.size),
    colorMode: res.headers.get('X-Logo-Color-Mode') || options.colorMode,
    paletteColors: Number(res.headers.get('X-Logo-Palette-Colors') || 0),
    sourceFormat: res.headers.get('X-Logo-Source-Format') || '',
    sourceSize: res.headers.get('X-Logo-Source-Size') || '',
    adjusted: res.headers.get('X-Logo-Adjusted') === '1',
  };
}

export function deleteStationLogo(
  stationName: string
): Promise<{ stationName: string; removedFilename: string; deletedFile: boolean }> {
  return fetchJson<{ stationName: string; removedFilename: string; deletedFile: boolean }>(
    `/api/logos/station?name=${encodeURIComponent(stationName)}`,
    { method: 'DELETE' }
  );
}

export function startLogoJob(req: StartLogoJobRequest): Promise<LogoJobSnapshot> {
  return fetchJson<LogoJobSnapshot>('/api/logos/jobs', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(req),
  });
}

export function fetchCurrentLogoJob(): Promise<{ job: LogoJobSnapshot | null }> {
  return fetchJson<{ job: LogoJobSnapshot | null }>('/api/logos/jobs/current');
}

export function fetchLogoJob(id: string): Promise<LogoJobSnapshot> {
  return fetchJson<LogoJobSnapshot>(`/api/logos/jobs/${encodeURIComponent(id)}`);
}

export function cancelLogoJob(id: string): Promise<LogoJobSnapshot> {
  return fetchJson<LogoJobSnapshot>(`/api/logos/jobs/${encodeURIComponent(id)}/cancel`, {
    method: 'POST',
  });
}

export function logoJobEventsUrl(id: string): string {
  return `/api/logos/jobs/${encodeURIComponent(id)}/events`;
}
