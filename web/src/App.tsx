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
  importPlaylistFile,
  logoFileUrl,
  logoJobEventsUrl,
  mergePlaylistFile,
  startLogoJob,
  writeRadioStations,
} from './api';
import {
  DEFAULT_LOGO_OPTIONS,
  EQUALIZER_GENRES,
  normalizeLogoKey,
  type HealthResponse,
  type LogoFileInfo,
  type LogoJobSnapshot,
  type LogoLimits,
  type LogoMapEntry,
  type LogoOptions,
  type MergeStrategy,
  type MetaApplyChange,
  type MetaStationInput,
  type RadioStatus,
  type Station,
  type StationField,
  type ValidationIssue,
} from './types';
import { AddStationModal } from './AddStationModal';
import { LogoOptionsModal } from './LogoOptionsModal';
import { MetaManagerPanel } from './MetaManagerPanel';
import { MyOnlineRadioModal } from './MyOnlineRadioModal';
import { StationLogoModal } from './StationLogoModal';
import { MAX_NAME_BYTES, MAX_URL_BYTES, validateStations } from './validation';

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
  return row;
}

function stripRows(rows: StationRow[]): Station[] {
  return rows.map(({ name, url, favorite, genre, metaSource, learnedGainTenthsDb }) => {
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
    return st;
  });
}

function formatGainDb(tenthsDb: number): string {
  const db = tenthsDb / 10;
  return `${db >= 0 ? '+' : ''}${db.toFixed(1)} dB`;
}

function formatUptime(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) return `${h}ó ${m}p ${rem}mp`;
  if (m > 0) return `${m}p ${rem}mp`;
  return `${rem}mp`;
}

export function App() {
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [radioStatus, setRadioStatus] = useState<RadioStatus | null>(null);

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
      setNotice({ kind: 'info', text: 'Visszavonva.' });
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
      setNotice({ kind: 'info', text: 'Újra végrehajtva.' });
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
    };
  }, []);

  const loadFromRadio = useCallback(async (recordHistory = false) => {
    setLoading(true);
    try {
      const [h, s, list, logoMapRes, logoOptsRes, currentJobRes] = await Promise.all([
        fetchHealth(),
        fetchRadioStatus(),
        fetchRadioStations(),
        fetchLogoMap().catch(() => ({ entries: [], files: [], count: 0 })),
        fetchLogoOptions().catch(() => null),
        fetchCurrentLogoJob().catch(() => ({ job: null })),
      ]);
      const loadedRows = (list.stations ?? []).map(makeRow);
      setHealth(h);
      setRadioStatus(s);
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
      if (recordHistory) {
        setNotice({
          kind: 'success',
          text: `${loadedRows.length} állomás beolvasva a rádióból (${s.mode}).`,
        });
      }
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof Error ? err.message : 'Ismeretlen hiba az API elérésekor.',
      });
    } finally {
      setLoading(false);
    }
  }, [connectLogoJobStream]);

  useEffect(() => {
    void loadFromRadio(false);
  }, [loadFromRadio]);

  const stations = useMemo(() => stripRows(rows), [rows]);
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
    setNotice({ kind: 'info', text: 'Új állomássor hozzáadva.' });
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
            ? `„${created[0].name || 'Állomás'}” hozzáadva a listához (Undo-val visszavonható).`
            : `${created.length} állomás hozzáadva a listához (Undo-val visszavonható).`,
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
            text: `MyOnlineRadio ID (${id}) beírva a(z) „${stationName || rowId}” sorba (Undo-val visszavonható).`,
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
    setNotice({ kind: 'info', text: `${selectedCount} kijelölt sor törölve.` });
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
          text: `"${file.name}" megnyitva (${parsed.rowCount} sor), de ${errCount} validációs hiba és ${warnCount} figyelmeztetés található.`,
        });
      } else if (warnCount > 0) {
        setNotice({
          kind: 'warning',
          text: `"${file.name}" megnyitva (${parsed.rowCount} sor, ${warnCount} figyelmeztetés).`,
        });
      } else {
        setNotice({
          kind: 'success',
          text: `"${file.name}" sikeresen importálva (${parsed.rowCount} állomás).`,
        });
      }
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof Error ? err.message : 'Fájl importálása sikertelen.',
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
      const summary = `Összefűzve ("${file.name}"): +${merged.added} új, ${merged.updated} frissítve, ${merged.skipped} duplikátum kihagyva.`;
      setNotice({
        kind: errCount > 0 ? 'warning' : 'success',
        text: errCount > 0 ? `${summary} Figyelem: ${errCount} validációs hiba!` : summary,
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof Error ? err.message : 'Fájl összefűzése sikertelen.',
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
        text: `FusionBeat V3 fájl exportálva: ${filename} (${stations.length} állomás).`,
      });
    } catch (err) {
      if (err instanceof ApiError && err.issues) {
        setServerIssues(err.issues);
      }
      setNotice({
        kind: 'error',
        text:
          err instanceof Error
            ? `Exportálás sikertelen: ${err.message}`
            : 'Exportálás sikertelen.',
      });
    } finally {
      setBusy(false);
    }
  };

  const handleWriteToRadio = async () => {
    setBusy(true);
    try {
      await writeRadioStations(stations);
      const status = await fetchRadioStatus();
      setRadioStatus(status);
      setDirty(false);
      setLastLoaded(new Date());
      setNotice({
        kind: 'success',
        text: `${stations.length} állomás mentve a rádióba (${status.mode}).`,
      });
    } catch (err) {
      if (err instanceof ApiError && err.issues) {
        setServerIssues(err.issues);
      }
      setNotice({
        kind: 'error',
        text:
          err instanceof Error
            ? `Mentés a rádióba sikertelen: ${err.message}`
            : 'Mentés a rádióba sikertelen.',
      });
    } finally {
      setBusy(false);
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
          text: `${appliedCount} állomás frissítve a META Manager eredményeivel (Undo-val visszavonható).`,
        });
      } else {
        setNotice({
          kind: 'warning',
          text: 'Nem történt módosítás (az állomások megváltoztak vagy védettek).',
        });
      }
    },
    [commitRows]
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
            ? 'Jelölj ki legalább egy állomást a logókereséshez.'
            : 'Minden állomás rendelkezik már logóval.',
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
        text: `Logókeresés elindítva (${targets.length} állomás, ${logoOptions.size}×${logoOptions.size} px / ${logoOptions.colorMode}).`,
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof Error ? err.message : 'Logókeresés indítása sikertelen.',
      });
    }
  };

  const handleCancelLogoJob = async () => {
    if (!logoJob) return;
    try {
      const snap = await cancelLogoJob(logoJob.id);
      setLogoJob(snap);
      setNotice({ kind: 'info', text: 'Logókeresés megszakítva.' });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof Error ? err.message : 'Megszakítás sikertelen.',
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
        text: `„${stationName}” logó törölve (${res.removedFilename}).`,
      });
    } catch (err) {
      setNotice({
        kind: 'error',
        text: err instanceof Error ? err.message : 'Logó törlése sikertelen.',
      });
    }
  };

  const isHealthy = health?.status === 'ok';

  return (
    <div className="page">
      <header className="header">
        <div>
          <p className="eyebrow">FusionBeat · 1. Fázis – V3 Állomás-szerkesztő</p>
          <h1>Web Station Manager</h1>
        </div>
        <div className="header-actions">
          <span className={`pill ${isHealthy ? 'pill-ok' : 'pill-warn'}`}>
            {loading && !health ? 'Csatlakozás...' : isHealthy ? 'Backend OK' : 'Hiba'}
          </span>
          {dirty && <span className="pill pill-dirty">Nem mentett módosítások</span>}
          <button
            type="button"
            className="btn"
            onClick={() => void loadFromRadio(true)}
            disabled={loading || busy}
          >
            {loading ? 'Beolvasás...' : 'Beolvasás rádióból'}
          </button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleWriteToRadio()}
            disabled={loading || busy || errorIssues.length > 0}
            title={
              errorIssues.length > 0
                ? 'Javítsd a validációs hibákat a mentés előtt.'
                : 'Lista írása a rádióba (MockRadioClient)'
            }
          >
            Írás rádióra
          </button>
        </div>
      </header>

      {notice && (
        <div className={`alert alert-${notice.kind}`} role="status">
          <span>{notice.text}</span>
          <button
            type="button"
            className="alert-close"
            onClick={() => setNotice(null)}
            aria-label="Üzenet bezárása"
          >
            ×
          </button>
        </div>
      )}

      <section className="grid" aria-label="Rendszerállapot">
        <article className="card">
          <span className="card-label">API / Health</span>
          <strong className="card-value">{health ? health.status.toUpperCase() : '—'}</strong>
          <span className="card-meta">
            Verzió: {health?.version ?? '—'} · Uptime:{' '}
            {health ? formatUptime(health.uptimeSeconds) : '—'}
          </span>
        </article>

        <article className="card">
          <span className="card-label">RadioClient mód</span>
          <strong className="card-value">{radioStatus?.mode ?? '—'}</strong>
          <span className="card-meta">
            Állapot: {radioStatus?.connected ? 'Kapcsolódva' : 'Nincs kapcsolat'}
          </span>
        </article>

        <article className="card">
          <span className="card-label">Állomások / Állapot</span>
          <strong className="card-value">{rows.length}</strong>
          <span className="card-meta">
            {errorIssues.length > 0
              ? `${errorIssues.length} validációs hiba`
              : warningIssues.length > 0
                ? `Érvényes (${warningIssues.length} figyelmeztetés)`
                : 'Érvényes V3 (5+1 opcio.)'}
          </span>
        </article>

        <article className="card">
          <span className="card-label">Logók (PNG / map.csv)</span>
          <strong className="card-value">
            {logoStats.present} / {rows.length}
          </strong>
          <span className="card-meta">
            {logoStats.missing > 0
              ? `${logoStats.missing} hiányzik · ${logoOptions.size}px ${logoOptions.colorMode}`
              : `Teljes · ${logoOptions.size}px ${logoOptions.colorMode}`}
          </span>
        </article>
      </section>

      <section className="panel" aria-label="FusionBeat V3 állomáslista szerkesztő">
        <div className="panel-header">
          <div>
            <h2>FusionBeat V3 állomáslista</h2>
            <p className="muted">
              Oszlopok: <code>Név</code> · <code>URL</code> · <code>Kedvenc (0/1)</code> ·{' '}
              <code>Műfaj (EQ)</code> · <code>META ID / URL</code> ·{' '}
              <code>[Gain dB]</code> (opcionális, csak olvasható passthrough)
              {lastLoaded && ` · Szinkronizálva: ${lastLoaded.toLocaleTimeString('hu-HU')}`}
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
              Open (Megnyitás)
            </button>
            <div className="merge-control">
              <select
                className="select"
                aria-label="Duplikáció-kezelés összefűzéskor"
                value={mergeStrategy}
                onChange={(e) => setMergeStrategy(e.target.value as MergeStrategy)}
                disabled={busy}
              >
                <option value="skip">Duplikátum: Kihagyás</option>
                <option value="fill">Duplikátum: Üresek kitöltése</option>
                <option value="replace">Duplikátum: Felülírás</option>
              </select>
              <button
                type="button"
                className="btn"
                onClick={() => mergeInputRef.current?.click()}
                disabled={busy}
              >
                Merge (Összefűzés)
              </button>
            </div>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void handleSaveExport()}
              disabled={busy || errorIssues.length > 0}
              title={
                errorIssues.length > 0
                  ? 'A mentéshez előbb javítsd a validációs hibákat.'
                  : 'Letöltés FusionBeat V3 TSV fájlként'
              }
            >
              Save (Export)
            </button>
          </div>

          <div className="toolbar-group">
            <button
              type="button"
              className="btn"
              onClick={handleUndo}
              disabled={past.length === 0 || busy}
              title="Visszavonás (Ctrl+Z)"
            >
              Undo ({past.length})
            </button>
            <button
              type="button"
              className="btn"
              onClick={handleRedo}
              disabled={future.length === 0 || busy}
              title="Újra (Ctrl+Y / Ctrl+Shift+Z)"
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
              + Állomás hozzáadása
            </button>
            <button
              type="button"
              className="btn"
              onClick={openStandaloneMyOnlineRadio}
              disabled={busy}
              title="Önálló MyOnlineRadio numerikus ID kereső"
            >
              MyOnlineRadio ID kereső
            </button>
            <button type="button" className="btn" onClick={handleAddRow} disabled={busy}>
              + Üres sor
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => handleMoveSelected(-1)}
              disabled={selectedCount === 0 || busy}
            >
              ↑ Kijelöltek fel
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => handleMoveSelected(1)}
              disabled={selectedCount === 0 || busy}
            >
              ↓ Kijelöltek le
            </button>
            <button
              type="button"
              className="btn btn-danger"
              onClick={handleDeleteSelected}
              disabled={selectedCount === 0 || busy}
            >
              Kijelöltek törlése ({selectedCount})
            </button>
          </div>
          <span className="muted small">
            Összesen: {rows.length} / 512 · Kijelölve: {selectedCount}
          </span>
        </div>

        <div className="toolbar toolbar-logo" aria-label="LOGO eszköztár">
          <div className="toolbar-group">
            <span className="logo-toolbar-title">LOGO</span>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              onClick={() => void handleStartLogoSearch('missing')}
              disabled={logoJobRunning || logoStats.missing === 0}
              title="Minden hiányzó állomáslogó keresése (Radio Browser + weboldal ikonok)"
            >
              Hiányzó logók keresése ({logoStats.missing})
            </button>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void handleStartLogoSearch('selected')}
              disabled={logoJobRunning || selectedCount === 0}
              title="Logó keresése a kijelölt állomásokhoz"
            >
              Kijelöltek keresése ({selectedCount})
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
                Megszakítás
              </button>
            )}
          </div>
          <span className="muted small">
            Megvan: {logoStats.present} · Hiányzik: {logoStats.missing}
          </span>
        </div>

        {logoJob && (
          <div className="logo-job-panel" role="status">
            <div className="logo-job-header">
              <div className="logo-job-summary">
                <strong>
                  Logókeresés ({logoJob.scope === 'missing' ? 'Hiányzók' : 'Kijelöltek'}):{' '}
                  {logoJob.phase === 'running' || logoJob.phase === 'queued'
                    ? 'Folyamatban…'
                    : logoJob.phase === 'cancelled'
                      ? 'Megszakítva'
                      : 'Kész'}
                </strong>
                <span className="muted small">
                  {logoJob.done}/{logoJob.total} · Mentve: <strong>{logoJob.saved}</strong> ·
                  Javaslat: <strong>{logoJob.suggested ?? 0}</strong> · Kihagyva:{' '}
                  {logoJob.skipped} · Nincs találat: {logoJob.notFound} · Hiba: {logoJob.failed}
                </span>
              </div>
              <div className="toolbar-group">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => setLogoJobExpanded((v) => !v)}
                >
                  {logoJobExpanded ? 'Részletek elrejtése' : 'Részletek'}
                </button>
                {!logoJobRunning && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setLogoJob(null)}
                  >
                    Bezárás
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
                    <span className="logo-job-name">{r.name || '(névtelen)'}</span>
                    <span className={`badge badge-logo-${r.status}`}>
                      {r.status === 'saved'
                        ? 'Mentve'
                        : r.status === 'suggested'
                          ? 'Javaslat'
                          : r.status === 'skipped'
                            ? 'Kihagyva'
                            : r.status === 'not_found'
                              ? 'Nincs találat'
                              : r.status === 'failed'
                                ? 'Hiba'
                                : 'Folyamatban'}
                    </span>
                    <span className="muted small logo-job-msg" title={r.message || r.error || ''}>
                      {r.message || r.error || ''}
                    </span>
                    {r.status === 'suggested' && r.candidates && r.candidates.length > 0 && (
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
                        Kiválasztás ({r.candidates.length})
                      </button>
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
                ? `${errorIssues.length} validációs hiba`
                : `${warningIssues.length} figyelmeztetés`}
              {errorIssues.length > 0 && warningIssues.length > 0
                ? ` · ${warningIssues.length} figyelmeztetés`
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
                      {issue.row + 1}. sor ({issue.field}):
                    </button>
                  ) : (
                    <span className="issue-tag">Fájl:</span>
                  )}{' '}
                  <span>{issue.message}</span>
                </li>
              ))}
              {allIssues.length > 12 && (
                <li className="muted small">…és további {allIssues.length - 12} bejegyzés.</li>
              )}
            </ul>
          </div>
        )}

        {rows.length === 0 ? (
          <p className="empty">
            A lista jelenleg üres. Kattints a „+ Sor hozzáadása” gombra vagy nyiss meg egy FusionBeat
            V3 fájlt az „Open” gombbal.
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
                      aria-label="Összes sor kijelölése"
                    />
                  </th>
                  <th className="col-idx">#</th>
                  <th className="col-logo">Logó</th>
                  <th className="col-name">Név</th>
                  <th className="col-url">Stream URL</th>
                  <th className="col-fav">Kedv.</th>
                  <th className="col-genre">Műfaj (EQ)</th>
                  <th className="col-meta">META ID / URL</th>
                  <th className="col-actions">Műveletek</th>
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
                          aria-label={`${idx + 1}. sor kijelölése`}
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
                                ? `${logoInfo?.filename} (${logoInfo?.info?.size} B) – kattints a cseréhez`
                                : 'Hiányzó logó – kattints a feltöltéshez vagy kereséshez'
                            }
                          >
                            {hasLogo && logoInfo ? (
                              <img
                                src={logoFileUrl(logoInfo.filename, logoRevision)}
                                alt=""
                                className="logo-thumb-img"
                              />
                            ) : (
                              <span className="logo-missing-label">Hiányzik</span>
                            )}
                          </button>
                          {hasLogo && (
                            <button
                              type="button"
                              className="icon-btn icon-btn-danger logo-mini-del"
                              title="Logó törlése"
                              aria-label={`${row.name} logójának törlése`}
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
                          placeholder="Állomás neve"
                          maxLength={MAX_NAME_BYTES * 2}
                          title={nameErr || 'Állomás neve (max. 95 bájt)'}
                        />
                        {row.learnedGainTenthsDb !== undefined && (
                          <span
                            className="gain-badge mono"
                            title="Firmware által tanult jelszint (6. oszlop, exportáláskor változatlanul megmarad)"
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
                          title={urlErr || `Stream URL (max. ${MAX_URL_BYTES} ASCII karakter)`}
                        />
                        {urlErr && <div className="field-error">{urlErr}</div>}
                      </td>
                      <td className="col-fav">
                        <button
                          type="button"
                          className={`fav-btn ${row.favorite ? 'fav-active' : ''}`}
                          onClick={() => handleFieldChange(row.id, 'favorite', !row.favorite)}
                          aria-pressed={row.favorite}
                          aria-label={row.favorite ? 'Kedvenc eltávolítása' : 'Kedvencnek jelölés'}
                          title={row.favorite ? 'Kedvenc (1)' : 'Nem kedvenc (0)'}
                        >
                          {row.favorite ? '★' : '☆'}
                        </button>
                      </td>
                      <td>
                        <select
                          className={`cell-input ${genreErr ? 'input-invalid' : ''}`}
                          value={row.genre}
                          onChange={(e) => handleFieldChange(row.id, 'genre', e.target.value)}
                          title={genreErr || 'EQ műfaj profil'}
                        >
                          <option value="">(üres)</option>
                          {!genreIsKnown && row.genre !== '' && (
                            <option value={row.genre}>{row.genre} (érvénytelen)</option>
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
                            placeholder="Üres / 198 / https://.../status-json.xsl"
                            title={
                              metaErr ||
                              'Üres: beágyazott ICY/Ogg · 1–9 számjegy: MyOnlineRadio ID · http(s) URL (max. 255 ASCII, %20, # és credentials nélkül)'
                            }
                          />
                          <button
                            type="button"
                            className="icon-btn mor-cell-btn"
                            onClick={() => openMyOnlineRadioForRow(row.id, row.name)}
                            title="MyOnlineRadio ID keresése"
                            aria-label="MyOnlineRadio ID keresése"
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
                            title="Feljebb mozgatás"
                            aria-label="Feljebb mozgatás"
                          >
                            ↑
                          </button>
                          <button
                            type="button"
                            className="icon-btn"
                            onClick={() => handleMoveRow(idx, 1)}
                            disabled={idx === rows.length - 1}
                            title="Lejjebb mozgatás"
                            aria-label="Lejjebb mozgatás"
                          >
                            ↓
                          </button>
                          <button
                            type="button"
                            className="icon-btn icon-btn-danger"
                            onClick={() => handleDeleteRow(row.id)}
                            title="Sor törlése"
                            aria-label="Sor törlése"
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
            targetLabel: initialQuery || 'Manuális állomás',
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
            text: `Logo options mentve: ${opts.size}×${opts.size} px, ${opts.fit}, ${opts.colorMode}.`,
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

      <footer className="footer">
        FusionBeat Web Station Manager · 1. Fázis teljes (V3 lista, META Manager, keresők,
        logókereső/konverter). A fizikai ESP32 kliens a 2. Fázisban érkezik.
      </footer>
    </div>
  );
}
