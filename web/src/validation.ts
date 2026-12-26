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
  const label = isStream ? 'A stream URL' : 'A META URL';
  if (value === '') {
    if (isStream) {
      return [
        {
          row,
          field,
          severity: 'error',
          code: 'url_required',
          message: 'A stream URL kötelező.',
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
        message: `${label} túl hosszú (${utf8ByteLength(value)} bájt, max. ${MAX_URL_BYTES} ASCII karakter).`,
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
        message: `${label} csak http:// vagy https:// protokollal kezdődhet.`,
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
        message: `${label} nem tartalmaz hosztnevet.`,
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
        message: `${label} érvénytelen hosztnévvel kezdődik.`,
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
      message: `${label} nem tartalmazhat szóközt; használd a %20 kódolást.`,
    });
  }
  if (hasNonAscii) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_non_ascii',
      message: `${label} kizárólag ASCII karaktereket tartalmazhat.`,
    });
  }
  if (hasControl) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_control_chars',
      message: `${label} nem tartalmazhat vezérlőkaraktert.`,
    });
  }
  if (hasFragment) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_fragment',
      message: `${label} nem tartalmazhat '#' fragment részt.`,
    });
  }
  if (hasBackslash) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_backslash',
      message: `${label} nem tartalmazhat '\\' karaktert.`,
    });
  }
  if (hasCredentials) {
    issues.push({
      row,
      field,
      severity: 'error',
      code: 'url_credentials',
      message: `${label} nem tartalmazhat bejelentkezési adatokat (user:pass@).`,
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
          message: `${label} nem érvényes URL.`,
        });
      }
    } catch {
      issues.push({
        row,
        field,
        severity: 'error',
        code: 'url_parse',
        message: `${label} nem érvényes URL.`,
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
      message: 'Az állomás neve kötelező.',
    });
  } else {
    if (station.name.includes('\t') || hasControlChars(station.name)) {
      issues.push({
        row,
        field: 'name',
        severity: 'error',
        code: 'name_control_chars',
        message: 'Az állomás neve nem tartalmazhat tabulátort vagy vezérlőkaraktert.',
      });
    }
    const nameBytes = utf8ByteLength(station.name);
    if (nameBytes > MAX_NAME_BYTES) {
      issues.push({
        row,
        field: 'name',
        severity: 'error',
        code: 'name_too_long',
        message: `Az állomás neve túl hosszú (${nameBytes} bájt, max. ${MAX_NAME_BYTES}).`,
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
        message: `A műfaj kód túl hosszú (${genreBytes} bájt, max. ${MAX_GENRE_BYTES}).`,
      });
    } else if (!valid) {
      issues.push({
        row,
        field: 'genre',
        severity: 'error',
        code: 'genre_invalid',
        message: `Ismeretlen EQ műfaj: "${station.genre}".`,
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
        message: `A META ID / URL túl hosszú (${utf8ByteLength(station.metaSource)} bájt, max. ${MAX_URL_BYTES}).`,
      });
    } else if (isAllAsciiDigits(station.metaSource)) {
      if (station.metaSource.length > MAX_META_ID_DIGITS) {
        issues.push({
          row,
          field: 'metaSource',
          severity: 'error',
          code: 'meta_id_too_long',
          message: `A MyOnlineRadio ID legfeljebb ${MAX_META_ID_DIGITS} számjegy lehet.`,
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
          'A META ID / URL csak üres, 1–9 számjegyű ID, vagy http:// / https:// URL lehet.',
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
        message: `A tanult jelszint (${(station.learnedGainTenthsDb / 10).toFixed(1)} dB) kívül esik a tartományon (-15.0 .. +6.0 dB).`,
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
      message: `A lista legfeljebb ${MAX_STATIONS} állomást tartalmazhat (jelenleg: ${stations.length}).`,
    });
  }
  const favCount = countUniqueFavorites(stations);
  if (favCount > MAX_FAVORITES) {
    issues.push({
      row: -1,
      field: 'favorite',
      severity: 'error',
      code: 'too_many_favorites',
      message: `Legfeljebb ${MAX_FAVORITES} egyedi kedvenc állomás engedélyezett (jelenleg: ${favCount}).`,
    });
  }
  stations.forEach((station, idx) => {
    issues.push(...validateStation(idx, station));
  });
  return issues;
}
