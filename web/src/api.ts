import type {
  HealthResponse,
  MergeResponse,
  MergeStrategy,
  MetaJobSnapshot,
  MyOnlineRadioCountry,
  MyOnlineRadioSearchResult,
  ParseResponse,
  RadioBrowserSearchParams,
  RadioBrowserSearchResult,
  RadioStatus,
  StartMetaJobRequest,
  Station,
  StationsResponse,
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

async function fetchJson<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, { cache: 'no-store', ...init });
  if (!res.ok) {
    throw await parseErrorResponse(res);
  }
  return (await res.json()) as T;
}

export function fetchHealth(): Promise<HealthResponse> {
  return fetchJson<HealthResponse>('/api/health');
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
  const res = await fetch('/api/playlist/export', {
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
