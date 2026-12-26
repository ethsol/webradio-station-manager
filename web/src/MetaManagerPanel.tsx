import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  cancelMetaJob,
  fetchCurrentMetaJob,
  metaJobEventsUrl,
  startMetaJob,
} from './api';
import type {
  MetaApplyChange,
  MetaCandidate,
  MetaJobPhase,
  MetaJobSnapshot,
  MetaMode,
  MetaSourceKind,
  MetaStationInput,
  MetaStationResult,
  MetaStatus,
} from './types';

interface MetaManagerPanelProps {
  allStations: MetaStationInput[];
  selectedStations: MetaStationInput[];
  onApply: (changes: MetaApplyChange[]) => void;
  onNotice: (kind: 'info' | 'success' | 'warning' | 'error', text: string) => void;
  onOpenMyOnlineRadio?: (rowId: string, stationName: string) => void;
}

const ACTIVE_PHASES = new Set<MetaJobPhase>(['queued', 'pass1', 'waiting', 'pass2']);

function formatDuration(totalSeconds: number): string {
  const s = Math.max(0, Math.floor(totalSeconds));
  const m = Math.floor(s / 60);
  const rem = s % 60;
  return `${String(m).padStart(2, '0')}:${String(rem).padStart(2, '0')}`;
}

function sourceLabel(source: MetaSourceKind): string {
  switch (source) {
    case 'embedded_icy':
      return 'Embedded ICY';
    case 'embedded_ogg':
      return 'Embedded Ogg';
    case 'icecast':
      return 'Icecast';
    case 'shoutcast':
      return 'Shoutcast';
    case 'radio_browser':
      return 'Radio Browser';
    default:
      return '—';
  }
}

function statusLabel(status: MetaStatus | ''): string {
  switch (status) {
    case 'verified':
      return 'Verified';
    case 'unverified':
      return 'Unverified';
    case 'suspicious':
      return 'Suspicious';
    case 'missing':
      return 'Missing';
    case 'offline':
      return 'Offline';
    default:
      return 'Folyamatban';
  }
}

function phaseLabel(phase: MetaJobPhase): string {
  switch (phase) {
    case 'queued':
      return 'Előkészítés';
    case 'pass1':
      return '1. kör – első mintavétel';
    case 'waiting':
      return 'Várakozás visszaszámlálással';
    case 'pass2':
      return '2. kör – összehasonlítás és fallback';
    case 'completed':
      return 'Kész';
    case 'cancelled':
      return 'Megszakítva';
    case 'failed':
      return 'Hiba';
  }
}

function candidateKey(res: MetaStationResult): string {
  return res.rowId || `${res.index}:${res.currentUrl}`;
}

function selectedCandidateFor(
  res: MetaStationResult,
  choices: Map<string, number>
): MetaCandidate | null {
  const list = res.candidates ?? [];
  if (list.length === 0) return null;
  const idx = choices.get(candidateKey(res)) ?? 0;
  return list[idx] ?? list[0];
}

function isApplicable(
  res: MetaStationResult,
  choices: Map<string, number>
): boolean {
  if (!res.completed || res.protected) return false;
  const cand = selectedCandidateFor(res, choices);
  if (cand) {
    const newUrl = cand.url ?? '';
    const newMeta = cand.metaSource ?? '';
    if (newUrl && newUrl !== res.currentUrl) return true;
    if (newMeta && newMeta !== res.currentMetaSource) return true;
    return false;
  }
  const hasNewUrl = Boolean(res.suggestedUrl && res.suggestedUrl !== res.currentUrl);
  const hasNewMeta = Boolean(
    res.suggestedMetaSource && res.suggestedMetaSource !== res.currentMetaSource
  );
  return hasNewUrl || hasNewMeta;
}

export function MetaManagerPanel({
  allStations,
  selectedStations,
  onApply,
  onNotice,
  onOpenMyOnlineRadio,
}: MetaManagerPanelProps) {
  const [mode, setMode] = useState<MetaMode>('once');
  const [timeoutSec, setTimeoutSec] = useState<number>(8);
  const [job, setJob] = useState<MetaJobSnapshot | null>(null);
  const [starting, setStarting] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const [sseConnected, setSseConnected] = useState(false);
  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(() => new Set());
  const [candidateChoices, setCandidateChoices] = useState<Map<string, number>>(
    () => new Map()
  );

  const eventSourceRef = useRef<EventSource | null>(null);

  const closeStream = useCallback(() => {
    if (eventSourceRef.current) {
      eventSourceRef.current.close();
      eventSourceRef.current = null;
    }
    setSseConnected(false);
  }, []);

  const connectStream = useCallback(
    (jobId: string) => {
      closeStream();
      const es = new EventSource(metaJobEventsUrl(jobId));
      eventSourceRef.current = es;
      es.onopen = () => setSseConnected(true);
      es.addEventListener('snapshot', (event) => {
        try {
          const snap = JSON.parse((event as MessageEvent<string>).data) as MetaJobSnapshot;
          setJob(snap);
          if (!ACTIVE_PHASES.has(snap.phase)) {
            es.close();
            if (eventSourceRef.current === es) {
              eventSourceRef.current = null;
            }
            setSseConnected(false);
          }
        } catch {
          // ignore malformed SSE chunk
        }
      });
      es.onerror = () => {
        setSseConnected(false);
      };
    },
    [closeStream]
  );

  // Reconnect to any active (or most recent completed) background job on page load/refresh.
  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const res = await fetchCurrentMetaJob();
        if (cancelled || !res.job) return;
        setJob(res.job);
        if (ACTIVE_PHASES.has(res.job.phase)) {
          connectStream(res.job.id);
        }
      } catch {
        // non-fatal on initial load
      }
    })();
    return () => {
      cancelled = true;
      closeStream();
    };
  }, [closeStream, connectStream]);

  const isRunning = job ? ACTIVE_PHASES.has(job.phase) : false;

  const handleStart = async (targets: MetaStationInput[], scopeLabel: string) => {
    if (targets.length === 0) {
      onNotice('warning', 'Nincs elemezhető állomás.');
      return;
    }
    setStarting(true);
    try {
      const snap = await startMetaJob({
        mode,
        stations: targets,
        timeoutSeconds: timeoutSec,
      });
      setJob(snap);
      setSelectedKeys(new Set());
      setCandidateChoices(new Map());
      connectStream(snap.id);
      const modeText =
        mode === 'once' ? '1 mintavétel' : mode === '3m' ? '3 perces kétkörös' : '5 perces kétkörös';
      onNotice(
        'info',
        `META elemzés elindítva (${scopeLabel}: ${targets.length} állomás, ${modeText}).`
      );
    } catch (err) {
      onNotice(
        'error',
        err instanceof Error ? err.message : 'META elemzés indítása sikertelen.'
      );
    } finally {
      setStarting(false);
    }
  };

  const handleCancel = async () => {
    if (!job) return;
    setCancelling(true);
    try {
      const snap = await cancelMetaJob(job.id);
      setJob(snap);
      onNotice('warning', 'META elemzés megszakítása kérve.');
    } catch (err) {
      onNotice(
        'error',
        err instanceof Error ? err.message : 'Megszakítás sikertelen.'
      );
    } finally {
      setCancelling(false);
    }
  };

  const handleSelectExactMatches = () => {
    if (!job) return;
    const next = new Set<string>();
    for (const res of job.results) {
      if (!isApplicable(res, candidateChoices)) continue;
      const cand = selectedCandidateFor(res, candidateChoices);
      const isExact =
        (cand && (cand.matchType === 'exact' || cand.exactName)) ||
        res.matchType === 'exact';
      if (isExact) {
        next.add(candidateKey(res));
      }
    }
    setSelectedKeys(next);
  };

  const handleClearSelection = () => {
    setSelectedKeys(new Set());
  };

  const toggleResult = (res: MetaStationResult) => {
    if (!isApplicable(res, candidateChoices)) return;
    const key = candidateKey(res);
    setSelectedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const handleApply = () => {
    if (!job || selectedKeys.size === 0) return;
    const changes: MetaApplyChange[] = [];
    for (const res of job.results) {
      const key = candidateKey(res);
      if (!selectedKeys.has(key) || !isApplicable(res, candidateChoices)) continue;
      const cand = selectedCandidateFor(res, candidateChoices);
      const targetUrl = cand ? cand.url ?? '' : res.suggestedUrl ?? '';
      const targetMeta = cand ? cand.metaSource ?? '' : res.suggestedMetaSource ?? '';
      const applyUrl = Boolean(targetUrl && targetUrl !== res.currentUrl);
      // Apply only fills empty META fields (existing ones are protected).
      const applyMetaSource = Boolean(
        !res.currentMetaSource && targetMeta && targetMeta !== res.currentMetaSource
      );
      if (applyUrl || applyMetaSource) {
        changes.push({
          rowId: res.rowId,
          index: res.index,
          currentUrl: res.currentUrl,
          url: applyUrl ? targetUrl : undefined,
          metaSource: applyMetaSource ? targetMeta : undefined,
          applyUrl,
          applyMetaSource,
        });
      }
    }
    if (changes.length === 0) {
      onNotice('info', 'Nincs alkalmazható változás a kijelölt sorokban.');
      return;
    }
    onApply(changes);
    setSelectedKeys(new Set());
  };

  const progressPct = useMemo(() => {
    if (!job || job.total === 0) return 0;
    if (job.phase === 'completed') return 100;
    if (job.mode === 'once') {
      return Math.round((job.done / job.total) * 100);
    }
    // Two-pass weighted progress: 35% pass1 + 30% wait + 35% pass2
    const p1 = (job.pass1Done / job.total) * 35;
    const wait =
      job.phase === 'waiting' && job.waitTotalSeconds > 0
        ? ((job.waitTotalSeconds - job.waitSeconds) / job.waitTotalSeconds) * 30
        : job.phase === 'pass2'
          ? 30
          : 0;
    const p2 = (job.pass2Done / job.total) * 35;
    return Math.min(100, Math.round(p1 + wait + p2));
  }, [job]);

  const protectedCount = useMemo(
    () => (job ? job.results.filter((r) => r.protected).length : 0),
    [job]
  );

  return (
    <section className="panel meta-panel" aria-label="META Manager">
      <div className="panel-header">
        <div>
          <h2>META Manager</h2>
          <p className="muted">
            Háttérben futó ICY / Ogg / Icecast / Shoutcast és Radio Browser elemző. A 3/5 perces mód
            egyetlen közös várakozással, kétkörös batchként fut. A meglévő META ID/URL értékek védettek.
          </p>
        </div>
        {job && (
          <span
            className={`pill ${
              isRunning
                ? 'pill-dirty'
                : job.phase === 'completed'
                  ? 'pill-ok'
                  : 'pill-warn'
            }`}
          >
            {phaseLabel(job.phase)}
            {isRunning && sseConnected ? ' · Élő' : ''}
          </span>
        )}
      </div>

      <div className="toolbar">
        <div className="toolbar-group">
          <select
            className="select"
            aria-label="Elemzési mód"
            value={mode}
            onChange={(e) => setMode(e.target.value as MetaMode)}
            disabled={isRunning || starting}
          >
            <option value="once">1 mintavétel (gyors)</option>
            <option value="3m">3 perces összehasonlítás (2 kör)</option>
            <option value="5m">5 perces összehasonlítás (2 kör)</option>
          </select>

          <label className="meta-timeout-label">
            <span>Timeout:</span>
            <input
              type="number"
              className="cell-input meta-timeout-input"
              min={2}
              max={30}
              value={timeoutSec}
              onChange={(e) => {
                const n = Number(e.target.value);
                if (Number.isFinite(n)) setTimeoutSec(Math.min(30, Math.max(2, Math.round(n))));
              }}
              disabled={isRunning || starting}
            />
            <span>mp</span>
          </label>
        </div>

        <div className="toolbar-group">
          <button
            type="button"
            className="btn"
            onClick={() => void handleStart(selectedStations, 'Kijelöltek')}
            disabled={isRunning || starting || selectedStations.length === 0}
          >
            Kijelöltek elemzése ({selectedStations.length})
          </button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleStart(allStations, 'Teljes lista')}
            disabled={isRunning || starting || allStations.length === 0}
          >
            Teljes lista elemzése ({allStations.length})
          </button>
          {isRunning && (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => void handleCancel()}
              disabled={cancelling}
            >
              {cancelling ? 'Megszakítás...' : 'Megszakítás'}
            </button>
          )}
        </div>
      </div>

      {job && (
        <>
          <div className="meta-progress-box">
            <div className="meta-progress-top">
              <div>
                <strong>{phaseLabel(job.phase)}</strong>
                <span className="muted small">
                  {' '}
                  · Kész: {job.done} / {job.total}
                  {job.mode !== 'once' &&
                    ` (1. kör: ${job.pass1Done}/${job.total}, 2. kör: ${job.pass2Done}/${job.total})`}
                </span>
              </div>
              <div className="mono small meta-progress-times">
                {job.phase === 'waiting' && (
                  <span className="meta-countdown">
                    Várakozás: {formatDuration(job.waitSeconds)}
                  </span>
                )}
                {isRunning && (
                  <span className="muted">
                    Hátralévő becsült: ~{formatDuration(job.etaSeconds)}
                  </span>
                )}
                <span>{progressPct}%</span>
              </div>
            </div>
            <div className="progress-track" role="progressbar" aria-valuenow={progressPct} aria-valuemin={0} aria-valuemax={100}>
              <div
                className={`progress-fill ${
                  job.phase === 'cancelled' || job.phase === 'failed'
                    ? 'progress-fill-warn'
                    : job.phase === 'completed'
                      ? 'progress-fill-ok'
                      : ''
                }`}
                style={{ width: `${progressPct}%` }}
              />
            </div>

            <div className="meta-counts">
              <span className="meta-chip status-verified">
                Verified: {job.counts.verified ?? 0}
              </span>
              <span className="meta-chip status-unverified">
                Unverified: {job.counts.unverified ?? 0}
              </span>
              <span className="meta-chip status-suspicious">
                Suspicious: {job.counts.suspicious ?? 0}
              </span>
              <span className="meta-chip status-missing">
                Missing: {job.counts.missing ?? 0}
              </span>
              <span className="meta-chip status-offline">
                Offline: {job.counts.offline ?? 0}
              </span>
              <span className="meta-chip status-protected">
                Protected: {protectedCount}
              </span>
            </div>
          </div>

          <div className="toolbar toolbar-secondary">
            <div className="toolbar-group">
              <button
                type="button"
                className="btn"
                onClick={handleSelectExactMatches}
                disabled={job.results.length === 0}
              >
                Select exact matches
              </button>
              <button
                type="button"
                className="btn"
                onClick={handleClearSelection}
                disabled={selectedKeys.size === 0}
              >
                Clear selection
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={handleApply}
                disabled={selectedKeys.size === 0}
                title="Alkalmazza a kijelölt javaslatokat (a fő táblázat Undo/Redo stackjébe kerül)"
              >
                Apply ({selectedKeys.size})
              </button>
            </div>
            <span className="muted small">
              Job: <code>{job.id}</code> · Workerek: {job.workers} · Mód: {job.mode}
            </span>
          </div>

          <div className="table-wrap">
            <table className="meta-table">
              <thead>
                <tr>
                  <th className="col-check">Alkalm.</th>
                  <th>Állomás / Állapot</th>
                  <th>Forrás</th>
                  <th>Mért minta-cím(ek)</th>
                  <th>Jelenlegi vs. Javasolt URL / MetaSource</th>
                  <th>Alternatívák / Megjegyzés</th>
                </tr>
              </thead>
              <tbody>
                {job.results.map((res) => {
                  const key = candidateKey(res);
                  const applicable = isApplicable(res, candidateChoices);
                  const isChecked = selectedKeys.has(key);
                  const cand = selectedCandidateFor(res, candidateChoices);
                  const displayUrl = cand?.url ?? res.suggestedUrl ?? '';
                  const displayMeta = cand
                    ? cand.metaSource ?? ''
                    : res.suggestedMetaSource;
                  const matchType = cand?.matchType ?? res.matchType;
                  const hasUrlChange = Boolean(displayUrl && displayUrl !== res.currentUrl);
                  const hasMetaChange = Boolean(
                    displayMeta && displayMeta !== res.currentMetaSource
                  );

                  return (
                    <tr
                      key={key}
                      className={isChecked ? 'row-selected' : ''}
                    >
                      <td className="col-check">
                        <input
                          type="checkbox"
                          checked={isChecked}
                          disabled={!applicable}
                          onChange={() => toggleResult(res)}
                          aria-label={`${res.name} javaslat kiválasztása`}
                        />
                      </td>
                      <td>
                        <div className="meta-station-name">{res.name}</div>
                        <div className="meta-badges">
                          <span className={`meta-chip status-${res.status || 'pending'}`}>
                            {statusLabel(res.status)}
                          </span>
                          {res.protected && (
                            <span className="meta-chip status-protected">Protected</span>
                          )}
                          {matchType === 'exact' && (
                            <span className="meta-chip match-exact">Exact</span>
                          )}
                          {matchType === 'alternative' && (
                            <span className="meta-chip match-alt">
                              {cand?.exactName ? 'Alternative (Exact name)' : 'Alternative'}
                            </span>
                          )}
                          {matchType === 'stream_only' && (
                            <span className="meta-chip match-stream">Stream only</span>
                          )}
                        </div>
                      </td>
                      <td className="small">{sourceLabel(cand?.sourceKind ?? res.source)}</td>
                      <td className="small meta-titles">
                        {res.firstSample?.title && (
                          <div>
                            <span className="muted">1.:</span> {res.firstSample.title}
                          </div>
                        )}
                        {res.secondSample?.title && (
                          <div>
                            <span className="muted">2.:</span> {res.secondSample.title}
                          </div>
                        )}
                        {!res.firstSample?.title &&
                          !res.secondSample?.title &&
                          (res.titles && res.titles.length > 0 ? (
                            res.titles.map((t, i) => <div key={i}>{t}</div>)
                          ) : (
                            <span className="muted">—</span>
                          ))}
                      </td>
                      <td className="small mono meta-diff">
                        <div>
                          <span className="muted">URL:</span> {res.currentUrl}
                          {hasUrlChange && (
                            <div className="meta-suggested">→ {displayUrl}</div>
                          )}
                        </div>
                        <div className="meta-diff-row">
                          <span className="muted">META:</span>{' '}
                          {res.currentMetaSource || <em className="muted">(üres – beágyazott)</em>}
                          {hasMetaChange && (
                            <div className="meta-suggested">→ {displayMeta}</div>
                          )}
                          {!hasMetaChange &&
                            res.status === 'verified' &&
                            !res.currentMetaSource && (
                              <div className="meta-ok-note">
                                ✓ Üresen marad (beágyazott működik)
                              </div>
                            )}
                        </div>
                      </td>
                      <td className="small">
                        {res.candidates && res.candidates.length > 1 && (
                          <select
                            className="cell-input meta-cand-select"
                            value={candidateChoices.get(key) ?? 0}
                            onChange={(e) => {
                              const nextIdx = Number(e.target.value);
                              setCandidateChoices((prev) => {
                                const next = new Map(prev);
                                next.set(key, nextIdx);
                                return next;
                              });
                            }}
                          >
                            {res.candidates.map((c, idx) => (
                              <option key={`${key}-cand-${idx}`} value={idx}>
                                {c.label}
                                {c.title ? ` — ${c.title}` : ''}
                              </option>
                            ))}
                          </select>
                        )}
                        <div className="muted">
                          {cand?.note || res.message || res.error || '—'}
                        </div>
                        {onOpenMyOnlineRadio && !res.protected && (
                          <button
                            type="button"
                            className="btn btn-sm meta-mor-btn"
                            onClick={() => onOpenMyOnlineRadio(res.rowId, res.name)}
                            title="MyOnlineRadio numerikus ID keresése ehhez az állomáshoz"
                          >
                            MyOnlineRadio ID keresése
                          </button>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  );
}
