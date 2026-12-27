import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
} from 'react';
import {
  ApiError,
  cancelLogoJob,
  deleteStationLogo,
  exportPlaylist,
  fetchCurrentLogoJob,
  fetchHealth,
  fetchLogoMap,
  fetchLogoOptions,
  fetchRadioStatus,
  fetchRadioStations,
  fetchSettings,
  importPlaylistFile,
  logoFileUrl,
  logoJobEventsUrl,
  mergePlaylistFile,
  saveSettings,
  startLogoJob,
  startRadioRead,
  startRadioWrite,
  syncJobEventsUrl,
  testRadioConnection,
  writeRadioStations,
} from './api';
import {
  formatErrorWithLabel,
  I18nProvider,
  LanguageDropdown,
  LOGO_SOURCE_LABELS,
  RADIO_MODE_LABELS,
  translateLogoResultMessage,
  translateSyncJobMessage,
  useI18n,
} from './i18n';
import {
  DEFAULT_LOGO_OPTIONS,
  EQUALIZER_GENRES,
  normalizeLogoKey,
  normalizeRadioMode,
  type HealthResponse,
  type Language,
  type LogoFileInfo,
  type LogoJobSnapshot,
  type LogoLimits,
  type LogoMapEntry,
  type LogoOptions,
  type MergeStrategy,
  type MetaApplyChange,
  type MetaStationInput,
  type RadioMode,
  type RadioStatus,
  type Station,
  type StationField,
  type SyncJobSnapshot,
  type ValidationIssue,
} from './types';
import { AboutModal } from './AboutModal';
import { AddStationModal } from './AddStationModal';
import { LogoOptionsModal } from './LogoOptionsModal';
import { MetaManagerPanel } from './MetaManagerPanel';
import { MyOnlineRadioModal } from './MyOnlineRadioModal';
import { StationLogoModal } from './StationLogoModal';
import {
  countUniqueFavorites,
  MAX_FAVORITES,
  MAX_NAME_BYTES,
  MAX_URL_BYTES,
  validateStations,
} from './validation';

const MAX_HISTORY = 100;

interface StationRow extends Station {
  id: string;
}

interface Notice {
  kind: 'info' | 'success' | 'warning' | 'error';
  text: string;
}

let nextRowSeq = 1;
function makeRow(station: Station): StationRow {
  const row: StationRow = {
    id: `row-${nextRowSeq++}`,
    name: station.name ?? '',
    url: station.url ?? '',
    favorite: Boolean(station.favorite),
    genre: station.genre ?? '',
    metaSource: station.metaSource ?? '',
  };
  if (typeof station.learnedGainTenthsDb === 'number') {
    row.learnedGainTenthsDb = station.learnedGainTenthsDb;
  }
  if (Array.isArray(station.extraFields) && station.extraFields.length > 0) {
    row.extraFields = [...station.extraFields];
  }
  return row;
}

function stripRows(rows: StationRow[]): Station[] {
  return rows.map(({ name, url, favorite, genre, metaSource, learnedGainTenthsDb, extraFields }) => {
    const st: Station = {
      name,
      url,
      favorite,
      genre,
      metaSource,
    };
    if (typeof learnedGainTenthsDb === 'number') {
      st.learnedGainTenthsDb = learnedGainTenthsDb;
    }
    if (Array.isArray(extraFields) && extraFields.length > 0) {
      st.extraFields = [...extraFields];
    }
    return st;
  });
}

function formatGainDb(tenthsDb: number): string {
  const db = tenthsDb / 10;
  return `${db >= 0 ? '+' : ''}${db.toFixed(1)} dB`;
}

function formatUptime(seconds: number, lang: Language): string {
  const s = Math.max(0, Math.floor(seconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (lang === 'en') {
    if (h > 0) return `${h}h ${m}m ${rem}s`;
    if (m > 0) return `${m}m ${rem}s`;
    return `${rem}s`;
  }
  if (h > 0) return `${h}ó ${m}p ${rem}mp`;
  if (m > 0) return `${m}p ${rem}mp`;
  return `${rem}mp`;
}

function loadLegacyRadioMode(): RadioMode {
  try {
    return normalizeRadioMode(window.localStorage.getItem('wsm_radio_mode') ?? window.localStorage.getItem('radioMode'));
  } catch {
    return 'local';
  }
}

function storeRadioMode(mode: RadioMode): void {
  try {
    window.localStorage.setItem('wsm_radio_mode', mode);
  } catch {
    // ignore storage restrictions
  }
}

function formatBytes(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(2)} MiB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  return `${bytes} B`;
}

function isSyncJobSnapshot(value: unknown): value is SyncJobSnapshot {
  return Boolean(value && typeof value === 'object' && 'id' in value && 'phase' in value);
}

export function App() {
  return (
    <I18nProvider>
      <AppInner />
    </I18nProvider>
  );
}

function AppInner() {
  const { lang, setLang, tr } = useI18n();
  const langRef = useRef<Language>(lang);
  useEffect(() => {
    langRef.current = lang;
  }, [lang]);

  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [radioStatus, setRadioStatus] = useState<RadioStatus | null>(null);
  const [radioMode, setRadioMode] = useState<RadioMode>(loadLegacyRadioMode);
  const [yobbRadioEnabled, setYobbRadioEnabled] = useState(false);
  const [radioIp, setRadioIp] = useState('');
  const [savedRadioIp, setSavedRadioIp] = useState('');
  const [testingConn, setTestingConn] = useState(false);
  const [syncJob, setSyncJob] = useState<SyncJobSnapshot | null>(null);
  const [lastSyncedAt, setLastSyncedAt] = useState<Date | null>(null);
  const syncEventSourceRef = useRef<EventSource | null>(null);

  // History stacks for Undo / Redo
  const [past, setPast] = useState<StationRow[][]>([]);
  const [rows, setRows] = useState<StationRow[]>([]);
  const [future, setFuture] = useState<StationRow[][]>([]);

  const [selectedIds, setSelectedIds] = useState<Set<string>>(() => new Set());
  const [mergeStrategy, setMergeStrategy] = useState<MergeStrategy>('skip');
  const [serverIssues, setServerIssues] = useState<ValidationIssue[]>([]);

  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<Notice | null>(null);
  const [dirty, setDirty] = useState(false);
  const [lastLoaded, setLastLoaded] = useState<Date | null>(null);

  const [addModalOpen, setAddModalOpen] = useState(false);
  const [aboutModalOpen, setAboutModalOpen] = useState(false);
  const [morModal, setMorModal] = useState<{
    open: boolean;
    initialQuery: string;
    targetLabel?: string;
    onSelectId?: (id: string, stationName: string) => void;
  }>({ open: false, initialQuery: '' });

  // Logo management state
  const [logoOptions, setLogoOptions] = useState<LogoOptions>(DEFAULT_LOGO_OPTIONS);
  const [logoLimits, setLogoLimits] = useState<LogoLimits | null>(null);
  const [logoEntries, setLogoEntries] = useState<LogoMapEntry[]>([]);
  const [logoFiles, setLogoFiles] = useState<LogoFileInfo[]>([]);
  const [logoRevision, setLogoRevision] = useState(1);
  const [logoOptionsOpen, setLogoOptionsOpen] = useState(false);
  const [stationLogoModal, setStationLogoModal] = useState<{
    open: boolean;
    stationName: string;
    streamUrl: string;
    metaSource?: string;
    filename?: string;
    size?: number;
    initialCandidates?: LogoJobSnapshot['results'][number]['candidates'];
  }>({ open: false, stationName: '', streamUrl: '' });
  const [logoJob, setLogoJob] = useState<LogoJobSnapshot | null>(null);
  const [logoJobExpanded, setLogoJobExpanded] = useState(true);
  const [forceRead, setForceRead] = useState(false);
  const logoEventSourceRef = useRef<EventSource | null>(null);

  const openInputRef = useRef<HTMLInputElement>(null);
  const mergeInputRef = useRef<HTMLInputElement>(null);
  const rowRefs = useRef<Map<string, HTMLTableRowElement>>(new Map());

  // Apply a change while recording the previous state in the Undo stack.
  const commitRows = useCallback(
    (updater: StationRow[] | ((prev: StationRow[]) => StationRow[])) => {
      setRows((prev) => {
        const next = typeof updater === 'function' ? updater(prev) : updater;
        if (next === prev) return prev;
        setPast((p) => {
          const updated = [...p, prev];
          return updated.length > MAX_HISTORY
            ? updated.slice(updated.length - MAX_HISTORY)
            : updated;
        });
        setFuture([]);
        return next;
      });
      setDirty(true);
    },
    []
  );

  const handleUndo = useCallback(() => {
    setPast((prevPast) => {
      if (prevPast.length === 0) return prevPast;
      const previous = prevPast[prevPast.length - 1];
      setRows((current) => {
        setFuture((prevFuture) => [current, ...prevFuture].slice(0, MAX_HISTORY));
        return previous;
      });
      setDirty(true);
      setNotice({ kind: 'info', text: langRef.current === 'hu' ? 'Visszavonva.' : 'Undone.' });
      return prevPast.slice(0, -1);
    });
  }, []);

  const handleRedo = useCallback(() => {
    setFuture((prevFuture) => {
      if (prevFuture.length === 0) return prevFuture;
      const next = prevFuture[0];
      setRows((current) => {
        setPast((prevPast) => [...prevPast, current].slice(-MAX_HISTORY));
        return next;
      });
      setDirty(true);
      setNotice({ kind: 'info', text: langRef.current === 'hu' ? 'Újra végrehajtva.' : 'Redone.' });
      return prevFuture.slice(1);
    });
  }, []);

  // Keyboard shortcuts for Undo / Redo when focus is outside text inputs.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const isEditingText =
        target instanceof HTMLInputElement &&
        (target.type === 'text' || target.type === 'url' || target.type === 'search');
      if (isEditingText) return;

      const mod = e.ctrlKey || e.metaKey;
      if (!mod) return;
      const key = e.key.toLowerCase();
      if (key === 'z' && !e.shiftKey) {
        if (past.length > 0) {
          e.preventDefault();
          handleUndo();
        }
      } else if ((key === 'z' && e.shiftKey) || key === 'y') {
        if (future.length > 0) {
          e.preventDefault();
          handleRedo();
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [future.length, handleRedo, handleUndo, past.length]);

  const refreshLogos = useCallback(async () => {
    try {
      const [mapRes, optsRes] = await Promise.all([fetchLogoMap(), fetchLogoOptions()]);
      setLogoEntries(mapRes.entries ?? []);
      setLogoFiles(mapRes.files ?? []);
      setLogoOptions(optsRes.options);
      setLogoLimits(optsRes.limits);
      setLogoRevision((r) => r + 1);
    } catch {
      // Non-fatal: keep existing logo cache if backend briefly fails.
    }
  }, []);

  const connectLogoJobStream = useCallback(
    (jobId: string) => {
      if (logoEventSourceRef.current) {
        logoEventSourceRef.current.close();
        logoEventSourceRef.current = null;
      }
      const es = new EventSource(logoJobEventsUrl(jobId));
      logoEventSourceRef.current = es;
      es.addEventListener('snapshot', (ev) => {
        try {
          const snap = JSON.parse((ev as MessageEvent).data) as LogoJobSnapshot;
          setLogoJob(snap);
          if (
            snap.phase === 'completed' ||
            snap.phase === 'cancelled' ||
            snap.phase === 'failed'
          ) {
            es.close();
            logoEventSourceRef.current = null;
            void refreshLogos();
            void fetchRadioStatus().then(setRadioStatus).catch(() => {});
          }
        } catch {
          // Ignore malformed event.
        }
      });
      es.onerror = () => {
        es.close();
        logoEventSourceRef.current = null;
      };
    },
    [refreshLogos]
  );

  useEffect(() => {
    return () => {
      logoEventSourceRef.current?.close();
      logoEventSourceRef.current = null;
      syncEventSourceRef.current?.close();
      syncEventSourceRef.current = null;
    };
  }, []);

  const loadStaging = useCallback(async (recordHistory = false, showNotice = false) => {
    setLoading(true);
    try {
      const [h, settingsRes, s, list, logoMapRes, logoOptsRes, currentJobRes] = await Promise.all([
        fetchHealth(),
        fetchSettings().catch(() => null),
        fetchRadioStatus(),
        fetchRadioStations(),
        fetchLogoMap().catch(() => ({ entries: [], files: [], count: 0 })),
        fetchLogoOptions().catch(() => null),
        fetchCurrentLogoJob().catch(() => ({ job: null })),
      ]);
      const loadedRows = (list.stations ?? []).map(makeRow);
      setHealth(h);
      const yrEnabled = Boolean(settingsRes?.yobbradioEnabled ?? h.yobbradioEnabled);
      setYobbRadioEnabled(yrEnabled);
      if (settingsRes) {
        let mode = normalizeRadioMode(settingsRes.radioMode);
        if (mode === 'yobbradio' && !yrEnabled) {
          mode = 'local';
        }
        setRadioMode(mode);
        storeRadioMode(mode);
        setRadioIp(settingsRes.radioIp ?? '');
        setSavedRadioIp(settingsRes.radioIp ?? '');
        if (settingsRes.language === 'en' || settingsRes.language === 'hu') {
          let hasLocalLang = false;
          try {
            hasLocalLang = Boolean(window.localStorage.getItem('wsm_language'));
          } catch {
            // ignore
          }
          if (!hasLocalLang) {
            setLang(settingsRes.language);
          }
        }
        if (settingsRes.lastSyncedAt) {
          setLastSyncedAt(new Date(settingsRes.lastSyncedAt));
        }
        if (settingsRes.lastStatus && mode === 'fusionbeat') {
          setRadioStatus(settingsRes.lastStatus);
        } else {
          setRadioStatus(s);
        }
        if (settingsRes.syncJob) {
          setSyncJob(settingsRes.syncJob);
        }
      } else {
        setRadioStatus(s);
      }
      setLogoEntries(logoMapRes.entries ?? []);
      setLogoFiles(logoMapRes.files ?? []);
      setLogoRevision((r) => r + 1);
      if (logoOptsRes) {
        setLogoOptions(logoOptsRes.options);
        setLogoLimits(logoOptsRes.limits);
      }
      if (currentJobRes.job) {
        setLogoJob(currentJobRes.job);
        if (currentJobRes.job.phase === 'queued' || currentJobRes.job.phase === 'running') {
          connectLogoJobStream(currentJobRes.job.id);
        }
      }
      if (recordHistory) {
        setRows((prev) => {
          setPast((p) => [...p, prev].slice(-MAX_HISTORY));
          setFuture([]);
          return loadedRows;
        });
      } else {
        setRows(loadedRows);
        setPast([]);
        setFuture([]);
      }
      setSelectedIds(new Set());
      setServerIssues([]);
      setDirty(false);
      setLastLoaded(new Date());
      if (showNotice) {
        setNotice({
          kind: 'success',
          text:
            langRef.current === 'hu'
              ? `${loadedRows.length} állomás beolvasva a helyi tesztfájlból.`
              : `Loaded ${loadedRows.length} station(s) from the local test file.`,
        });
      }
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          langRef.current,
          'API hiba',
          'API error',
          err,
          'Unknown error contacting the backend API.'
        ),
      });
    } finally {
      setLoading(false);
    }
  }, [connectLogoJobStream, setLang]);

  const connectSyncJobStream = useCallback(
    (jobId: string, op: 'read' | 'write') => {
      if (syncEventSourceRef.current) {
        syncEventSourceRef.current.close();
        syncEventSourceRef.current = null;
      }
      const es = new EventSource(syncJobEventsUrl(jobId));
      syncEventSourceRef.current = es;
      es.addEventListener('snapshot', (ev) => {
        try {
          const snap = JSON.parse((ev as MessageEvent).data) as SyncJobSnapshot;
          setSyncJob(snap);
          if (snap.phase === 'completed') {
            es.close();
            syncEventSourceRef.current = null;
            setBusy(false);
            setLastSyncedAt(new Date());
            setNotice({
              kind: 'success',
              text: translateSyncJobMessage(langRef.current, snap),
            });
            if (op === 'read') {
              void loadStaging(true, false);
            } else {
              setDirty(false);
              setLastLoaded(new Date());
              void fetchRadioStatus().then(setRadioStatus).catch(() => {});
              void refreshLogos();
            }
          } else if (snap.phase === 'failed') {
            es.close();
            syncEventSourceRef.current = null;
            setBusy(false);
            const rawErr = snap.error || snap.message || 'Radio synchronization failed.';
            setNotice({
              kind: 'error',
              text:
                langRef.current === 'hu'
                  ? `Szinkronizálási hiba: ${rawErr}`
                  : `Sync error: ${rawErr}`,
            });
            void fetchRadioStatus().then(setRadioStatus).catch(() => {});
          }
        } catch {
          // Ignore malformed SSE payload.
        }
      });
      es.onerror = () => {
        es.close();
        syncEventSourceRef.current = null;
        setBusy(false);
      };
    },
    [loadStaging, refreshLogos]
  );

  useEffect(() => {
    void loadStaging(false, false);
  }, [loadStaging]);

  // Reattach SSE stream if page reloaded while an ESP32 sync job was running.
  const reattachedSyncRef = useRef(false);
  useEffect(() => {
    if (reattachedSyncRef.current || !syncJob) return;
    if (syncJob.phase === 'queued' || syncJob.phase === 'running') {
      reattachedSyncRef.current = true;
      setBusy(true);
      connectSyncJobStream(syncJob.id, syncJob.operation);
    }
  }, [connectSyncJobStream, syncJob]);

  const persistSettings = useCallback(
    async (nextMode: RadioMode, nextIp: string, nextLang?: Language): Promise<boolean> => {
      try {
        const saved = await saveSettings(nextMode, nextIp, nextLang ?? langRef.current);
        const mode = normalizeRadioMode(saved.radioMode);
        setRadioMode(mode);
        storeRadioMode(mode);
        setRadioIp(saved.radioIp ?? '');
        setSavedRadioIp(saved.radioIp ?? '');
        if (typeof saved.yobbradioEnabled === 'boolean') {
          setYobbRadioEnabled(saved.yobbradioEnabled);
        }
        if (mode === 'fusionbeat' && saved.lastStatus) {
          setRadioStatus(saved.lastStatus);
        } else {
          void fetchRadioStatus().then(setRadioStatus).catch(() => {});
        }
        return true;
      } catch (err) {
        setNotice({
          kind: 'error',
          text: formatErrorWithLabel(
            langRef.current,
            'Beállítások mentése sikertelen',
            'Failed to save settings',
            err,
            'Failed to save settings.'
          ),
        });
        return false;
      }
    },
    []
  );

  const handleLanguageChange = (nextLang: Language) => {
    setLang(nextLang);
    void persistSettings(radioMode, radioIp, nextLang);
  };

  const handleModeChange = async (nextMode: RadioMode) => {
    const ok = await persistSettings(nextMode, radioIp);
    if (ok) {
      const label = RADIO_MODE_LABELS[lang][nextMode];
      setNotice({
        kind: 'info',
        text:
          nextMode === 'fusionbeat'
            ? tr(
                `Mód átváltva: ${label}. A szerkesztés továbbra is helyben történik, csak Beolvasás/Írás kommunikál a rádióval.`,
                `Mode switched to: ${label}. Editing stays local; only Read/Write communicates with the radio.`
              )
            : tr(`Mód átváltva: ${label}.`, `Mode switched to: ${label}.`),
      });
    }
  };

  const handleTestConnection = async () => {
    const trimmed = radioIp.trim();
    if (!trimmed) {
      setNotice({
        kind: 'warning',
        text: tr(
          'Add meg a rádió IP-címét vagy hosztnevét (pl. 192.168.1.50 vagy fusionbeat.local).',
          'Please enter the radio IP address or hostname (e.g. 192.168.1.50 or fusionbeat.local).'
        ),
      });
      return;
    }
    setTestingConn(true);
    try {
      const ok = await persistSettings(radioMode, trimmed);
      if (!ok) return;
      const status = await testRadioConnection(trimmed);
      setRadioStatus(status);
      const freeText = status.storage
        ? tr(
            `, szabad LittleFS: ${formatBytes(status.storage.freeBytes)}`,
            `, free LittleFS: ${formatBytes(status.storage.freeBytes)}`
          )
        : '';
      const playText = status.playing
        ? tr('Lejátszás', 'Playing')
        : status.paused
          ? tr('Szünet', 'Paused')
          : tr('Megállítva', 'Stopped');
      setNotice({
        kind: 'success',
        text: tr(
          `Kapcsolat OK (${status.target}) · ${playText}${freeText}.`,
          `Connection OK (${status.target}) · ${playText}${freeText}.`
        ),
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Kapcsolódási hiba',
          'Connection error',
          err,
          'Radio is unreachable.'
        ),
      });
    } finally {
      setTestingConn(false);
    }
  };

  const handleReadFromRadio = async () => {
    if (radioMode === 'local') {
      await loadStaging(true, true);
      return;
    }
    if (radioMode === 'yobbradio') {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Beolvasási hiba',
          'Read error',
          new Error('radio backend not yet implemented: YobbRadio PullToStaging is not implemented yet'),
          'YobbRadio backend is not implemented yet.'
        ),
      });
      return;
    }
    if (!radioIp.trim()) {
      setNotice({
        kind: 'warning',
        text: tr(
          'Add meg a rádió IP-címét a beolvasás előtt.',
          'Please enter the radio IP address before reading.'
        ),
      });
      return;
    }
    setBusy(true);
    try {
      const ok = await persistSettings('fusionbeat', radioIp);
      if (!ok) {
        setBusy(false);
        return;
      }
      const res = await startRadioRead(radioIp, forceRead);
      if (isSyncJobSnapshot(res)) {
        setSyncJob(res);
        connectSyncJobStream(res.id, 'read');
      } else {
        await loadStaging(true, true);
        setBusy(false);
      }
    } catch (err) {
      setBusy(false);
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Beolvasási hiba',
          'Read error',
          err,
          'Failed to start reading from radio.'
        ),
      });
    }
  };

  const stations = useMemo(() => stripRows(rows), [rows]);
  const favoriteCount = useMemo(() => countUniqueFavorites(stations), [stations]);
  const clientIssues = useMemo(() => validateStations(stations), [stations]);

  // Combine instant client-side issues with any file-level/parse warnings from the backend.
  const allIssues = useMemo(() => {
    const warnings = serverIssues.filter(
      (it) => it.severity === 'warning' || it.code === 'extra_columns_ignored'
    );
    return [...clientIssues, ...warnings];
  }, [clientIssues, serverIssues]);

  const errorIssues = useMemo(
    () => allIssues.filter((it) => it.severity === 'error'),
    [allIssues]
  );
  const warningIssues = useMemo(
    () => allIssues.filter((it) => it.severity === 'warning'),
    [allIssues]
  );

  const cellIssues = useMemo(() => {
    const map = new Map<string, ValidationIssue[]>();
    for (const issue of allIssues) {
      if (issue.row < 0) continue;
      const key = `${issue.row}:${issue.field}`;
      const list = map.get(key) ?? [];
      list.push(issue);
      map.set(key, list);
    }
    return map;
  }, [allIssues]);

  const fieldError = (rowIdx: number, field: StationField): string | undefined => {
    const list = cellIssues.get(`${rowIdx}:${field}`);
    if (!list || list.length === 0) return undefined;
    return list.map((it) => it.message).join(' ');
  };

  // Selection helpers
  const allSelected = rows.length > 0 && rows.every((r) => selectedIds.has(r.id));
  const selectedCount = useMemo(
    () => rows.filter((r) => selectedIds.has(r.id)).length,
    [rows, selectedIds]
  );

  const toggleSelectAll = () => {
    if (allSelected) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(rows.map((r) => r.id)));
    }
  };

  const toggleSelectRow = (id: string) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  // Row CRUD & reordering
  const handleAddRow = () => {
    const newRow = makeRow({
      name: '',
      url: 'https://',
      favorite: false,
      genre: '',
      metaSource: '',
    });
    commitRows((prev) => [...prev, newRow]);
    setServerIssues([]);
    setNotice({
      kind: 'info',
      text: tr('Új állomássor hozzáadva.', 'New station row added.'),
    });
    window.requestAnimationFrame(() => {
      rowRefs.current.get(newRow.id)?.scrollIntoView({ behavior: 'smooth', block: 'center' });
    });
  };

  const handleAddStations = useCallback(
    (newStations: Station[]) => {
      if (newStations.length === 0) return;
      const created = newStations.map(makeRow);
      setServerIssues([]);
      commitRows((prev) => [...prev, ...created]);
      setNotice({
        kind: 'success',
        text:
          created.length === 1
            ? tr(
                `„${created[0].name || 'Állomás'}” hozzáadva a listához (Undo-val visszavonható).`,
                `"${created[0].name || 'Station'}" added to list (can be undone).`
              )
            : tr(
                `${created.length} állomás hozzáadva a listához (Undo-val visszavonható).`,
                `${created.length} stations added to list (can be undone).`
              ),
      });
      const last = created[created.length - 1];
      window.requestAnimationFrame(() => {
        rowRefs.current.get(last.id)?.scrollIntoView({ behavior: 'smooth', block: 'center' });
      });
    },
    [commitRows]
  );

  const openMyOnlineRadioForRow = useCallback(
    (rowId: string, stationName: string) => {
      setMorModal({
        open: true,
        initialQuery: stationName,
        targetLabel: stationName || rowId,
        onSelectId: (id) => {
          setServerIssues([]);
          commitRows((prev) =>
            prev.map((row) => (row.id === rowId ? { ...row, metaSource: id } : row))
          );
          setNotice({
            kind: 'success',
            text: tr(
              `MyOnlineRadio ID (${id}) beírva a(z) „${stationName || rowId}” sorba (Undo-val visszavonható).`,
              `MyOnlineRadio ID (${id}) set on "${stationName || rowId}" (can be undone).`
            ),
          });
        },
      });
    },
    [commitRows]
  );

  const openStandaloneMyOnlineRadio = useCallback(() => {
    const selectedRows = rows.filter((r) => selectedIds.has(r.id));
    if (selectedRows.length === 1) {
      openMyOnlineRadioForRow(selectedRows[0].id, selectedRows[0].name);
      return;
    }
    setMorModal({
      open: true,
      initialQuery: '',
      targetLabel: undefined,
      onSelectId: undefined,
    });
  }, [openMyOnlineRadioForRow, rows, selectedIds]);

  const existingUrls = useMemo(() => rows.map((r) => r.url), [rows]);

  const handleFieldChange = <K extends keyof Station>(
    id: string,
    field: K,
    value: Station[K]
  ) => {
    setServerIssues([]);
    commitRows((prev) =>
      prev.map((row) => (row.id === id ? { ...row, [field]: value } : row))
    );
  };

  const handleDeleteRow = (id: string) => {
    setServerIssues([]);
    commitRows((prev) => prev.filter((row) => row.id !== id));
    setSelectedIds((prev) => {
      if (!prev.has(id)) return prev;
      const next = new Set(prev);
      next.delete(id);
      return next;
    });
  };

  const handleDeleteSelected = () => {
    if (selectedCount === 0) return;
    setServerIssues([]);
    commitRows((prev) => prev.filter((row) => !selectedIds.has(row.id)));
    setSelectedIds(new Set());
    setNotice({
      kind: 'info',
      text: tr(`${selectedCount} kijelölt sor törölve.`, `Deleted ${selectedCount} selected row(s).`),
    });
  };

  const handleMoveRow = (index: number, delta: -1 | 1) => {
    const target = index + delta;
    if (target < 0 || target >= rows.length) return;
    setServerIssues([]);
    commitRows((prev) => {
      const next = [...prev];
      const [item] = next.splice(index, 1);
      next.splice(target, 0, item);
      return next;
    });
  };

  const handleMoveSelected = (delta: -1 | 1) => {
    if (selectedCount === 0) return;
    setServerIssues([]);
    commitRows((prev) => {
      const next = [...prev];
      if (delta === -1) {
        for (let i = 1; i < next.length; i++) {
          if (selectedIds.has(next[i].id) && !selectedIds.has(next[i - 1].id)) {
            [next[i - 1], next[i]] = [next[i], next[i - 1]];
          }
        }
      } else {
        for (let i = next.length - 2; i >= 0; i--) {
          if (selectedIds.has(next[i].id) && !selectedIds.has(next[i + 1].id)) {
            [next[i], next[i + 1]] = [next[i + 1], next[i]];
          }
        }
      }
      return next;
    });
  };

  // File Open / Merge / Save handlers
  const handleOpenFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;

    setBusy(true);
    try {
      const parsed = await importPlaylistFile(file);
      const importedRows = parsed.stations.map(makeRow);
      commitRows(importedRows);
      setSelectedIds(new Set());
      setServerIssues(parsed.issues ?? []);

      const errCount = (parsed.issues ?? []).filter((i) => i.severity === 'error').length;
      const warnCount = (parsed.issues ?? []).filter((i) => i.severity === 'warning').length;
      if (errCount > 0) {
        setNotice({
          kind: 'warning',
          text: tr(
            `"${file.name}" megnyitva (${parsed.rowCount} sor), de ${errCount} validációs hiba és ${warnCount} figyelmeztetés található.`,
            `Opened "${file.name}" (${parsed.rowCount} rows) with ${errCount} validation error(s) and ${warnCount} warning(s).`
          ),
        });
      } else if (warnCount > 0) {
        setNotice({
          kind: 'warning',
          text: tr(
            `"${file.name}" megnyitva (${parsed.rowCount} sor, ${warnCount} figyelmeztetés).`,
            `Opened "${file.name}" (${parsed.rowCount} rows, ${warnCount} warning(s)).`
          ),
        });
      } else {
        setNotice({
          kind: 'success',
          text: tr(
            `"${file.name}" sikeresen importálva (${parsed.rowCount} állomás).`,
            `Successfully imported "${file.name}" (${parsed.rowCount} station(s)).`
          ),
        });
      }
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Importálási hiba',
          'Import error',
          err,
          'Failed to import playlist file.'
        ),
      });
    } finally {
      setBusy(false);
    }
  };

  const handleMergeFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;

    setBusy(true);
    try {
      const merged = await mergePlaylistFile(stations, file, mergeStrategy);
      const mergedRows = merged.stations.map(makeRow);
      commitRows(mergedRows);
      setSelectedIds(new Set());
      setServerIssues(merged.issues ?? []);

      const errCount = (merged.issues ?? []).filter((i) => i.severity === 'error').length;
      const summary = tr(
        `Összefűzve ("${file.name}"): +${merged.added} új, ${merged.updated} frissítve, ${merged.skipped} duplikátum kihagyva.`,
        `Merged ("${file.name}"): +${merged.added} added, ${merged.updated} updated, ${merged.skipped} duplicate(s) skipped.`
      );
      setNotice({
        kind: errCount > 0 ? 'warning' : 'success',
        text:
          errCount > 0
            ? `${summary} ${tr(`Figyelem: ${errCount} validációs hiba!`, `Warning: ${errCount} validation error(s)!`)}`
            : summary,
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Összefűzési hiba',
          'Merge error',
          err,
          'Failed to merge playlist file.'
        ),
      });
    } finally {
      setBusy(false);
    }
  };

  const handleSaveExport = async () => {
    setBusy(true);
    try {
      const { blob, filename } = await exportPlaylist(stations, 'fusionbeat_playlist.csv');
      const url = URL.createObjectURL(blob);
      const anchor = document.createElement('a');
      anchor.href = url;
      anchor.download = filename;
      document.body.appendChild(anchor);
      anchor.click();
      anchor.remove();
      URL.revokeObjectURL(url);
      setDirty(false);
      setNotice({
        kind: 'success',
        text: tr(
          `FusionBeat V3 fájl exportálva: ${filename} (${stations.length} állomás).`,
          `Exported FusionBeat V3 file: ${filename} (${stations.length} station(s)).`
        ),
      });
    } catch (err) {
      if (err instanceof ApiError && err.issues) {
        setServerIssues(err.issues);
      }
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Exportálási hiba',
          'Export error',
          err,
          'Export failed.'
        ),
      });
    } finally {
      setBusy(false);
    }
  };

  const handleWriteToRadio = async () => {
    if (radioMode === 'local') {
      setBusy(true);
      try {
        await writeRadioStations(stations);
        const status = await fetchRadioStatus();
        setRadioStatus(status);
        setDirty(false);
        setLastLoaded(new Date());
        setNotice({
          kind: 'success',
          text: tr(
            `${stations.length} állomás mentve a helyi tesztfájlba.`,
            `Saved ${stations.length} station(s) to the local test file.`
          ),
        });
      } catch (err) {
        if (err instanceof ApiError && err.issues) {
          setServerIssues(err.issues);
        }
        setNotice({
          kind: 'error',
          text: formatErrorWithLabel(lang, 'Mentési hiba', 'Save error', err, 'Save failed.'),
        });
      } finally {
        setBusy(false);
      }
      return;
    }

    if (radioMode === 'yobbradio') {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Írási hiba',
          'Write error',
          new Error('radio backend not yet implemented: YobbRadio PushFromStaging is not implemented yet'),
          'YobbRadio backend is not implemented yet.'
        ),
      });
      return;
    }

    if (!radioIp.trim()) {
      setNotice({
        kind: 'warning',
        text: tr(
          'Add meg a rádió IP-címét a feltöltés előtt.',
          'Please enter the radio IP address before uploading.'
        ),
      });
      return;
    }

    setBusy(true);
    try {
      const ok = await persistSettings('fusionbeat', radioIp);
      if (!ok) {
        setBusy(false);
        return;
      }
      const res = await startRadioWrite(stations, radioIp);
      if (isSyncJobSnapshot(res)) {
        setSyncJob(res);
        connectSyncJobStream(res.id, 'write');
      } else {
        setDirty(false);
        setLastLoaded(new Date());
        setBusy(false);
        setNotice({
          kind: 'success',
          text: tr(
            `${stations.length} állomás elküldve a rádióra.`,
            `Sent ${stations.length} station(s) to the radio.`
          ),
        });
      }
    } catch (err) {
      setBusy(false);
      if (err instanceof ApiError && err.issues) {
        setServerIssues(err.issues);
      }
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Rádióra írási hiba',
          'Write to radio error',
          err,
          'Failed to write to radio.'
        ),
      });
    }
  };

  const scrollToIssue = (issue: ValidationIssue) => {
    if (issue.row < 0 || issue.row >= rows.length) return;
    const row = rows[issue.row];
    rowRefs.current.get(row.id)?.scrollIntoView({ behavior: 'smooth', block: 'center' });
  };

  const allMetaInputs = useMemo<MetaStationInput[]>(
    () =>
      rows.map((r, idx) => ({
        rowId: r.id,
        index: idx,
        name: r.name,
        url: r.url,
        metaSource: r.metaSource,
      })),
    [rows]
  );

  const selectedMetaInputs = useMemo<MetaStationInput[]>(
    () => allMetaInputs.filter((st) => selectedIds.has(st.rowId)),
    [allMetaInputs, selectedIds]
  );

  const handleApplyMetaChanges = useCallback(
    (changes: MetaApplyChange[]) => {
      if (changes.length === 0) return;
      let appliedCount = 0;
      setServerIssues([]);
      commitRows((prev) => {
        const next = prev.map((r) => ({ ...r }));
        for (const ch of changes) {
          // Prefer exact rowId match; fall back to index/URL match after page reload.
          let targetIdx = next.findIndex((r) => r.id === ch.rowId);
          if (targetIdx < 0 && ch.index >= 0 && ch.index < next.length) {
            if (next[ch.index].url === ch.currentUrl) {
              targetIdx = ch.index;
            }
          }
          if (targetIdx < 0) {
            targetIdx = next.findIndex((r) => r.url === ch.currentUrl);
          }
          if (targetIdx < 0) continue;

          const row = next[targetIdx];
          let changed = false;
          if (ch.applyUrl && ch.url && ch.url !== row.url) {
            row.url = ch.url;
            changed = true;
          }
          // Existing META ID / URL values are protected; Apply only fills empty ones.
          if (ch.applyMetaSource && ch.metaSource && !row.metaSource) {
            row.metaSource = ch.metaSource;
            changed = true;
          }
          if (changed) appliedCount++;
        }
        return appliedCount > 0 ? next : prev;
      });
      if (appliedCount > 0) {
        setNotice({
          kind: 'success',
          text: tr(
            `${appliedCount} állomás frissítve a META Manager eredményeivel (Undo-val visszavonható).`,
            `Updated ${appliedCount} station(s) from META Manager results (can be undone).`
          ),
        });
      } else {
        setNotice({
          kind: 'warning',
          text: tr(
            'Nem történt módosítás (az állomások megváltoztak vagy védettek).',
            'No changes applied (stations changed or are protected).'
          ),
        });
      }
    },
    [commitRows, tr]
  );

  const handleMetaNotice = useCallback(
    (kind: 'info' | 'success' | 'warning' | 'error', text: string) => {
      setNotice({ kind, text });
    },
    []
  );

  const logoLookup = useMemo(() => {
    const fileMap = new Map<string, LogoFileInfo>();
    for (const f of logoFiles) {
      fileMap.set(f.name.toLowerCase(), f);
    }
    const exactMap = new Map<string, { filename: string; info?: LogoFileInfo }>();
    const lowerMap = new Map<string, { filename: string; info?: LogoFileInfo }>();
    for (const e of logoEntries) {
      const key = normalizeLogoKey(e.stationName);
      if (!key) continue;
      const entry = { filename: e.filename, info: fileMap.get(e.filename.toLowerCase()) };
      if (!exactMap.has(key)) exactMap.set(key, entry);
      if (!lowerMap.has(key.toLowerCase())) lowerMap.set(key.toLowerCase(), entry);
    }
    return (stationName: string) => {
      const key = normalizeLogoKey(stationName);
      if (!key) return undefined;
      return exactMap.get(key) ?? lowerMap.get(key.toLowerCase());
    };
  }, [logoEntries, logoFiles]);

  const logoStats = useMemo(() => {
    let present = 0;
    for (const r of rows) {
      const found = logoLookup(r.name);
      if (found?.info) present++;
    }
    return { present, missing: Math.max(0, rows.length - present) };
  }, [logoLookup, rows]);

  const logoJobRunning = logoJob?.phase === 'queued' || logoJob?.phase === 'running';

  const handleStartLogoSearch = async (scope: 'missing' | 'selected') => {
    const targets =
      scope === 'selected'
        ? rows
            .map((r, idx) => ({
              rowId: r.id,
              index: idx,
              name: r.name,
              url: r.url,
              metaSource: r.metaSource || undefined,
            }))
            .filter((t) => selectedIds.has(t.rowId))
        : rows
            .map((r, idx) => ({
              rowId: r.id,
              index: idx,
              name: r.name,
              url: r.url,
              metaSource: r.metaSource || undefined,
            }))
            .filter((t) => !logoLookup(t.name)?.info);

    if (targets.length === 0) {
      setNotice({
        kind: 'info',
        text:
          scope === 'selected'
            ? tr(
                'Jelölj ki legalább egy állomást a logókereséshez.',
                'Select at least one station to search for logos.'
              )
            : tr(
                'Minden állomás rendelkezik már logóval.',
                'Every station already has a logo.'
              ),
      });
      return;
    }

    try {
      const snap = await startLogoJob({
        scope,
        stations: targets,
        options: logoOptions,
        onlyMissing: scope === 'missing',
      });
      setLogoJob(snap);
      setLogoJobExpanded(true);
      connectLogoJobStream(snap.id);
      setNotice({
        kind: 'info',
        text: tr(
          `Logókeresés elindítva (${targets.length} állomás, ${logoOptions.size}×${logoOptions.size} px / ${logoOptions.colorMode}).`,
          `Logo search started (${targets.length} station(s), ${logoOptions.size}×${logoOptions.size} px / ${logoOptions.colorMode}).`
        ),
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Logókeresési hiba',
          'Logo search error',
          err,
          'Failed to start logo search.'
        ),
      });
    }
  };

  const handleCancelLogoJob = async () => {
    if (!logoJob) return;
    try {
      const snap = await cancelLogoJob(logoJob.id);
      setLogoJob(snap);
      setNotice({
        kind: 'info',
        text: tr('Logókeresés megszakítva.', 'Logo search cancelled.'),
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(lang, 'Megszakítási hiba', 'Cancel error', err, 'Cancel failed.'),
      });
    }
  };

  const handleQuickDeleteLogo = async (stationName: string) => {
    try {
      const res = await deleteStationLogo(stationName);
      await refreshLogos();
      void fetchRadioStatus().then(setRadioStatus).catch(() => {});
      setNotice({
        kind: 'success',
        text: tr(
          `„${stationName}” logó törölve (${res.removedFilename}).`,
          `Deleted logo for "${stationName}" (${res.removedFilename}).`
        ),
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: formatErrorWithLabel(
          lang,
          'Logó törlési hiba',
          'Logo delete error',
          err,
          'Failed to delete logo.'
        ),
      });
    }
  };

  const isHealthy = health?.status === 'ok';
  const syncRunning = syncJob?.phase === 'queued' || syncJob?.phase === 'running';
  const storageFree = radioStatus?.storage?.freeBytes;
  const storageLow =
    radioMode === 'fusionbeat' &&
    typeof storageFree === 'number' &&
    storageFree < 64 * 1024;
  const playbackLabel =
    radioMode === 'fusionbeat' && radioStatus?.connected
      ? radioStatus.playing
        ? tr('Lejátszás', 'Playing')
        : radioStatus.paused
          ? tr('Szünet', 'Paused')
          : tr('Megállítva', 'Stopped')
      : '—';
  const dateLocale = lang === 'hu' ? 'hu-HU' : 'en-US';

  return (
    <div className="page">
      <header className="header">
        <div>
          <p className="eyebrow">
            {tr('WebRadio Station Manager · FusionBeat kompatibilis', 'WebRadio Station Manager · FusionBeat compatible')}
          </p>
          <h1>WebRadio Station Manager</h1>
        </div>
        <div className="header-actions">
          <LanguageDropdown
            value={lang}
            onChange={handleLanguageChange}
            ariaLabel={tr('Nyelv kiválasztása', 'Language selector')}
          />
          <div className="radio-mode-bar" role="group" aria-label={tr('Rádió kapcsolat mód', 'Radio connection mode')}>
            <select
              className="select"
              aria-label={tr('Működési mód', 'Operating mode')}
              value={radioMode}
              onChange={(e) => void handleModeChange(e.target.value as RadioMode)}
              disabled={busy || syncRunning}
            >
              <option value="local">{RADIO_MODE_LABELS[lang].local}</option>
              <option value="fusionbeat">{RADIO_MODE_LABELS[lang].fusionbeat}</option>
              {yobbRadioEnabled && (
                <option value="yobbradio">{RADIO_MODE_LABELS[lang].yobbradio}</option>
              )}
            </select>
            {radioMode === 'fusionbeat' && (
              <>
                <input
                  type="text"
                  className="radio-ip-input mono"
                  value={radioIp}
                  onChange={(e) => setRadioIp(e.target.value)}
                  onBlur={() => {
                    if (radioIp.trim() !== savedRadioIp) {
                      void persistSettings(radioMode, radioIp);
                    }
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      void handleTestConnection();
                    }
                  }}
                  placeholder={tr('pl. 192.168.1.50', 'e.g. 192.168.1.50')}
                  aria-label={tr('Radio IP vagy hosztnév', 'Radio IP or hostname')}
                  disabled={busy || syncRunning}
                />
                <button
                  type="button"
                  className="btn"
                  onClick={() => void handleTestConnection()}
                  disabled={testingConn || busy || syncRunning}
                >
                  {testingConn
                    ? tr('Teszt...', 'Testing...')
                    : tr('Kapcsolat tesztelése', 'Test connection')}
                </button>
              </>
            )}
          </div>
          <span className={`pill ${isHealthy ? 'pill-ok' : 'pill-warn'}`}>
            {loading && !health
              ? tr('Csatlakozás...', 'Connecting...')
              : isHealthy
                ? 'Backend OK'
                : tr('Hiba', 'Error')}
          </span>
          {dirty && (
            <span
              className="pill pill-dirty"
              title={tr(
                'Helyben módosított, még nem szinkronizált állapot',
                'Modified locally, not yet synced'
              )}
            >
              {tr('Nem szinkronizált', 'Unsynced')}
            </span>
          )}
          {radioMode === 'fusionbeat' && (
            <label
              className="force-read-toggle muted small"
              title={tr(
                'Minden logó újra letöltése a rádióról méret-/hash-cache kihagyásával',
                'Re-download all logos from the radio, bypassing the size/hash cache'
              )}
            >
              <input
                type="checkbox"
                checked={forceRead}
                onChange={(e) => setForceRead(e.target.checked)}
                disabled={loading || busy || syncRunning}
              />
              {tr('Teljes újraolvasás', 'Force re-read')}
            </label>
          )}
          <button
            type="button"
            className="btn"
            onClick={() => void handleReadFromRadio()}
            disabled={loading || busy || syncRunning}
          >
            {loading
              ? tr('Beolvasás...', 'Reading...')
              : tr('Beolvasás rádióból', 'Read from radio')}
          </button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleWriteToRadio()}
            disabled={loading || busy || syncRunning || errorIssues.length > 0}
            title={
              errorIssues.length > 0
                ? tr(
                    'Javítsd a validációs hibákat (pl. max. 96 kedvenc) az írás előtt.',
                    'Fix validation errors (e.g. max 96 favorites) before writing.'
                  )
                : radioMode === 'fusionbeat'
                  ? tr(
                      'Helyi lista és logók szinkronizálása a FusionBeat rádióra',
                      'Sync local list and logos to the FusionBeat radio'
                    )
                  : tr(
                      'Lista mentése a helyi tesztfájlba',
                      'Save list to the local test file'
                    )
            }
          >
            {tr('Írás rádióra', 'Write to radio')}
          </button>
        </div>
      </header>

      {syncJob && (syncRunning || syncJob.phase === 'completed' || syncJob.phase === 'failed') && (
        <div
          className={`sync-progress-panel sync-${syncJob.phase}`}
          role="status"
          aria-live="polite"
        >
          <div className="sync-progress-header">
            <strong>
              {syncJob.operation === 'read'
                ? tr('Beolvasás rádióból', 'Read from radio')
                : tr('Írás rádióra', 'Write to radio')}
              :{' '}
              {syncJob.phase === 'running' || syncJob.phase === 'queued'
                ? tr('Folyamatban…', 'In progress…')
                : syncJob.phase === 'completed'
                  ? tr('Kész', 'Completed')
                  : tr('Hiba', 'Failed')}
            </strong>
            <span className="muted small">
              {syncJob.percent}% · {translateSyncJobMessage(lang, syncJob)}
            </span>
            {!syncRunning && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setSyncJob(null)}
              >
                {tr('Bezárás', 'Close')}
              </button>
            )}
          </div>
          <div className="progress-track">
            <div
              className="progress-fill"
              style={{ width: `${Math.max(0, Math.min(100, syncJob.percent))}%` }}
            />
          </div>
        </div>
      )}

      {notice && (
        <div className={`alert alert-${notice.kind}`} role="status">
          <span>{notice.text}</span>
          <button
            type="button"
            className="alert-close"
            onClick={() => setNotice(null)}
            aria-label={tr('Üzenet bezárása', 'Dismiss message')}
          >
            ×
          </button>
        </div>
      )}

      <section className="grid" aria-label={tr('Rendszerállapot', 'System status')}>
        <article className="card">
          <span className="card-label">API / Health</span>
          <strong className="card-value">{health ? health.status.toUpperCase() : '—'}</strong>
          <span className="card-meta">
            {tr('Verzió', 'Version')}: {health?.version ?? '—'} · Uptime:{' '}
            {health ? formatUptime(health.uptimeSeconds, lang) : '—'}
          </span>
        </article>

        <article className="card">
          <span className="card-label">
            {tr('Rádió', 'Radio')} ({RADIO_MODE_LABELS[lang][radioMode]})
          </span>
          <strong className="card-value">
            {radioMode === 'fusionbeat'
              ? radioStatus?.connected
                ? playbackLabel
                : tr('Nincs kapcsolat', 'Disconnected')
              : radioMode === 'yobbradio'
                ? tr('Előkészítve (stub)', 'Stub')
                : tr('Helyi staging', 'Local staging')}
          </strong>
          <span className="card-meta">
            {radioMode === 'fusionbeat' ? (
              <>
                {radioStatus?.stationName ? `${radioStatus.stationName} · ` : ''}
                {dirty
                  ? tr('Módosítva (szinkronizálatlan)', 'Modified (unsynced)')
                  : lastSyncedAt
                    ? tr(
                        `Szinkronban: ${lastSyncedAt.toLocaleTimeString(dateLocale)}`,
                        `Synced: ${lastSyncedAt.toLocaleTimeString(dateLocale)}`
                      )
                    : tr('Nincs még szinkronizálva', 'Not synced yet')}
              </>
            ) : (
              tr(
                `Helyi szerkesztés · ${dirty ? 'Nem mentett' : 'Mentve'}`,
                `Local editing · ${dirty ? 'Unsaved' : 'Saved'}`
              )
            )}
          </span>
        </article>

        <article className="card">
          <span className="card-label">{tr('Állomások / Kedvencek', 'Stations / Favorites')}</span>
          <strong className="card-value">
            {rows.length}{' '}
            <span className="card-sub">
              / {MAX_FAVORITES} {tr('kedv.', 'fav.')} ({favoriteCount})
            </span>
          </strong>
          <span className={`card-meta ${favoriteCount > MAX_FAVORITES ? 'text-danger' : ''}`}>
            {errorIssues.length > 0
              ? tr(
                  `${errorIssues.length} validációs hiba`,
                  `${errorIssues.length} validation error(s)`
                )
              : warningIssues.length > 0
                ? tr(
                    `Érvényes (${warningIssues.length} figyelmeztetés)`,
                    `Valid (${warningIssues.length} warning(s))`
                  )
                : tr('Érvényes V3 (5+1 opcio.)', 'Valid V3 (5+1 opt.)')}
          </span>
        </article>

        <article className="card">
          <span className="card-label">
            {radioMode === 'fusionbeat' && radioStatus?.storage
              ? tr('LittleFS tárhely & Logók', 'LittleFS storage & Logos')
              : tr('Logók (PNG / map.csv)', 'Logos (PNG / map.csv)')}
          </span>
          <strong className="card-value">
            {radioMode === 'fusionbeat' && radioStatus?.storage
              ? `${formatBytes(radioStatus.storage.freeBytes)} ${tr('szabad', 'free')}`
              : `${logoStats.present} / ${rows.length}`}
          </strong>
          <span className={`card-meta ${storageLow ? 'text-danger' : ''}`}>
            {radioMode === 'fusionbeat' && radioStatus?.storage
              ? `${tr('Összesen', 'Total')}: ${formatBytes(radioStatus.storage.totalBytes)} · ${tr('Logók', 'Logos')}: ${logoStats.present}/${rows.length}${storageLow ? tr(' · Alacsony (<64 KiB tartalék)!', ' · Low (<64 KiB reserve)!') : ''}`
              : logoStats.missing > 0
                ? `${logoStats.missing} ${tr('hiányzik', 'missing')} · ${logoOptions.size}px ${logoOptions.colorMode}`
                : `${tr('Teljes', 'Complete')} · ${logoOptions.size}px ${logoOptions.colorMode}`}
          </span>
        </article>
      </section>

      <section className="panel" aria-label={tr('FusionBeat V3 állomáslista szerkesztő', 'FusionBeat V3 station list editor')}>
        <div className="panel-header">
          <div>
            <h2>{tr('FusionBeat V3 állomáslista', 'FusionBeat V3 station list')}</h2>
            <p className="muted">
              {tr('Oszlopok:', 'Columns:')} <code>{tr('Név', 'Name')}</code> · <code>URL</code> ·{' '}
              <code>{tr('Kedvenc (0/1)', 'Favorite (0/1)')}</code> ·{' '}
              <code>{tr('Műfaj (EQ)', 'Genre (EQ)')}</code> · <code>META ID / URL</code> ·{' '}
              <code>[Gain dB]</code>{' '}
              {tr('(opcionális, csak olvasható passthrough)', '(optional, read-only passthrough)')}
              {lastLoaded &&
                ` · ${tr('Szinkronizálva', 'Loaded')}: ${lastLoaded.toLocaleTimeString(dateLocale)}`}
            </p>
          </div>
        </div>

        <div className="toolbar">
          <div className="toolbar-group">
            <input
              ref={openInputRef}
              type="file"
              accept=".csv,.tsv,.txt"
              hidden
              onChange={(e) => void handleOpenFileChange(e)}
            />
            <input
              ref={mergeInputRef}
              type="file"
              accept=".csv,.tsv,.txt"
              hidden
              onChange={(e) => void handleMergeFileChange(e)}
            />
            <button
              type="button"
              className="btn"
              onClick={() => openInputRef.current?.click()}
              disabled={busy}
            >
              {tr('Megnyitás', 'Open')}
            </button>
            <div className="merge-control">
              <select
                className="select"
                aria-label={tr('Duplikáció-kezelés összefűzéskor', 'Duplicate handling during merge')}
                value={mergeStrategy}
                onChange={(e) => setMergeStrategy(e.target.value as MergeStrategy)}
                disabled={busy}
              >
                <option value="skip">{tr('Duplikátum: Kihagyás', 'Duplicate: Skip')}</option>
                <option value="fill">{tr('Duplikátum: Üresek kitöltése', 'Duplicate: Fill empty')}</option>
                <option value="replace">{tr('Duplikátum: Felülírás', 'Duplicate: Replace')}</option>
              </select>
              <button
                type="button"
                className="btn"
                onClick={() => mergeInputRef.current?.click()}
                disabled={busy}
              >
                {tr('Összefűzés', 'Merge')}
              </button>
            </div>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void handleSaveExport()}
              disabled={busy || errorIssues.length > 0}
              title={
                errorIssues.length > 0
                  ? tr(
                      'A mentéshez előbb javítsd a validációs hibákat.',
                      'Fix validation errors before saving.'
                    )
                  : tr('Letöltés FusionBeat V3 TSV fájlként', 'Download as FusionBeat V3 TSV file')
              }
            >
              {tr('Mentés (Export)', 'Save (Export)')}
            </button>
          </div>

          <div className="toolbar-group">
            <button
              type="button"
              className="btn"
              onClick={handleUndo}
              disabled={past.length === 0 || busy}
              title={tr('Visszavonás (Ctrl+Z)', 'Undo (Ctrl+Z)')}
            >
              Undo ({past.length})
            </button>
            <button
              type="button"
              className="btn"
              onClick={handleRedo}
              disabled={future.length === 0 || busy}
              title={tr('Újra (Ctrl+Y / Ctrl+Shift+Z)', 'Redo (Ctrl+Y / Ctrl+Shift+Z)')}
            >
              Redo ({future.length})
            </button>
          </div>
        </div>

        <div className="toolbar toolbar-secondary">
          <div className="toolbar-group">
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => setAddModalOpen(true)}
              disabled={busy}
            >
              {tr('+ Állomás hozzáadása', '+ Add station')}
            </button>
            <button
              type="button"
              className="btn"
              onClick={openStandaloneMyOnlineRadio}
              disabled={busy}
              title={tr('Önálló MyOnlineRadio numerikus ID kereső', 'Standalone MyOnlineRadio numeric ID lookup')}
            >
              {tr('MyOnlineRadio ID kereső', 'MyOnlineRadio ID lookup')}
            </button>
            <button type="button" className="btn" onClick={handleAddRow} disabled={busy}>
              {tr('+ Üres sor', '+ Blank row')}
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => handleMoveSelected(-1)}
              disabled={selectedCount === 0 || busy}
            >
              {tr('↑ Kijelöltek fel', '↑ Move up')}
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => handleMoveSelected(1)}
              disabled={selectedCount === 0 || busy}
            >
              {tr('↓ Kijelöltek le', '↓ Move down')}
            </button>
            <button
              type="button"
              className="btn btn-danger"
              onClick={handleDeleteSelected}
              disabled={selectedCount === 0 || busy}
            >
              {tr(`Kijelöltek törlése (${selectedCount})`, `Delete selected (${selectedCount})`)}
            </button>
          </div>
          <span className="muted small">
            {tr('Összesen', 'Total')}: {rows.length} / 512 · {tr('Kedvencek', 'Favorites')}:{' '}
            <strong className={favoriteCount > MAX_FAVORITES ? 'text-danger' : ''}>
              {favoriteCount} / {MAX_FAVORITES}
            </strong>{' '}
            · {tr('Kijelölve', 'Selected')}: {selectedCount}
          </span>
        </div>

        <div className="toolbar toolbar-logo" aria-label={tr('LOGO eszköztár', 'LOGO toolbar')}>
          <div className="toolbar-group">
            <span className="logo-toolbar-title">LOGO</span>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              onClick={() => void handleStartLogoSearch('missing')}
              disabled={logoJobRunning || logoStats.missing === 0}
              title={tr(
                'Minden hiányzó állomáslogó keresése (Radio Browser + weboldal ikonok)',
                'Find logos for all stations missing one (Radio Browser + website icons)'
              )}
            >
              {tr(`Hiányzó logók keresése (${logoStats.missing})`, `Find all missing (${logoStats.missing})`)}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void handleStartLogoSearch('selected')}
              disabled={logoJobRunning || selectedCount === 0}
              title={tr('Logó keresése a kijelölt állomásokhoz', 'Find logos for selected stations')}
            >
              {tr(`Kijelöltek keresése (${selectedCount})`, `Find selected (${selectedCount})`)}
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => setLogoOptionsOpen(true)}
            >
              Logo options ({logoOptions.size}px · {logoOptions.colorMode})
            </button>
            {logoJobRunning && (
              <button
                type="button"
                className="btn btn-sm btn-danger"
                onClick={() => void handleCancelLogoJob()}
              >
                {tr('Megszakítás', 'Cancel')}
              </button>
            )}
          </div>
          <span className="muted small">
            {tr('Megvan', 'Present')}: {logoStats.present} · {tr('Hiányzik', 'Missing')}: {logoStats.missing}
          </span>
        </div>

        {logoJob && (
          <div className="logo-job-panel" role="status">
            <div className="logo-job-header">
              <div className="logo-job-summary">
                <strong>
                  {tr('Logókeresés', 'Logo search')} (
                  {logoJob.scope === 'missing'
                    ? tr('Hiányzók', 'Missing')
                    : tr('Kijelöltek', 'Selected')}
                  ):{' '}
                  {logoJob.phase === 'running' || logoJob.phase === 'queued'
                    ? tr('Folyamatban…', 'Running…')
                    : logoJob.phase === 'cancelled'
                      ? tr('Megszakítva', 'Cancelled')
                      : tr('Kész', 'Completed')}
                </strong>
                <span className="muted small">
                  {logoJob.done}/{logoJob.total} · {tr('Mentve', 'Saved')}:{' '}
                  <strong>{logoJob.saved}</strong> · {tr('Javaslat', 'Suggested')}:{' '}
                  <strong>{logoJob.suggested ?? 0}</strong> · {tr('Kihagyva', 'Skipped')}:{' '}
                  {logoJob.skipped} · {tr('Nincs találat', 'Not found')}: {logoJob.notFound} ·{' '}
                  {tr('Hiba', 'Failed')}: {logoJob.failed}
                </span>
              </div>
              <div className="toolbar-group">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => setLogoJobExpanded((v) => !v)}
                >
                  {logoJobExpanded
                    ? tr('Részletek elrejtése', 'Hide details')
                    : tr('Részletek', 'Details')}
                </button>
                {!logoJobRunning && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setLogoJob(null)}
                  >
                    {tr('Bezárás', 'Close')}
                  </button>
                )}
              </div>
            </div>
            <div className="progress-track">
              <div
                className="progress-fill"
                style={{
                  width: `${logoJob.total > 0 ? Math.round((logoJob.done / logoJob.total) * 100) : 0}%`,
                }}
              />
            </div>
            {logoJobExpanded && logoJob.results.length > 0 && (
              <ul className="logo-job-results">
                {logoJob.results.map((r, idx) => (
                  <li key={`${r.rowId ?? idx}-${r.name}`} className={`logo-job-row status-${r.status}`}>
                    <span className="logo-job-name">{r.name || tr('(névtelen)', '(unnamed)')}</span>
                    <span className={`badge badge-logo-${r.status}`}>
                      {r.status === 'saved'
                        ? tr('Mentve', 'Saved')
                        : r.status === 'suggested'
                          ? tr('Javaslat', 'Suggested')
                          : r.status === 'skipped'
                            ? tr('Kihagyva', 'Skipped')
                            : r.status === 'not_found'
                              ? tr('Nincs találat', 'Not found')
                              : r.status === 'failed'
                                ? tr('Hiba', 'Failed')
                                : tr('Folyamatban', 'Running')}
                    </span>
                    <span
                      className="muted small logo-job-msg"
                      title={translateLogoResultMessage(lang, r)}
                    >
                      {translateLogoResultMessage(lang, r)}
                    </span>
                    {(r.status === 'suggested' || r.status === 'not_found' || r.status === 'failed') &&
                      r.candidates &&
                      r.candidates.length > 0 && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => {
                            const matchingRow = rows.find((row) => row.id === r.rowId) ?? rows[r.index];
                            const info = logoLookup(r.name);
                            setStationLogoModal({
                              open: true,
                              stationName: r.name,
                              streamUrl: r.url,
                              metaSource: matchingRow?.metaSource || undefined,
                              filename: info?.info ? info.filename : undefined,
                              size: info?.info?.size,
                              initialCandidates: r.candidates,
                            });
                          }}
                        >
                          {tr(`Kiválasztás (${r.candidates.length})`, `Choose (${r.candidates.length})`)}
                        </button>
                      )}
                    {r.attempts && r.attempts.length > 0 && (
                      <details className="logo-attempts-details">
                        <summary className="muted small">
                          {tr(
                            `Próba részletek (${r.attempts.length})`,
                            `Attempt details (${r.attempts.length})`
                          )}
                        </summary>
                        <ul className="logo-attempts-list">
                          {r.attempts.map((a, aIdx) => (
                            <li key={`${a.url}-${aIdx}`} className="mono small">
                              <span className="pill pill-source">
                                {LOGO_SOURCE_LABELS[lang][a.source] ?? a.source}
                              </span>{' '}
                              <span>{a.finalHost || a.url}</span>
                              {a.statusCode ? <span> · HTTP {a.statusCode}</span> : null}
                              <span> · {a.stage}</span>
                              <span className="muted"> — {a.error}</span>
                            </li>
                          ))}
                        </ul>
                      </details>
                    )}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}

        {allIssues.length > 0 && (
          <div
            className={`issues-panel ${errorIssues.length > 0 ? 'issues-error' : 'issues-warn'}`}
            role="alert"
          >
            <strong>
              {errorIssues.length > 0
                ? tr(
                    `${errorIssues.length} validációs hiba`,
                    `${errorIssues.length} validation error(s)`
                  )
                : tr(
                    `${warningIssues.length} figyelmeztetés`,
                    `${warningIssues.length} warning(s)`
                  )}
              {errorIssues.length > 0 && warningIssues.length > 0
                ? tr(
                    ` · ${warningIssues.length} figyelmeztetés`,
                    ` · ${warningIssues.length} warning(s)`
                  )
                : ''}
              :
            </strong>
            <ul className="issues-list">
              {allIssues.slice(0, 12).map((issue, idx) => (
                <li key={`${issue.row}-${issue.field}-${issue.code}-${idx}`}>
                  {issue.row >= 0 ? (
                    <button
                      type="button"
                      className="issue-link"
                      onClick={() => scrollToIssue(issue)}
                    >
                      {tr(
                        `${issue.row + 1}. sor (${issue.field}):`,
                        `Row ${issue.row + 1} (${issue.field}):`
                      )}
                    </button>
                  ) : (
                    <span className="issue-tag">{tr('Fájl:', 'File:')}</span>
                  )}{' '}
                  <span>{issue.message}</span>
                </li>
              ))}
              {allIssues.length > 12 && (
                <li className="muted small">
                  {tr(
                    `…és további ${allIssues.length - 12} bejegyzés.`,
                    `…and ${allIssues.length - 12} more issue(s).`
                  )}
                </li>
              )}
            </ul>
          </div>
        )}

        {rows.length === 0 ? (
          <p className="empty">
            {tr(
              'A lista jelenleg üres. Kattints a „+ Állomás hozzáadása” gombra vagy nyiss meg egy FusionBeat V3 fájlt a „Megnyitás” gombbal.',
              'The list is currently empty. Click "+ Add station" or open a FusionBeat V3 file using "Open".'
            )}
          </p>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th className="col-check">
                    <input
                      type="checkbox"
                      checked={allSelected}
                      onChange={toggleSelectAll}
                      aria-label={tr('Összes sor kijelölése', 'Select all rows')}
                    />
                  </th>
                  <th className="col-idx">#</th>
                  <th className="col-logo">{tr('Logó', 'Logo')}</th>
                  <th className="col-name">{tr('Név', 'Name')}</th>
                  <th className="col-url">Stream URL</th>
                  <th className="col-fav">{tr('Kedv.', 'Fav.')}</th>
                  <th className="col-genre">{tr('Műfaj (EQ)', 'Genre (EQ)')}</th>
                  <th className="col-meta">META ID / URL</th>
                  <th className="col-actions">{tr('Műveletek', 'Actions')}</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row, idx) => {
                  const nameErr = fieldError(idx, 'name');
                  const urlErr = fieldError(idx, 'url');
                  const genreErr = fieldError(idx, 'genre');
                  const metaErr = fieldError(idx, 'metaSource');
                  const hasRowError = Boolean(nameErr || urlErr || genreErr || metaErr);
                  const genreIsKnown = EQUALIZER_GENRES.some(
                    (g) => g.toLowerCase() === row.genre.toLowerCase()
                  );
                  const isSelected = selectedIds.has(row.id);
                  const logoInfo = logoLookup(row.name);
                  const hasLogo = Boolean(logoInfo?.info);

                  return (
                    <tr
                      key={row.id}
                      ref={(el) => {
                        if (el) rowRefs.current.set(row.id, el);
                        else rowRefs.current.delete(row.id);
                      }}
                      className={`${isSelected ? 'row-selected' : ''} ${hasRowError ? 'row-invalid' : ''}`}
                    >
                      <td className="col-check">
                        <input
                          type="checkbox"
                          checked={isSelected}
                          onChange={() => toggleSelectRow(row.id)}
                          aria-label={tr(
                            `${idx + 1}. sor kijelölése`,
                            `Select row ${idx + 1}`
                          )}
                        />
                      </td>
                      <td className="col-idx mono">{idx + 1}</td>
                      <td className="col-logo">
                        <div className="logo-cell">
                          <button
                            type="button"
                            className={`logo-thumb-btn ${hasLogo ? '' : 'logo-thumb-missing'}`}
                            onClick={() =>
                              setStationLogoModal({
                                open: true,
                                stationName: row.name,
                                streamUrl: row.url,
                                metaSource: row.metaSource || undefined,
                                filename: hasLogo ? logoInfo?.filename : undefined,
                                size: logoInfo?.info?.size,
                              })
                            }
                            title={
                              hasLogo
                                ? tr(
                                    `${logoInfo?.filename} (${logoInfo?.info?.size} B) – kattints a cseréhez`,
                                    `${logoInfo?.filename} (${logoInfo?.info?.size} B) - click to replace`
                                  )
                                : tr(
                                    'Hiányzó logó – kattints a feltöltéshez vagy kereséshez',
                                    'Missing logo - click to upload or search'
                                  )
                            }
                          >
                            {hasLogo && logoInfo ? (
                              <img
                                src={logoFileUrl(logoInfo.filename, logoRevision)}
                                alt=""
                                className="logo-thumb-img"
                              />
                            ) : (
                              <span className="logo-missing-label">
                                {tr('Hiányzik', 'Missing')}
                              </span>
                            )}
                          </button>
                          {hasLogo && (
                            <button
                              type="button"
                              className="icon-btn icon-btn-danger logo-mini-del"
                              title={tr('Logó törlése', 'Delete logo')}
                              aria-label={tr(
                                `${row.name} logójának törlése`,
                                `Delete logo for ${row.name}`
                              )}
                              onClick={() => void handleQuickDeleteLogo(row.name)}
                            >
                              ×
                            </button>
                          )}
                        </div>
                      </td>
                      <td>
                        <input
                          type="text"
                          className={`cell-input ${nameErr ? 'input-invalid' : ''}`}
                          value={row.name}
                          onChange={(e) => handleFieldChange(row.id, 'name', e.target.value)}
                          placeholder={tr('Állomás neve', 'Station name')}
                          maxLength={MAX_NAME_BYTES * 2}
                          title={nameErr || tr('Állomás neve (max. 95 bájt)', 'Station name (max 95 bytes)')}
                        />
                        {row.learnedGainTenthsDb !== undefined && (
                          <span
                            className="gain-badge mono"
                            title={tr(
                              'Firmware által tanult jelszint (6. oszlop, exportáláskor változatlanul megmarad)',
                              'Firmware learned gain (6th column, preserved unchanged on export)'
                            )}
                          >
                            Gain: {formatGainDb(row.learnedGainTenthsDb)}
                          </span>
                        )}
                        {nameErr && <div className="field-error">{nameErr}</div>}
                      </td>
                      <td>
                        <input
                          type="text"
                          className={`cell-input mono ${urlErr ? 'input-invalid' : ''}`}
                          value={row.url}
                          onChange={(e) => handleFieldChange(row.id, 'url', e.target.value)}
                          placeholder="https://example.org/stream.mp3"
                          title={urlErr || tr(`Stream URL (max. ${MAX_URL_BYTES} ASCII karakter)`, `Stream URL (max ${MAX_URL_BYTES} ASCII characters)`)}
                        />
                        {urlErr && <div className="field-error">{urlErr}</div>}
                      </td>
                      <td className="col-fav">
                        <button
                          type="button"
                          className={`fav-btn ${row.favorite ? 'fav-active' : ''}`}
                          onClick={() => handleFieldChange(row.id, 'favorite', !row.favorite)}
                          aria-pressed={row.favorite}
                          aria-label={
                            row.favorite
                              ? tr('Kedvenc eltávolítása', 'Remove from favorites')
                              : tr('Kedvencnek jelölés', 'Mark as favorite')
                          }
                          title={
                            row.favorite
                              ? tr('Kedvenc (1)', 'Favorite (1)')
                              : tr('Nem kedvenc (0)', 'Not favorite (0)')
                          }
                        >
                          {row.favorite ? '★' : '☆'}
                        </button>
                      </td>
                      <td>
                        <select
                          className={`cell-input ${genreErr ? 'input-invalid' : ''}`}
                          value={row.genre}
                          onChange={(e) => handleFieldChange(row.id, 'genre', e.target.value)}
                          title={genreErr || tr('EQ műfaj profil', 'EQ genre profile')}
                        >
                          <option value="">{tr('(üres)', '(empty)')}</option>
                          {!genreIsKnown && row.genre !== '' && (
                            <option value={row.genre}>
                              {row.genre} {tr('(érvénytelen)', '(invalid)')}
                            </option>
                          )}
                          {EQUALIZER_GENRES.filter((g) => g !== '').map((genre) => (
                            <option key={genre} value={genre}>
                              {genre}
                            </option>
                          ))}
                        </select>
                        {genreErr && <div className="field-error">{genreErr}</div>}
                      </td>
                      <td>
                        <div className="meta-input-group">
                          <input
                            type="text"
                            className={`cell-input mono ${metaErr ? 'input-invalid' : ''}`}
                            value={row.metaSource}
                            onChange={(e) =>
                              handleFieldChange(row.id, 'metaSource', e.target.value)
                            }
                            placeholder={tr(
                              'Üres / 198 / https://.../status-json.xsl',
                              'Empty / 198 / https://.../status-json.xsl'
                            )}
                            title={
                              metaErr ||
                              tr(
                                'Üres: beágyazott ICY/Ogg · 1–9 számjegy: MyOnlineRadio ID · http(s) URL (max. 255 ASCII, %20, # és credentials nélkül)',
                                'Empty: embedded ICY/Ogg · 1-9 digits: MyOnlineRadio ID · http(s) URL (max 255 ASCII, %20, no # or credentials)'
                              )
                            }
                          />
                          <button
                            type="button"
                            className="icon-btn mor-cell-btn"
                            onClick={() => openMyOnlineRadioForRow(row.id, row.name)}
                            title={tr('MyOnlineRadio ID keresése', 'Look up MyOnlineRadio ID')}
                            aria-label={tr('MyOnlineRadio ID keresése', 'Look up MyOnlineRadio ID')}
                          >
                            ID
                          </button>
                        </div>
                        {metaErr && <div className="field-error">{metaErr}</div>}
                      </td>
                      <td className="col-actions">
                        <div className="row-actions">
                          <button
                            type="button"
                            className="icon-btn"
                            onClick={() => handleMoveRow(idx, -1)}
                            disabled={idx === 0}
                            title={tr('Feljebb mozgatás', 'Move up')}
                            aria-label={tr('Feljebb mozgatás', 'Move up')}
                          >
                            ↑
                          </button>
                          <button
                            type="button"
                            className="icon-btn"
                            onClick={() => handleMoveRow(idx, 1)}
                            disabled={idx === rows.length - 1}
                            title={tr('Lejjebb mozgatás', 'Move down')}
                            aria-label={tr('Lejjebb mozgatás', 'Move down')}
                          >
                            ↓
                          </button>
                          <button
                            type="button"
                            className="icon-btn icon-btn-danger"
                            onClick={() => handleDeleteRow(row.id)}
                            title={tr('Sor törlése', 'Delete row')}
                            aria-label={tr('Sor törlése', 'Delete row')}
                          >
                            ✕
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <MetaManagerPanel
        allStations={allMetaInputs}
        selectedStations={selectedMetaInputs}
        onApply={handleApplyMetaChanges}
        onNotice={handleMetaNotice}
        onOpenMyOnlineRadio={openMyOnlineRadioForRow}
      />

      <AddStationModal
        open={addModalOpen}
        existingUrls={existingUrls}
        onClose={() => setAddModalOpen(false)}
        onAddStations={handleAddStations}
        onOpenMyOnlineRadio={(initialQuery, onPick) =>
          setMorModal({
            open: true,
            initialQuery,
            targetLabel: initialQuery || tr('Manuális állomás', 'Manual station'),
            onSelectId: (id) => onPick(id),
          })
        }
      />

      <MyOnlineRadioModal
        open={morModal.open}
        initialQuery={morModal.initialQuery}
        targetLabel={morModal.targetLabel}
        onClose={() => setMorModal((prev) => ({ ...prev, open: false }))}
        onSelectId={morModal.onSelectId}
      />

      <LogoOptionsModal
        open={logoOptionsOpen}
        initialOptions={logoOptions}
        limits={logoLimits}
        onClose={() => setLogoOptionsOpen(false)}
        onSaved={(opts) => {
          setLogoOptions(opts);
          setNotice({
            kind: 'success',
            text: tr(
              `Logo options mentve: ${opts.size}×${opts.size} px, ${opts.fit}, ${opts.colorMode}.`,
              `Logo options saved: ${opts.size}×${opts.size} px, ${opts.fit}, ${opts.colorMode}.`
            ),
          });
        }}
      />

      <StationLogoModal
        open={stationLogoModal.open}
        stationName={stationLogoModal.stationName}
        streamUrl={stationLogoModal.streamUrl}
        metaSource={stationLogoModal.metaSource}
        currentFilename={stationLogoModal.filename}
        currentSize={stationLogoModal.size}
        initialCandidates={stationLogoModal.initialCandidates}
        logoRevision={logoRevision}
        options={logoOptions}
        onClose={() => setStationLogoModal((prev) => ({ ...prev, open: false }))}
        onChanged={(msg) => {
          setNotice({ kind: 'success', text: msg });
          void refreshLogos();
          void fetchRadioStatus().then(setRadioStatus).catch(() => {});
        }}
      />

      <AboutModal
        open={aboutModalOpen}
        version={health?.version}
        onClose={() => setAboutModalOpen(false)}
      />

      <footer className="footer">
        <span className="footer-text">
          {tr(
            'WebRadio Station Manager · Helyi tesztfájl + FusionBeat ESP32-S3 szinkronizálás (V3 + gain passthrough, META Manager, logókereső/konverter).',
            'WebRadio Station Manager · Local test file + FusionBeat ESP32-S3 sync (V3 + gain passthrough, META Manager, logo finder/converter).'
          )}
        </span>
        <div className="footer-actions">
          {health?.version && (
            <span className="footer-version mono">v{health.version}</span>
          )}
          <button
            type="button"
            className="btn-link"
            onClick={() => setAboutModalOpen(true)}
          >
            {tr('Névjegy', 'About')}
          </button>
        </div>
      </footer>
    </div>
  );
}
