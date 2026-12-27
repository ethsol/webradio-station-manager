import { useEffect, useRef, useState, type ChangeEvent, type FormEvent } from 'react';
import {
  ApiError,
  deleteStationLogo,
  fetchLogoCandidates,
  importStationLogoFromUrl,
  logoFileUrl,
  uploadStationLogo,
} from './api';
import { formatErrorWithLabel, LOGO_SOURCE_LABELS, useI18n } from './i18n';
import type { LogoCandidate, LogoOptions } from './types';

interface StationLogoModalProps {
  open: boolean;
  stationName: string;
  streamUrl: string;
  metaSource?: string;
  currentFilename?: string;
  currentSize?: number;
  initialCandidates?: LogoCandidate[];
  logoRevision: number;
  options: LogoOptions;
  onClose: () => void;
  onChanged: (message: string) => void;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  return `${(bytes / 1024).toFixed(1)} KiB`;
}

export function StationLogoModal({
  open,
  stationName,
  streamUrl,
  metaSource,
  currentFilename,
  currentSize,
  initialCandidates,
  logoRevision,
  options,
  onClose,
  onChanged,
}: StationLogoModalProps) {
  const { lang, tr } = useI18n();
  const [imageUrl, setImageUrl] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [candidates, setCandidates] = useState<LogoCandidate[] | null>(null);
  const [finding, setFinding] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) return;
    setImageUrl('');
    setError(null);
    setCandidates(initialCandidates && initialCandidates.length > 0 ? initialCandidates : null);
  }, [open, stationName, initialCandidates]);

  if (!open) return null;

  const handleFileChange = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;

    setBusy(true);
    setError(null);
    try {
      const res = await uploadStationLogo(stationName, file, options);
      onChanged(
        tr(
          `„${stationName}” logó feltöltve: ${res.filename} (${res.process.width}×${res.process.height}, ${formatBytes(res.process.sizeBytes)}).`,
          `"${stationName}" logo uploaded: ${res.filename} (${res.process.width}×${res.process.height}, ${formatBytes(res.process.sizeBytes)}).`
        )
      );
      onClose();
    } catch (err) {
      setError(
        formatErrorWithLabel(lang, 'Feltöltési hiba', 'Upload error', err, 'Upload failed.')
      );
    } finally {
      setBusy(false);
    }
  };

  const handleUrlSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (!imageUrl.trim()) return;
    await importFromUrl(imageUrl.trim());
  };

  const importFromUrl = async (targetUrl: string) => {
    setBusy(true);
    setError(null);
    try {
      const res = await importStationLogoFromUrl(stationName, targetUrl, options);
      onChanged(
        tr(
          `„${stationName}” logó letöltve és konvertálva: ${res.filename} (${res.process.width}×${res.process.height}, ${formatBytes(res.process.sizeBytes)}).`,
          `"${stationName}" logo downloaded and converted: ${res.filename} (${res.process.width}×${res.process.height}, ${formatBytes(res.process.sizeBytes)}).`
        )
      );
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.upstream && err.upstreamStatus) {
        const hostLabel = err.upstreamHost || 'remote host';
        setError(
          tr(
            `Külső képszerver hiba (${hostLabel} · HTTP ${err.upstreamStatus} — nem a rádió utasította el): ${err.message}`,
            `Remote image host error (${hostLabel} · HTTP ${err.upstreamStatus} — not rejected by the radio): ${err.message}`
          )
        );
      } else {
        setError(
          formatErrorWithLabel(
            lang,
            'Letöltési hiba',
            'Download error',
            err,
            'URL download failed.'
          )
        );
      }
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    setBusy(true);
    setError(null);
    try {
      const res = await deleteStationLogo(stationName);
      onChanged(
        tr(
          `„${stationName}” logó eltávolítva (${res.removedFilename}).`,
          `"${stationName}" logo removed (${res.removedFilename}).`
        )
      );
      onClose();
    } catch (err) {
      setError(
        formatErrorWithLabel(lang, 'Törlési hiba', 'Delete error', err, 'Delete failed.')
      );
    } finally {
      setBusy(false);
    }
  };

  const handleFindCandidates = async () => {
    setFinding(true);
    setError(null);
    try {
      const res = await fetchLogoCandidates(stationName, streamUrl, metaSource);
      setCandidates(res.candidates ?? []);
    } catch (err) {
      setError(
        formatErrorWithLabel(lang, 'Keresési hiba', 'Search error', err, 'Search failed.')
      );
    } finally {
      setFinding(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={tr('Állomáslogó kezelése', 'Manage station logo')}
    >
      <div className="modal">
        <div className="modal-header">
          <div>
            <h2>
              {tr('Állomáslogó', 'Station logo')}: {stationName || tr('(névtelen)', '(unnamed)')}
            </h2>
            <p className="muted small">
              {tr('Aktív konverzió', 'Active conversion')}: {options.size}×{options.size} px ·{' '}
              {options.fit} · {options.colorMode} ·{' '}
              {options.background ? options.background : tr('átlátszó', 'transparent')}
            </p>
          </div>
          <button
            type="button"
            className="alert-close"
            onClick={onClose}
            aria-label={tr('Ablak bezárása', 'Close dialog')}
          >
            ×
          </button>
        </div>

        <div className="modal-body">
          {error && <div className="alert alert-error">{error}</div>}

          <div className="logo-current-row">
            <div className="logo-checker logo-current-preview">
              {currentFilename ? (
                <img
                  src={logoFileUrl(currentFilename, logoRevision)}
                  alt={stationName}
                />
              ) : (
                <span className="muted small">{tr('Nincs', 'None')}</span>
              )}
            </div>
            <div className="logo-current-info">
              {currentFilename ? (
                <>
                  <div>
                    <span className="muted small">{tr('Fájlnév: ', 'Filename: ')}</span>
                    <code className="mono">{currentFilename}</code>
                  </div>
                  {typeof currentSize === 'number' && (
                    <div className="muted small">
                      {tr('Méret: ', 'Size: ')}
                      {formatBytes(currentSize)}
                    </div>
                  )}
                </>
              ) : (
                <div className="muted">
                  {tr(
                    'Ehhez az állomáshoz még nincs mentett logó.',
                    'No logo saved for this station yet.'
                  )}
                </div>
              )}
              <div className="logo-current-actions">
                <input
                  ref={fileRef}
                  type="file"
                  accept="image/png,image/jpeg,image/gif,image/webp,.ico"
                  hidden
                  onChange={(e) => void handleFileChange(e)}
                />
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={busy || !stationName.trim()}
                  onClick={() => fileRef.current?.click()}
                >
                  {tr('Helyi kép feltöltése…', 'Upload local image…')}
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busy || finding || !stationName.trim()}
                  onClick={() => void handleFindCandidates()}
                >
                  {finding ? tr('Keresés…', 'Searching…') : tr('Jelöltek keresése', 'Find candidates')}
                </button>
                {currentFilename && (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busy}
                    onClick={() => void handleDelete()}
                  >
                    {tr('Törlés', 'Delete')}
                  </button>
                )}
              </div>
              <span className="muted small">
                {tr(
                  'Támogatott formátumok: PNG, JPEG, WebP, GIF, ICO.',
                  'Supported formats: PNG, JPEG, WebP, GIF, ICO.'
                )}
              </span>
            </div>
          </div>

          <form className="logo-url-form" onSubmit={(e) => void handleUrlSubmit(e)}>
            <label className="field-label" htmlFor="logo-manual-url">
              {tr('Kézi kép URL letöltése és konvertálása', 'Download and convert from manual image URL')}
            </label>
            <div className="logo-url-row">
              <input
                id="logo-manual-url"
                type="url"
                className="cell-input mono"
                placeholder="https://example.org/logo.png"
                value={imageUrl}
                onChange={(e) => setImageUrl(e.target.value)}
                disabled={busy}
              />
              <button
                type="submit"
                className="btn btn-primary"
                disabled={busy || !imageUrl.trim() || !stationName.trim()}
              >
                {busy ? tr('Feldolgozás…', 'Processing…') : tr('Letöltés', 'Download')}
              </button>
            </div>
          </form>

          {candidates !== null && (
            <div className="logo-candidates-box">
              <strong>
                {tr(`Talált jelöltek (${candidates.length})`, `Found candidates (${candidates.length})`)}
              </strong>
              {candidates.length === 0 ? (
                <p className="muted small">
                  {tr(
                    'Nem található logójelölt ehhez az állomáshoz.',
                    'No logo candidates found for this station.'
                  )}
                </p>
              ) : (
                <ul className="logo-candidates-list">
                  {candidates.map((cand) => (
                    <li key={cand.url} className="logo-candidate-item">
                      <img
                        src={cand.url}
                        alt=""
                        className="logo-cand-img"
                        referrerPolicy="no-referrer"
                        onError={(e) => {
                          (e.currentTarget as HTMLImageElement).style.visibility = 'hidden';
                        }}
                      />
                      <div className="logo-cand-meta">
                        <div className="small">
                          <strong>{cand.label}</strong>{' '}
                          <span className="pill pill-source">
                            {LOGO_SOURCE_LABELS[lang][cand.source] ?? cand.source}
                          </span>{' '}
                          {cand.matchExact && (
                            <span className="pill pill-ok">{tr('Pontos', 'Exact')}</span>
                          )}{' '}
                          {cand.generic && (
                            <span className="pill pill-generic">{tr('Általános', 'Generic')}</span>
                          )}
                          <span className="muted"> · {cand.score} pt</span>
                          {cand.sizeHint ? (
                            <span className="muted"> · {cand.sizeHint}px</span>
                          ) : null}
                        </div>
                        <div className="mono small muted logo-cand-url">{cand.url}</div>
                      </div>
                      <button
                        type="button"
                        className="btn btn-sm btn-primary"
                        disabled={busy}
                        onClick={() => void importFromUrl(cand.url)}
                      >
                        {tr('Használat', 'Use')}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          <div className="modal-footer">
            <button type="button" className="btn" onClick={onClose} disabled={busy}>
              {tr('Bezárás', 'Close')}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
