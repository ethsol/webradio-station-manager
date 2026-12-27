import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import type {
  Language,
  LogoColorMode,
  LogoSourceKind,
  LogoStationResult,
  MetaCandidate,
  MetaStationResult,
  RadioMode,
  SyncJobSnapshot,
} from './types';

const LANGUAGE_STORAGE_KEY = 'wsm_language';

export interface LanguageOption {
  code: Language;
  shortLabel: string;
  label: string;
}

export const LANGUAGE_OPTIONS: LanguageOption[] = [
  { code: 'hu', shortLabel: 'HU', label: 'Magyar' },
  { code: 'en', shortLabel: 'EN', label: 'English' },
];

export function LanguageFlag({ code }: { code: Language }) {
  if (code === 'hu') {
    return (
      <svg
        className="lang-flag"
        viewBox="0 0 24 16"
        width="18"
        height="12"
        aria-hidden="true"
      >
        <rect width="24" height="5.34" y="0" fill="#CE2939" />
        <rect width="24" height="5.34" y="5.33" fill="#FFFFFF" />
        <rect width="24" height="5.34" y="10.66" fill="#477050" />
      </svg>
    );
  }
  return (
    <svg
      className="lang-flag"
      viewBox="0 0 24 16"
      width="18"
      height="12"
      aria-hidden="true"
    >
      <rect width="24" height="16" fill="#012169" />
      <path d="M0 0L24 16M24 0L0 16" stroke="#FFFFFF" strokeWidth="3.2" />
      <path d="M0 0L24 16M24 0L0 16" stroke="#C8102E" strokeWidth="1.6" />
      <path d="M12 0V16M0 8H24" stroke="#FFFFFF" strokeWidth="5" />
      <path d="M12 0V16M0 8H24" stroke="#C8102E" strokeWidth="3" />
    </svg>
  );
}

export function LanguageDropdown({
  value,
  onChange,
  ariaLabel,
}: {
  value: Language;
  onChange: (lang: Language) => void;
  ariaLabel: string;
}) {
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (e: MouseEvent) => {
      if (wrapRef.current && !wrapRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    window.addEventListener('mousedown', onPointerDown);
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('mousedown', onPointerDown);
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [open]);

  const current = LANGUAGE_OPTIONS.find((o) => o.code === value) ?? LANGUAGE_OPTIONS[0];

  return (
    <div className="lang-dropdown" ref={wrapRef}>
      <button
        type="button"
        className="lang-dropdown-btn"
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <LanguageFlag code={current.code} />
        <span>{current.shortLabel}</span>
        <span className="lang-caret" aria-hidden="true">
          ▾
        </span>
      </button>
      {open && (
        <ul className="lang-menu" role="listbox" aria-label={ariaLabel}>
          {LANGUAGE_OPTIONS.map((opt) => {
            const active = opt.code === value;
            return (
              <li key={opt.code} role="option" aria-selected={active}>
                <button
                  type="button"
                  className={`lang-option ${active ? 'lang-option-active' : ''}`}
                  onClick={() => {
                    onChange(opt.code);
                    setOpen(false);
                  }}
                >
                  <LanguageFlag code={opt.code} />
                  <span>{opt.label}</span>
                  <span className="lang-code muted">{opt.shortLabel}</span>
                </button>
              </li>
            );
          })}
        </ul>
      )}
    </div>
  );
}

export function loadStoredLanguage(): Language {
  try {
    const raw = window.localStorage.getItem(LANGUAGE_STORAGE_KEY);
    if (raw === 'en' || raw === 'hu') return raw;
  } catch {
    // ignore storage restrictions
  }
  return 'hu';
}

export function storeLanguage(lang: Language): void {
  try {
    window.localStorage.setItem(LANGUAGE_STORAGE_KEY, lang);
  } catch {
    // ignore storage restrictions
  }
}

export function formatErrorWithLabel(
  lang: Language,
  huLabel: string,
  enLabel: string,
  err: unknown,
  fallbackEn: string
): string {
  const detail = err instanceof Error ? err.message : fallbackEn;
  const label = lang === 'hu' ? huLabel : enLabel;
  return `${label}: ${detail}`;
}

export const RADIO_MODE_LABELS: Record<Language, Record<RadioMode, string>> = {
  hu: {
    local: 'Helyi tesztfájl',
    fusionbeat: 'FusionBeat rádió',
    yobbradio: 'YobbRádió',
  },
  en: {
    local: 'Local test file',
    fusionbeat: 'FusionBeat radio',
    yobbradio: 'YobbRadio',
  },
};

export const LOGO_COLOR_LABELS: Record<Language, Record<LogoColorMode, string>> = {
  hu: {
    palette16: 'Indexelt PNG – 16 szín (4-bit)',
    palette64: 'Indexelt PNG – 64 szín (6-bit)',
    palette128: 'Indexelt PNG – 128 szín (7-bit)',
    palette256: 'Indexelt PNG – 256 szín (8-bit, ajánlott)',
    rgba32: 'Truecolor PNG – 32-bit RGBA (átlátszó)',
    rgb24: 'Truecolor PNG – 24-bit RGB (háttérrel)',
  },
  en: {
    palette16: 'Indexed PNG - 16 colors (4-bit)',
    palette64: 'Indexed PNG - 64 colors (6-bit)',
    palette128: 'Indexed PNG - 128 colors (7-bit)',
    palette256: 'Indexed PNG - 256 colors (8-bit, recommended)',
    rgba32: 'Truecolor PNG - 32-bit RGBA (transparent)',
    rgb24: 'Truecolor PNG - 24-bit RGB (opaque)',
  },
};

export const LOGO_SOURCE_LABELS: Record<Language, Record<LogoSourceKind, string>> = {
  hu: {
    radio_browser: 'Radio Browser',
    tunein: 'TuneIn',
    myonlineradio: 'MyOnlineRadio',
    image_search: 'Képkereső',
    html_meta: 'Weboldal',
    origin_icon: 'Hoszt ikon',
    manual_url: 'Kézi URL',
    upload: 'Feltöltés',
  },
  en: {
    radio_browser: 'Radio Browser',
    tunein: 'TuneIn',
    myonlineradio: 'MyOnlineRadio',
    image_search: 'Image search',
    html_meta: 'Website',
    origin_icon: 'Host icon',
    manual_url: 'Manual URL',
    upload: 'Upload',
  },
};

// --- Structured backend message translators (non-error informational text) ---
// Real errors (API/network/validation/download errors) remain verbatim in English.

const META_TEXT_HU: Record<string, (params?: Record<string, string>) => string> = {
  stream_unreachable: () => 'A stream nem érhető el.',
  stream_unreachable_both: () => 'A stream egyik mintavételkor sem volt elérhető.',
  embedded_single_sample: () =>
    'Beágyazott cím érkezett (1 minta). Hagyd üresen a MetaSource mezőt, ha számváltáskor frissül.',
  embedded_missing: () => 'A stream nem küldött beágyazott dalcímet.',
  embedded_verified: () => 'Igazolt, változó beágyazott dalcím. A MetaSource mezőt hagyd üresen!',
  embedded_same_title: () =>
    'A két mintában ugyanaz a cím szerepelt (lehet, hogy ugyanaz a szám szól, vagy beragadt).',
  embedded_one_sample: () => 'Csak az egyik mintavétel adott értékelhető dalcímet.',
  embedded_missing_both: () => 'Egyik mintavétel sem adott dalcímet.',
  suspicious_matches_station: () => 'A szöveg megegyezik az állomás nevével.',
  suspicious_too_short: () => 'Túl rövid vagy hiányos dalcím.',
  suspicious_incomplete: () => 'Hiányos dalcím (hiányzó előadó vagy cím).',
  suspicious_url: () => 'URL-t vagy domaint tartalmazó szöveg.',
  suspicious_ad_or_jingle: () => 'Reklámnak, szignálnak vagy helyőrző szövegnek tűnik.',
  suspicious_station_slogan: () => 'Csak az állomásnevet vagy szlogent tartalmazza.',
  icecast_json_compatible: () => 'Icecast status-json.xsl (FusionBeat kompatibilis)',
  icecast_json_too_large: (p) =>
    `Icecast JSON (${p?.sizeKB ?? '?'} KB > 24 KB firmware limit)`,
  icecast_html_note: () =>
    'HTML státuszoldal találat (a firmware közvetlenül a status-json.xsl formátumot részesíti előnyben).',
  shoutcast_json_note: () =>
    'Shoutcast JSON találat (ellenőrizd a firmware kompatibilitást).',
  shoutcast_7html_note: () =>
    'Shoutcast 7.html találat (a firmware közvetlenül az Icecast status-json.xsl formátumot támogatja).',
  rb_alt_exact: () => 'Radio Browser alternatíva (pontos névegyezés) található.',
  rb_alt_verify: () => 'Radio Browser alternatív stream található (ellenőrizd a műsort).',
  rb_alt_embedded_icy: () =>
    'Az alternatív stream beágyazott metaadatot küld (URL csere után a MetaSource üresen hagyható).',
  rb_alt_embedded_ogg: () =>
    'Az alternatív Ogg stream beágyazott tageket küld (URL csere után a MetaSource üresen hagyható).',
};

const META_LABEL_HU: Record<string, string> = {
  icecast_json_exact: 'Icecast JSON (pontos mount)',
  icecast_xsl_html: 'Icecast status.xsl (HTML)',
  shoutcast_json: 'Shoutcast stats?json=1',
  shoutcast_7html: 'Shoutcast 7.html',
  rb_alt: 'Radio Browser alternatíva',
  rb_alt_exact: 'Radio Browser (pontos névegyezés)',
};

export function translateMetaCandidateLabel(lang: Language, cand: MetaCandidate): string {
  if (lang === 'en') return cand.label;
  if (cand.labelCode && META_LABEL_HU[cand.labelCode]) {
    return META_LABEL_HU[cand.labelCode];
  }
  if (cand.labelCode === 'rb_alt_plus_status' || cand.labelCode === 'rb_alt_exact_plus_status') {
    const prefix =
      cand.labelCode === 'rb_alt_exact_plus_status'
        ? 'Radio Browser (pontos név) + '
        : 'Radio Browser alternatíva + ';
    const idx = cand.label.indexOf(' + ');
    if (idx >= 0) {
      const rest = cand.label.slice(idx + 3);
      return prefix + rest.replace('(exact mount)', '(pontos mount)');
    }
  }
  return cand.label;
}

export function formatMetaCandidateOption(lang: Language, cand: MetaCandidate): string {
  const label = translateMetaCandidateLabel(lang, cand);
  const metaParts: string[] = [];
  if (cand.countryCode?.trim()) {
    metaParts.push(cand.countryCode.trim().toUpperCase());
  }
  if (cand.bitrate && cand.bitrate > 0) {
    metaParts.push(`${cand.bitrate}k`);
  }
  const tag = metaParts.length > 0 ? ` [${metaParts.join(' · ')}]` : '';
  const title = cand.title ? ` — ${cand.title}` : '';
  return `${label}${tag}${title}`;
}

export function translateMetaCandidateNote(lang: Language, cand: MetaCandidate): string {
  if (lang === 'hu' && cand.noteCode && META_TEXT_HU[cand.noteCode]) {
    return META_TEXT_HU[cand.noteCode](cand.noteParams);
  }
  return cand.note ?? '';
}

export function translateMetaResultMessage(lang: Language, res: MetaStationResult): string {
  if (lang === 'hu') {
    let base = '';
    if (res.messageCode && META_TEXT_HU[res.messageCode]) {
      base = META_TEXT_HU[res.messageCode](res.messageParams);
    } else if (res.message) {
      base = res.message;
    }
    if (res.messageParams?.protected === '1') {
      const prot = 'Meglévő META ID/URL védett (külső keresés kihagyva).';
      return base ? `${base} ${prot}` : prot;
    }
    if (base) return base;
  }
  return res.message || res.error || '';
}

const LOGO_TEXT_HU: Record<string, (params?: Record<string, string>) => string> = {
  logo_empty_name: () => 'Üres állomásnév – kihagyva.',
  logo_already_exists: () => 'Már rendelkezik logóval.',
  logo_no_candidates: () =>
    'Nem található logójelölt (sem Radio Browser, sem MyOnlineRadio, sem képkereső/weboldal ikon).',
  logo_checking_candidates: (p) =>
    `${p?.count ?? '?'} jelölt vizsgálva, mentés előkészítése…`,
  logo_saved: (p) =>
    `${p?.label ?? 'Logó'} → ${p?.filename ?? ''} (${p?.width ?? '?'}×${p?.height ?? '?'}, ${p?.bytes ?? '?'} B)`,
  logo_shared_fallback: (p) =>
    `Több állomásnál ugyanaz a fallback kép szerepelt (${p?.names ?? ''}) – nem írtuk felül automatikusan, válassz kézzel a logóra kattintva.`,
  // Keep embedded error detail verbatim in English!
  logo_specific_failed_generic_remains: (p) =>
    `Állomásspecifikus jelölt sikertelen (${p?.error ?? 'error'}); csak általános fallback maradt (${p?.label ?? ''}) – kattints a logóra a választáshoz.`,
  logo_generic_fallback: (p) =>
    `Csak általános/gyenge fallback jelölt található (${p?.label ?? ''}) – kattints a logóra a jóváhagyáshoz vagy más kép választásához.`,
  logo_candidates_unusable: (p) =>
    `${p?.count ?? '?'} jelölt vizsgálva, egyik sem volt használható: ${p?.error ?? ''}`,
  logo_download_unusable: () => 'Nem sikerült használható képet letölteni.',
};

export function translateLogoResultMessage(lang: Language, res: LogoStationResult): string {
  if (lang === 'hu' && res.messageCode && LOGO_TEXT_HU[res.messageCode]) {
    return LOGO_TEXT_HU[res.messageCode](res.messageParams);
  }
  return res.message || res.error || '';
}

export function translateSyncJobMessage(lang: Language, snap: SyncJobSnapshot): string {
  // Always keep real failure errors verbatim in English (with optional short HU label handled by caller).
  if (snap.phase === 'failed') {
    return snap.error || snap.message;
  }
  if (lang === 'en') {
    return snap.message;
  }
  if (snap.phase === 'completed' && snap.result) {
    const r = snap.result;
    if (snap.operation === 'read') {
      return `Beolvasva: ${r.stationCount} állomás, ${r.logoCount} logó (${r.downloaded} letöltve, ${r.skipped} naprakész).`;
    }
    return `Feltöltve: ${r.stationCount} állomás, ${r.uploaded} új/módosított logó, ${r.deleted} törölve, ${r.skipped} változatlan.`;
  }
  const progressSuffix = snap.total > 0 ? ` (${snap.current}/${snap.total})` : '';
  const fn = snap.params?.filename ?? '';
  switch (snap.step) {
    case 'start':
      return 'Előkészítés...';
    case 'player':
      return 'Rádió állapot lekérdezése...';
    case 'playlist':
      return 'Állomáslista letöltése (V3 + gain)...';
    case 'list':
      return 'Logólista és tárhely lekérdezése...';
    case 'map':
      return 'map.csv letöltése...';
    case 'logo-up-to-date':
      return `Logó naprakész: ${fn}${progressSuffix}`;
    case 'logos':
      return `Logó letöltése: ${fn}${progressSuffix}`;
    case 'commit':
      return 'Mentés a helyi munkaterületre...';
    case 'validate':
      return 'Előzetes ellenőrzés (lista, kedvencek, méret)...';
    case 'check-storage':
      return 'Rádió LittleFS tárhely ellenőrzése...';
    case 'delete':
      return `Árva logó törlése: ${fn}${progressSuffix}`;
    case 'upload-logo':
      return `Logó feltöltése: ${fn}${progressSuffix}`;
    case 'upload-map':
      return 'map.csv feltöltése (logók újratöltésének indítása)...';
    case 'upload-playlist':
      return `Állomáslista feltöltése (${snap.params?.count ?? '?'} állomás)...`;
    case 'done':
      return snap.operation === 'read' ? 'Beolvasás kész.' : 'Feltöltés kész.';
    default:
      return snap.message;
  }
}

interface I18nContextValue {
  lang: Language;
  setLang: (lang: Language) => void;
  tr: (hu: string, en: string) => string;
}

const I18nContext = createContext<I18nContextValue | null>(null);

export function I18nProvider({
  initialLang,
  onLanguageChange,
  children,
}: {
  initialLang?: Language;
  onLanguageChange?: (lang: Language) => void;
  children: ReactNode;
}) {
  const [lang, setLangState] = useState<Language>(initialLang ?? loadStoredLanguage);

  useEffect(() => {
    document.documentElement.lang = lang;
    document.title = 'WebRadio Station Manager';
  }, [lang]);

  const setLang = useCallback(
    (next: Language) => {
      setLangState(next);
      storeLanguage(next);
      onLanguageChange?.(next);
    },
    [onLanguageChange]
  );

  const tr = useCallback((hu: string, en: string) => (lang === 'hu' ? hu : en), [lang]);

  const value = useMemo<I18nContextValue>(() => ({ lang, setLang, tr }), [lang, setLang, tr]);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n(): I18nContextValue {
  const ctx = useContext(I18nContext);
  if (!ctx) {
    throw new Error('useI18n must be used within I18nProvider');
  }
  return ctx;
}
