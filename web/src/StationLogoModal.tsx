import { useEffect, useRef, useState, type ChangeEvent, type FormEvent } from 'react';
import {
  deleteStationLogo,
  fetchLogoCandidates,
  importStationLogoFromUrl,
  logoFileUrl,
  uploadStationLogo,
} from './api';
import type { LogoCandidate, LogoOptions, LogoSourceKind } from './types';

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

const SOURCE_LABELS: Record<LogoSourceKind, string> = {
  radio_browser: 'Radio Browser',
  myonlineradio: 'MyOnlineRadio',
  image_search: 'Képkereső',
  html_meta: 'Weboldal',
  origin_icon: 'Hoszt ikon',
  manual_url: 'Kézi URL',
  upload: 'Feltöltés',
};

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
        `„${stationName}” logó feltöltve: ${res.filename} (${res.process.width}×${res.process.height}, ${formatBytes(res.process.sizeBytes)}).`
      );
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Feltöltés sikertelen.');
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
        `„${stationName}” logó letöltve és konvertálva: ${res.filename} (${res.process.width}×${res.process.height}, ${formatBytes(res.process.sizeBytes)}).`
      );
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'URL letöltés sikertelen.');
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async () => {
    setBusy(true);
    setError(null);
    try {
      const res = await deleteStationLogo(stationName);
      onChanged(`„${stationName}” logó eltávolítva (${res.removedFilename}).`);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Törlés sikertelen.');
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
      setError(err instanceof Error ? err.message : 'Keresés sikertelen.');
    } finally {
      setFinding(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="Állomáslogó kezelése"
    >
      <div className="modal">
        <div className="modal-header">
          <div>
            <h2>Állomáslogó: {stationName || '(névtelen)'}</h2>
            <p className="muted small">
              Aktív konverzió: {options.size}×{options.size} px · {options.fit} ·{' '}
              {options.colorMode} · {options.background ? options.background : 'átlátszó'}
            </p>
          </div>
          <button
            type="button"
            className="alert-close"
            onClick={onClose}
            aria-label="Ablak bezárása"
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
                <span className="muted small">Nincs</span>
              )}
            </div>
            <div className="logo-current-info">
              {currentFilename ? (
                <>
                  <div>
                    <span className="muted small">Fájlnév: </span>
                    <code className="mono">{currentFilename}</code>
                  </div>
                  {typeof currentSize === 'number' && (
                    <div className="muted small">Méret: {formatBytes(currentSize)}</div>
                  )}
                </>
              ) : (
                <div className="muted">Ehhez az állomáshoz még nincs mentett logó.</div>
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
                  Helyi kép feltöltése…
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busy || finding || !stationName.trim()}
                  onClick={() => void handleFindCandidates()}
                >
                  {finding ? 'Keresés…' : 'Jelöltek keresése'}
                </button>
                {currentFilename && (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busy}
                    onClick={() => void handleDelete()}
                  >
                    Törlés
                  </button>
                )}
              </div>
              <span className="muted small">
                Támogatott formátumok: PNG, JPEG, WebP (böngészőben konvertálva), GIF, ICO.
              </span>
            </div>
          </div>

          <form className="logo-url-form" onSubmit={(e) => void handleUrlSubmit(e)}>
            <label className="field-label" htmlFor="logo-manual-url">
              Kézi kép URL letöltése és konvertálása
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
                {busy ? 'Feldolgozás…' : 'Letöltés'}
              </button>
            </div>
          </form>

          {candidates !== null && (
            <div className="logo-candidates-box">
              <strong>Talált jelöltek ({candidates.length})</strong>
              {candidates.length === 0 ? (
                <p className="muted small">Nem található logójelölt ehhez az állomáshoz.</p>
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
                            {SOURCE_LABELS[cand.source] ?? cand.source}
                          </span>{' '}
                          {cand.matchExact && <span className="pill pill-ok">Pontos</span>}{' '}
                          {cand.generic && (
                            <span className="pill pill-generic">Általános</span>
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
                        Használat
                      </button>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          )}

          <div className="modal-footer">
            <button type="button" className="btn" onClick={onClose} disabled={busy}>
              Bezárás
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
