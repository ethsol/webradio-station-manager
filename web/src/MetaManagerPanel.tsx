import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  cancelMetaJob,
  fetchCurrentMetaJob,
  metaJobEventsUrl,
  startMetaJob,
} from './api';
import {
  formatErrorWithLabel,
  formatMetaCandidateOption,
  translateMetaCandidateNote,
  translateMetaResultMessage,
  useI18n,
} from './i18n';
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

function statusLabel(status: MetaStatus | '', tr: (hu: string, en: string) => string): string {
  switch (status) {
    case 'verified':
      return tr('Igazolt', 'Verified');
    case 'unverified':
      return tr('Ellenőrizetlen', 'Unverified');
    case 'suspicious':
      return tr('Gyanús', 'Suspicious');
    case 'missing':
      return tr('Hiányzik', 'Missing');
    case 'offline':
      return tr('Offline', 'Offline');
    default:
      return tr('Folyamatban', 'In progress');
  }
}

function phaseLabel(phase: MetaJobPhase, tr: (hu: string, en: string) => string): string {
  switch (phase) {
    case 'queued':
      return tr('Előkészítés', 'Queued');
    case 'pass1':
      return tr('1. kör – első mintavétel', 'Pass 1 - first sample');
    case 'waiting':
      return tr('Várakozás visszaszámlálással', 'Waiting (countdown)');
    case 'pass2':
      return tr('2. kör – összehasonlítás és fallback', 'Pass 2 - comparison & fallback');
    case 'completed':
      return tr('Kész', 'Completed');
    case 'cancelled':
      return tr('Megszakítva', 'Cancelled');
    case 'failed':
      return tr('Hiba', 'Failed');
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
  const { lang, tr } = useI18n();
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
      onNotice('warning', tr('Nincs elemezhető állomás.', 'No stations to analyze.'));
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
        mode === 'once'
          ? tr('1 mintavétel', '1 sample')
          : mode === '3m'
            ? tr('3 perces kétkörös', '3-min two-pass')
            : tr('5 perces kétkörös', '5-min two-pass');
      onNotice(
        'info',
        tr(
          `META elemzés elindítva (${scopeLabel}: ${targets.length} állomás, ${modeText}).`,
          `META analysis started (${scopeLabel}: ${targets.length} station(s), ${modeText}).`
        )
      );
    } catch (err) {
      onNotice(
        'error',
        formatErrorWithLabel(
          lang,
          'META elemzés hiba',
          'META analysis error',
          err,
          'Failed to start META analysis.'
        )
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
      onNotice('warning', tr('META elemzés megszakítása kérve.', 'META analysis cancellation requested.'));
    } catch (err) {
      onNotice(
        'error',
        formatErrorWithLabel(lang, 'Megszakítási hiba', 'Cancel error', err, 'Cancel failed.')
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
      onNotice(
        'info',
        tr('Nincs alkalmazható változás a kijelölt sorokban.', 'No applicable changes in selected rows.')
      );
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
            {tr(
              'Háttérben futó ICY / Ogg / Icecast / Shoutcast és Radio Browser elemző. A 3/5 perces mód egyetlen közös várakozással, kétkörös batchként fut. A meglévő META ID/URL értékek védettek.',
              'Background ICY / Ogg / Icecast / Shoutcast and Radio Browser analyzer. 3/5 minute mode runs as a single shared-wait two-pass batch. Existing META ID/URL values are protected.'
            )}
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
            {phaseLabel(job.phase, tr)}
            {isRunning && sseConnected ? tr(' · Élő', ' · Live') : ''}
          </span>
        )}
      </div>

      <div className="toolbar">
        <div className="toolbar-group">
          <select
            className="select"
            aria-label={tr('Elemzési mód', 'Analysis mode')}
            value={mode}
            onChange={(e) => setMode(e.target.value as MetaMode)}
            disabled={isRunning || starting}
          >
            <option value="once">{tr('1 mintavétel (gyors)', '1 sample (fast)')}</option>
            <option value="3m">{tr('3 perces összehasonlítás (2 kör)', '3-minute compare (2-pass)')}</option>
            <option value="5m">{tr('5 perces összehasonlítás (2 kör)', '5-minute compare (2-pass)')}</option>
          </select>

          <label className="meta-timeout-label">
            <span>{tr('Időtúllépés:', 'Timeout:')}</span>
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
            <span>{tr('mp', 's')}</span>
          </label>
        </div>

        <div className="toolbar-group">
          <button
            type="button"
            className="btn"
            onClick={() => void handleStart(selectedStations, tr('Kijelöltek', 'Selected'))}
            disabled={isRunning || starting || selectedStations.length === 0}
          >
            {tr(
              `Kijelöltek elemzése (${selectedStations.length})`,
              `Analyse selected stations (${selectedStations.length})`
            )}
          </button>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleStart(allStations, tr('Teljes lista', 'Entire playlist'))}
            disabled={isRunning || starting || allStations.length === 0}
          >
            {tr(
              `Teljes lista elemzése (${allStations.length})`,
              `Analyse entire playlist (${allStations.length})`
            )}
          </button>
          {isRunning && (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => void handleCancel()}
              disabled={cancelling}
            >
              {cancelling ? tr('Megszakítás...', 'Cancelling...') : tr('Megszakítás', 'Cancel')}
            </button>
          )}
        </div>
      </div>

      {job && (
        <>
          <div className="meta-progress-box">
            <div className="meta-progress-top">
              <div>
                <strong>{phaseLabel(job.phase, tr)}</strong>
                <span className="muted small">
                  {' '}
                  · {tr('Kész', 'Done')}: {job.done} / {job.total}
                  {job.mode !== 'once' &&
                    tr(
                      ` (1. kör: ${job.pass1Done}/${job.total}, 2. kör: ${job.pass2Done}/${job.total})`,
                      ` (pass 1: ${job.pass1Done}/${job.total}, pass 2: ${job.pass2Done}/${job.total})`
                    )}
                </span>
              </div>
              <div className="mono small meta-progress-times">
                {job.phase === 'waiting' && (
                  <span className="meta-countdown">
                    {tr('Várakozás: ', 'Waiting: ')}
                    {formatDuration(job.waitSeconds)}
                  </span>
                )}
                {isRunning && (
                  <span className="muted">
                    {tr('Hátralévő becsült: ~', 'Est. remaining: ~')}
                    {formatDuration(job.etaSeconds)}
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
                {tr('Igazolt', 'Verified')}: {job.counts.verified ?? 0}
              </span>
              <span className="meta-chip status-unverified">
                {tr('Ellenőrizetlen', 'Unverified')}: {job.counts.unverified ?? 0}
              </span>
              <span className="meta-chip status-suspicious">
                {tr('Gyanús', 'Suspicious')}: {job.counts.suspicious ?? 0}
              </span>
              <span className="meta-chip status-missing">
                {tr('Hiányzik', 'Missing')}: {job.counts.missing ?? 0}
              </span>
              <span className="meta-chip status-offline">
                Offline: {job.counts.offline ?? 0}
              </span>
              <span className="meta-chip status-protected">
                {tr('Védett', 'Protected')}: {protectedCount}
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
                {tr('Pontos egyezések kijelölése', 'Select exact matches')}
              </button>
              <button
                type="button"
                className="btn"
                onClick={handleClearSelection}
                disabled={selectedKeys.size === 0}
              >
                {tr('Kijelölés törlése', 'Clear selection')}
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={handleApply}
                disabled={selectedKeys.size === 0}
                title={tr(
                  'Alkalmazza a kijelölt javaslatokat (a fő táblázat Undo/Redo stackjébe kerül)',
                  'Apply selected suggestions (recorded in the main table Undo/Redo stack)'
                )}
              >
                {tr(`Alkalmaz (${selectedKeys.size})`, `Apply (${selectedKeys.size})`)}
              </button>
            </div>
            <span className="muted small">
              {tr('Feladat', 'Job')}: <code>{job.id}</code> · {tr('Workerek', 'Workers')}: {job.workers} ·{' '}
              {tr('Mód', 'Mode')}: {job.mode}
            </span>
          </div>

          <div className="table-wrap">
            <table className="meta-table">
              <thead>
                <tr>
                  <th className="col-check">{tr('Alkalm.', 'Apply')}</th>
                  <th>{tr('Állomás / Állapot', 'Station / Status')}</th>
                  <th>{tr('Forrás', 'Source')}</th>
                  <th>{tr('Mért minta-cím(ek)', 'Sample title(s)')}</th>
                  <th>{tr('Jelenlegi vs. Javasolt URL / MetaSource', 'Current vs. Suggested URL / MetaSource')}</th>
                  <th>{tr('Alternatívák / Megjegyzés', 'Alternatives / Note')}</th>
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
                          aria-label={tr(
                            `${res.name} javaslat kiválasztása`,
                            `Select suggestion for ${res.name}`
                          )}
                        />
                      </td>
                      <td>
                        <div className="meta-station-name">{res.name}</div>
                        <div className="meta-badges">
                          <span className={`meta-chip status-${res.status || 'pending'}`}>
                            {statusLabel(res.status, tr)}
                          </span>
                          {res.protected && (
                            <span className="meta-chip status-protected">
                              {tr('Védett', 'Protected')}
                            </span>
                          )}
                          {matchType === 'exact' && (
                            <span className="meta-chip match-exact">
                              {tr('Pontos', 'Exact')}
                            </span>
                          )}
                          {matchType === 'alternative' && (
                            <span className="meta-chip match-alt">
                              {cand?.exactName
                                ? tr('Alternatíva (pontos név)', 'Alternative (Exact name)')
                                : tr('Alternatíva', 'Alternative')}
                            </span>
                          )}
                          {matchType === 'stream_only' && (
                            <span className="meta-chip match-stream">
                              {tr('Csak stream', 'Stream only')}
                            </span>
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
                          {res.currentMetaSource || (
                            <em className="muted">{tr('(üres – beágyazott)', '(empty - embedded)')}</em>
                          )}
                          {hasMetaChange && (
                            <div className="meta-suggested">→ {displayMeta}</div>
                          )}
                          {!hasMetaChange &&
                            res.status === 'verified' &&
                            !res.currentMetaSource && (
                              <div className="meta-ok-note">
                                {tr('✓ Üresen marad (beágyazott működik)', '✓ Stays empty (embedded works)')}
                              </div>
                            )}
                        </div>
                      </td>
                      <td className="small">
                        {res.candidates && res.candidates.length > 1 && (
                          <select
                            className="cell-input meta-cand-select"
                            aria-label={tr(
                              `${res.name} alternatíva választó`,
                              `Select alternative for ${res.name}`
                            )}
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
                                {formatMetaCandidateOption(lang, c)}
                              </option>
                            ))}
                          </select>
                        )}
                        {res.candidates && res.candidates.length === 1 && (cand?.countryCode || (cand?.bitrate ?? 0) > 0) && (
                          <div className="meta-badges" style={{ marginBottom: '0.25rem' }}>
                            <span className="meta-chip status-unverified mono">
                              {[
                                cand?.countryCode?.trim().toUpperCase(),
                                cand?.bitrate && cand.bitrate > 0 ? `${cand.bitrate}k` : '',
                              ]
                                .filter(Boolean)
                                .join(' · ')}
                            </span>
                          </div>
                        )}
                        <div className="muted">
                          {(cand && translateMetaCandidateNote(lang, cand)) ||
                            translateMetaResultMessage(lang, res) ||
                            '—'}
                        </div>
                        {res.error && res.status === 'offline' && (
                          <div className="field-error mono small">{res.error}</div>
                        )}
                        {onOpenMyOnlineRadio && !res.protected && (
                          <button
                            type="button"
                            className="btn btn-sm meta-mor-btn"
                            onClick={() => onOpenMyOnlineRadio(res.rowId, res.name)}
                            title={tr(
                              'MyOnlineRadio numerikus ID keresése ehhez az állomáshoz',
                              'Look up MyOnlineRadio numeric ID for this station'
                            )}
                          >
                            {tr('MyOnlineRadio ID keresése', 'Look up MyOnlineRadio ID')}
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
