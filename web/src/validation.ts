import { EQUALIZER_GENRES, type Station, type ValidationIssue } from './types';

export const MAX_STATIONS = 512;
export const MAX_FAVORITES = 96;
export const MAX_NAME_BYTES = 95;
export const MAX_URL_BYTES = 255;
export const MAX_GENRE_BYTES = 15;
export const MAX_META_ID_DIGITS = 9;

const encoder = new TextEncoder();

function utf8ByteLength(value: string): number {
  return encoder.encode(value).length;
}

function hasControlChars(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

function isAllAsciiDigits(value: string): boolean {
  if (value.length === 0) return false;
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code < 0x30 || code > 0x39) return false;
  }
  return true;
}

function validateUrlField(
  row: number,
  field: 'url' | 'metaSource',
  value: string,
  isStream: boolean
): ValidationIssue[] {
  const label = isStream ? 'Stream URL' : 'META URL';
  if (value === '') {
    if (isStream) {
      return [
        {
          row,
          field,
          severity: 'error',
          code: 'url_required',
          message: 'Stream URL is required.',
        },
      ];
    }
    return [];
  }

  if (utf8ByteLength(value) > MAX_URL_BYTES) {
    return [
      {
        row,
        field,
        severity: 'error',
        code: 'url_too_long',
        message: `${label} is too long (${utf8ByteLength(value)} bytes, max ${MAX_URL_BYTES} ASCII characters).`,
      },
    ];
  }

  let schemeLen = 0;
  if (value.startsWith('https://')) schemeLen = 8;
  else if (value.startsWith('http://')) schemeLen = 7;
  else {
    return [
      {
        row,
        field,
        severity: 'error',
        code: 'url_scheme',
        message: `${label} must start with http:// or https://.`,
      },
    ];
  }

  if (value.length === schemeLen) {
    return [
      {
        row,
        field,
        severity: 'error',
        code: 'url_missing_host',
        message: `${label} is missing a hostname.`,
      },
    ];
  }

  const first = value[schemeLen];
  if (first === '/' || first === ':' || first === '?' || first === '#' || first === '@') {
    return [
      {
        row,
        field,
        severity: 'error',
        code: 'url_invalid_host',
        message: `${label} starts with an invalid hostname.`,
      },
    ];
  }

  const issues: ValidationIssue[] = [];
  let hasSpace = false;
  let hasNonAscii = false;
  let hasControl = false;
  let hasFragment = false;
  let hasBackslash = false;
  let hasCredentials = false;
  let inAuthority = true;

  for (let i = schemeLen; i < value.length; i++) {
    const c = value[i];
    const code = value.charCodeAt(i);
    if (c === '/' || c === '?') inAuthority = false;
    if (c === ' ') hasSpace = true;
    else if (c === '#') hasFragment = true;
    else if (c === '\\') hasBackslash = true;
    else if (inAuthority && c === '@') hasCredentials = true;
    else if (code < 0x20 || code === 0x7f) hasControl = true;
    else if (code >= 0x80) hasNonAscii = true;
  }

  if (hasSpace) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_space',
      message: `${label} must not contain spaces; use %20 encoding.`,
    });
  }
  if (hasNonAscii) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_non_ascii',
      message: `${label} must contain only ASCII characters.`,
    });
  }
  if (hasControl) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_control_chars',
      message: `${label} must not contain control characters.`,
    });
  }
  if (hasFragment) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_fragment',
      message: `${label} must not contain a '#' fragment.`,
    });
  }
  if (hasBackslash) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_backslash',
      message: `${label} must not contain a '\\' character.`,
    });
  }
  if (hasCredentials) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_credentials',
      message: `${label} must not contain credentials (user:pass@).`,
    });
  }

  if (issues.length === 0) {
    try {
      const parsed = new URL(value);
      if (!parsed.hostname) {
        issues.push({
          row,
          field,
          severity: 'error',
          code: 'url_parse',
          message: `${label} is not a valid URL.`,
        });
      }
    } catch {
      issues.push({
        row,
        field,
        severity: 'error',
        code: 'url_parse',
        message: `${label} is not a valid URL.`,
      });
    }
  }

  return issues;
}

export function validateStation(row: number, station: Station): ValidationIssue[] {
  const issues: ValidationIssue[] = [];

  // Name
  if (station.name.trim() === '') {
    issues.push({
      row,
      field: 'name',
      severity: 'error',
      code: 'name_required',
      message: 'Station name is required.',
    });
  } else {
    if (station.name.includes('\t') || hasControlChars(station.name)) {
      issues.push({
        row,
        field: 'name',
        severity: 'error',
        code: 'name_control_chars',
        message: 'Station name must not contain tabs or control characters.',
      });
    }
    const nameBytes = utf8ByteLength(station.name);
    if (nameBytes > MAX_NAME_BYTES) {
      issues.push({
        row,
        field: 'name',
        severity: 'error',
        code: 'name_too_long',
        message: `Station name is too long (${nameBytes} bytes, max ${MAX_NAME_BYTES}).`,
      });
    }
  }

  // Stream URL
  issues.push(...validateUrlField(row, 'url', station.url, true));

  // Genre
  if (station.genre !== '') {
    const genreBytes = utf8ByteLength(station.genre);
    const valid = EQUALIZER_GENRES.some(
      (g) => g.toLowerCase() === station.genre.toLowerCase()
    );
    if (genreBytes > MAX_GENRE_BYTES) {
      issues.push({
        row,
        field: 'genre',
        severity: 'error',
        code: 'genre_too_long',
        message: `Genre code is too long (${genreBytes} bytes, max ${MAX_GENRE_BYTES}).`,
      });
    } else if (!valid) {
      issues.push({
        row,
        field: 'genre',
        severity: 'error',
        code: 'genre_invalid',
        message: `Unknown EQ genre: "${station.genre}".`,
      });
    }
  }

  // META ID / URL
  if (station.metaSource !== '') {
    if (utf8ByteLength(station.metaSource) > MAX_URL_BYTES) {
      issues.push({
        row,
        field: 'metaSource',
        severity: 'error',
        code: 'meta_too_long',
        message: `META ID / URL is too long (${utf8ByteLength(station.metaSource)} bytes, max ${MAX_URL_BYTES}).`,
      });
    } else if (isAllAsciiDigits(station.metaSource)) {
      if (station.metaSource.length > MAX_META_ID_DIGITS) {
        issues.push({
          row,
          field: 'metaSource',
          severity: 'error',
          code: 'meta_id_too_long',
          message: `MyOnlineRadio ID can be at most ${MAX_META_ID_DIGITS} digits.`,
        });
      }
    } else if (
      !station.metaSource.startsWith('http://') &&
      !station.metaSource.startsWith('https://')
    ) {
      issues.push({
        row,
        field: 'metaSource',
        severity: 'error',
        code: 'meta_invalid_format',
        message:
          'META ID / URL must be empty, a 1-9 digit ID, or an http:// / https:// URL.',
      });
    } else {
      issues.push(...validateUrlField(row, 'metaSource', station.metaSource, false));
    }
  }

  // Optional 6th column passthrough: learned gain in tenths of dB (-150..60)
  if (station.learnedGainTenthsDb !== undefined && station.learnedGainTenthsDb !== null) {
    if (
      !Number.isFinite(station.learnedGainTenthsDb) ||
      station.learnedGainTenthsDb < -150 ||
      station.learnedGainTenthsDb > 60
    ) {
      issues.push({
        row,
        field: 'learnedGainTenthsDb',
        severity: 'error',
        code: 'gain_out_of_range',
        message: `Learned gain (${(station.learnedGainTenthsDb / 10).toFixed(1)} dB) is out of range (-15.0 .. +6.0 dB).`,
      });
    }
  }

  return issues;
}

export function countUniqueFavorites(stations: Station[]): number {
  const seen = new Set<string>();
  for (const st of stations) {
    if (st.favorite && st.url) {
      seen.add(st.url);
    }
  }
  return seen.size;
}

export function validateStations(stations: Station[]): ValidationIssue[] {
  const issues: ValidationIssue[] = [];
  if (stations.length > MAX_STATIONS) {
    issues.push({
      row: -1,
      field: 'row',
      severity: 'error',
      code: 'too_many_stations',
      message: `Playlist can contain at most ${MAX_STATIONS} stations (current: ${stations.length}).`,
    });
  }
  const favCount = countUniqueFavorites(stations);
  if (favCount > MAX_FAVORITES) {
    issues.push({
      row: -1,
      field: 'favorite',
      severity: 'error',
      code: 'too_many_favorites',
      message: `At most ${MAX_FAVORITES} unique favorite stations are allowed (current: ${favCount}).`,
    });
  }
  stations.forEach((station, idx) => {
    issues.push(...validateStation(idx, station));
  });
  return issues;
}
