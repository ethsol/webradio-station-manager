import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { searchRadioBrowser } from './api';
import {
  EQUALIZER_GENRES,
  type RadioBrowserStation,
  type Station,
  type StationField,
} from './types';
import { MAX_NAME_BYTES, MAX_URL_BYTES, validateStation } from './validation';

interface AddStationModalProps {
  open: boolean;
  existingUrls: string[];
  onClose: () => void;
  onAddStations: (stations: Station[]) => void;
  onOpenMyOnlineRadio: (initialQuery: string, onPick: (id: string) => void) => void;
}

type AddTab = 'radiobrowser' | 'manual';

function normalizeUrlForCompare(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  try {
    const u = new URL(trimmed);
    return u.toString().replace(/^(https?:\/\/[^/]+)/i, (m) => m.toLowerCase());
  } catch {
    return trimmed.toLowerCase();
  }
}

export function AddStationModal({
  open,
  existingUrls,
  onClose,
  onAddStations,
  onOpenMyOnlineRadio,
}: AddStationModalProps) {
  const [tab, setTab] = useState<AddTab>('radiobrowser');

  // Radio Browser state
  const [rbName, setRbName] = useState('');
  const [rbCountry, setRbCountry] = useState('');
  const [rbLanguage, setRbLanguage] = useState('');
  const [rbTag, setRbTag] = useState('');
  const [rbLimit, setRbLimit] = useState(25);
  const [rbOrder, setRbOrder] = useState<'votes' | 'clickcount' | 'name' | 'bitrate'>('votes');
  const [rbLoading, setRbLoading] = useState(false);
  const [rbError, setRbError] = useState<string | null>(null);
  const [rbResults, setRbResults] = useState<RadioBrowserStation[]>([]);
  const [rbSearched, setRbSearched] = useState(false);
  const [rbSelected, setRbSelected] = useState<Set<string>>(() => new Set());
  const [brokenFavicons, setBrokenFavicons] = useState<Set<string>>(() => new Set());
  const abortRef = useRef<AbortController | null>(null);

  // Manual URL form state
  const [manualName, setManualName] = useState('');
  const [manualUrl, setManualUrl] = useState('https://');
  const [manualFavorite, setManualFavorite] = useState(false);
  const [manualGenre, setManualGenre] = useState('');
  const [manualMetaSource, setManualMetaSource] = useState('');
  const [manualTouched, setManualTouched] = useState(false);

  const normalizedExisting = useMemo(() => {
    const set = new Set<string>();
    for (const u of existingUrls) {
      const n = normalizeUrlForCompare(u);
      if (n) set.add(n);
    }
    return set;
  }, [existingUrls]);

  useEffect(() => {
    if (!open) {
      abortRef.current?.abort();
      return;
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose]);

  const manualStation = useMemo<Station>(
    () => ({
      name: manualName.trim(),
      url: manualUrl.trim(),
      favorite: manualFavorite,
      genre: manualGenre,
      metaSource: manualMetaSource.trim(),
    }),
    [manualFavorite, manualGenre, manualMetaSource, manualName, manualUrl]
  );

  const manualIssues = useMemo(() => validateStation(0, manualStation), [manualStation]);
  const manualHasErrors = manualIssues.some((i) => i.severity === 'error');
  const manualDuplicate = useMemo(() => {
    const norm = normalizeUrlForCompare(manualStation.url);
    return Boolean(norm && normalizedExisting.has(norm));
  }, [manualStation.url, normalizedExisting]);

  const manualFieldError = (field: StationField): string | undefined => {
    if (!manualTouched) {
      // Still show live errors on META / URL once the user types something meaningful
      if (field === 'url' && (manualUrl === 'https://' || manualUrl === '')) return undefined;
      if (field === 'name' && manualName === '') return undefined;
    }
    const errs = manualIssues.filter((i) => i.field === field && i.severity === 'error');
    if (errs.length === 0) return undefined;
    return errs.map((e) => e.message).join(' ');
  };

  if (!open) return null;

  const runSearch = async (e?: FormEvent) => {
    e?.preventDefault();
    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;

    setRbLoading(true);
    setRbError(null);
    setRbSearched(true);
    setRbSelected(new Set());
    try {
      const res = await searchRadioBrowser(
        {
          name: rbName,
          country: rbCountry,
          language: rbLanguage,
          tag: rbTag,
          limit: rbLimit,
          order: rbOrder,
          hidebroken: true,
        },
        ctrl.signal
      );
      setRbResults(res.stations ?? []);
    } catch (err) {
      if ((err as Error).name === 'AbortError') return;
      setRbError(err instanceof Error ? err.message : 'Radio Browser keresés sikertelen.');
      setRbResults([]);
    } finally {
      if (abortRef.current === ctrl) {
        setRbLoading(false);
      }
    }
  };

  const toStation = (item: RadioBrowserStation): Station => ({
    name: item.name,
    url: item.url,
    favorite: false,
    genre: '',
    metaSource: '',
  });

  const handleAddSingle = (item: RadioBrowserStation) => {
    onAddStations([toStation(item)]);
  };

  const toggleSelected = (key: string) => {
    setRbSelected((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  const handleAddSelected = () => {
    const picked = rbResults.filter((item) => rbSelected.has(item.id || item.url));
    if (picked.length === 0) return;
    onAddStations(picked.map(toStation));
    setRbSelected(new Set());
  };

  const handleManualSubmit = (e: FormEvent) => {
    e.preventDefault();
    setManualTouched(true);
    if (manualHasErrors) return;
    onAddStations([manualStation]);
    setManualName('');
    setManualUrl('https://');
    setManualFavorite(false);
    setManualGenre('');
    setManualMetaSource('');
    setManualTouched(false);
    onClose();
  };

  const nameErr = manualFieldError('name');
  const urlErr = manualFieldError('url');
  const metaErr = manualFieldError('metaSource');

  return (
    <div
      className="modal-backdrop"
      role="presentation"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        className="modal modal-wide"
        role="dialog"
        aria-modal="true"
        aria-labelledby="add-station-title"
      >
        <div className="modal-header">
          <div>
            <h2 id="add-station-title">Állomás hozzáadása</h2>
            <p className="muted small">
              Keress a Radio Browser katalógusában, vagy add meg közvetlenül a stream URL-t.
            </p>
          </div>
          <button
            type="button"
            className="icon-btn"
            onClick={onClose}
            aria-label="Ablak bezárása"
          >
            ✕
          </button>
        </div>

        <div className="modal-tabs" role="tablist" aria-label="Hozzáadás módja">
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'radiobrowser'}
            className={`tab-btn ${tab === 'radiobrowser' ? 'tab-active' : ''}`}
            onClick={() => setTab('radiobrowser')}
          >
            Radio Browser kereső
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === 'manual'}
            className={`tab-btn ${tab === 'manual' ? 'tab-active' : ''}`}
            onClick={() => setTab('manual')}
          >
            Manuális URL
          </button>
        </div>

        {tab === 'radiobrowser' ? (
          <div className="modal-body">
            <form className="search-form" onSubmit={(e) => void runSearch(e)}>
              <div className="search-grid">
                <label className="form-field search-field-wide">
                  <span className="field-label">Állomás neve</span>
                  <input
                    type="search"
                    className="cell-input"
                    value={rbName}
                    onChange={(e) => setRbName(e.target.value)}
                    placeholder="pl. Petőfi, Bartók, SomaFM, Jazz..."
                    autoFocus
                  />
                </label>
                <label className="form-field">
                  <span className="field-label">Ország / kód</span>
                  <input
                    type="text"
                    className="cell-input"
                    value={rbCountry}
                    onChange={(e) => setRbCountry(e.target.value)}
                    placeholder="pl. Hungary vagy HU"
                  />
                </label>
                <label className="form-field">
                  <span className="field-label">Nyelv</span>
                  <input
                    type="text"
                    className="cell-input"
                    value={rbLanguage}
                    onChange={(e) => setRbLanguage(e.target.value)}
                    placeholder="pl. hungarian, english"
                  />
                </label>
                <label className="form-field">
                  <span className="field-label">Tag / műfaj</span>
                  <input
                    type="text"
                    className="cell-input"
                    value={rbTag}
                    onChange={(e) => setRbTag(e.target.value)}
                    placeholder="pl. rock, jazz, classical"
                  />
                </label>
                <label className="form-field">
                  <span className="field-label">Rendezés</span>
                  <select
                    className="cell-input"
                    value={rbOrder}
                    onChange={(e) =>
                      setRbOrder(e.target.value as 'votes' | 'clickcount' | 'name' | 'bitrate')
                    }
                  >
                    <option value="votes">Szavazatok</option>
                    <option value="clickcount">Népszerűség</option>
                    <option value="bitrate">Bitráta</option>
                    <option value="name">Név (A–Z)</option>
                  </select>
                </label>
                <label className="form-field">
                  <span className="field-label">Limit</span>
                  <input
                    type="number"
                    className="cell-input"
                    min={1}
                    max={100}
                    value={rbLimit}
                    onChange={(e) => {
                      const n = Number(e.target.value);
                      if (Number.isFinite(n)) {
                        setRbLimit(Math.min(100, Math.max(1, Math.round(n))));
                      }
                    }}
                  />
                </label>
              </div>
              <div className="search-actions">
                <button type="submit" className="btn btn-primary" disabled={rbLoading}>
                  {rbLoading ? 'Keresés...' : 'Keresés'}
                </button>
                <button
                  type="button"
                  className="btn"
                  disabled={rbSelected.size === 0}
                  onClick={handleAddSelected}
                >
                  Kijelöltek hozzáadása ({rbSelected.size})
                </button>
                <span className="muted small">
                  {rbSearched && !rbLoading ? `${rbResults.length} találat` : 'A meglévő URL-ek duplikátumként jelölve lesznek.'}
                </span>
              </div>
            </form>

            {rbError && (
              <div className="alert alert-error" role="alert">
                <span>{rbError}</span>
              </div>
            )}

            {!rbSearched && !rbLoading && (
              <p className="empty">
                Add meg az állomás nevét, országát, nyelvét vagy műfaját, majd kattints a „Keresés”
                gombra.
              </p>
            )}

            {rbSearched && !rbLoading && !rbError && rbResults.length === 0 && (
              <p className="empty">Nincs a szűrőknek megfelelő találat a Radio Browser adatbázisban.</p>
            )}

            {rbResults.length > 0 && (
              <div className="modal-table-wrap">
                <table className="search-table">
                  <thead>
                    <tr>
                      <th className="col-check">Vál.</th>
                      <th>Állomás / URL</th>
                      <th>Formátum</th>
                      <th>Ország / Tag-ek</th>
                      <th className="col-search-action">Művelet</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rbResults.map((item) => {
                      const key = item.id || item.url;
                      const isDup = normalizedExisting.has(normalizeUrlForCompare(item.url));
                      const isChecked = rbSelected.has(key);
                      const showIcon = item.favicon && !brokenFavicons.has(item.favicon);

                      return (
                        <tr
                          key={key}
                          className={`${isChecked ? 'row-selected' : ''} ${isDup ? 'row-duplicate' : ''}`}
                        >
                          <td className="col-check">
                            <input
                              type="checkbox"
                              checked={isChecked}
                              disabled={!item.valid}
                              onChange={() => toggleSelected(key)}
                              aria-label={`${item.name} kijelölése`}
                            />
                          </td>
                          <td>
                            <div className="rb-station-head">
                              {showIcon ? (
                                <img
                                  src={item.favicon}
                                  alt=""
                                  className="rb-favicon"
                                  loading="lazy"
                                  onError={() =>
                                    setBrokenFavicons((prev) => new Set(prev).add(item.favicon))
                                  }
                                />
                              ) : (
                                <span className="rb-favicon rb-favicon-fallback" aria-hidden="true">
                                  ♪
                                </span>
                              )}
                              <div>
                                <div className="rb-station-name">
                                  {item.name}
                                  {isDup && (
                                    <span className="meta-chip status-unverified badge-inline">
                                      Már a listában
                                    </span>
                                  )}
                                  {!item.valid && (
                                    <span className="meta-chip status-offline badge-inline">
                                      Hibás URL
                                    </span>
                                  )}
                                </div>
                                <div className="mono small muted rb-url">{item.url}</div>
                                {item.issue && <div className="field-error">{item.issue}</div>}
                              </div>
                            </div>
                          </td>
                          <td className="small mono">
                            <div>{item.codec || '—'}</div>
                            <div className="muted">
                              {item.bitrate > 0 ? `${item.bitrate} kbps` : '—'}
                            </div>
                          </td>
                          <td className="small">
                            <div>
                              {item.country || item.countryCode || '—'}
                              {item.language ? ` · ${item.language}` : ''}
                            </div>
                            {item.tags.length > 0 && (
                              <div className="tag-list">
                                {item.tags.slice(0, 4).map((t) => (
                                  <span key={t} className="tag-chip">
                                    {t}
                                  </span>
                                ))}
                              </div>
                            )}
                          </td>
                          <td className="col-search-action">
                            <button
                              type="button"
                              className="btn btn-sm btn-primary"
                              onClick={() => handleAddSingle(item)}
                              disabled={!item.valid}
                              title={
                                isDup
                                  ? 'Ez az URL már szerepel a listában, de újra hozzáadható'
                                  : 'Hozzáadás a listához (Undo stackbe kerül)'
                              }
                            >
                              {isDup ? '+ Újra' : '+ Hozzáad'}
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        ) : (
          <form className="modal-body manual-form" onSubmit={handleManualSubmit}>
            <div className="manual-grid">
              <label className="form-field">
                <span className="field-label">Állomás neve *</span>
                <input
                  type="text"
                  className={`cell-input ${nameErr ? 'input-invalid' : ''}`}
                  value={manualName}
                  onChange={(e) => setManualName(e.target.value)}
                  onBlur={() => setManualTouched(true)}
                  placeholder="pl. Petőfi Rádió"
                  maxLength={MAX_NAME_BYTES * 2}
                  autoFocus
                />
                {nameErr && <span className="field-error">{nameErr}</span>}
              </label>

              <label className="form-field">
                <span className="field-label">Stream URL *</span>
                <input
                  type="text"
                  className={`cell-input mono ${urlErr ? 'input-invalid' : ''}`}
                  value={manualUrl}
                  onChange={(e) => setManualUrl(e.target.value)}
                  onBlur={() => setManualTouched(true)}
                  placeholder="https://example.org/stream.mp3"
                  title={`http:// vagy https://, max. ${MAX_URL_BYTES} ASCII karakter`}
                />
                {urlErr && <span className="field-error">{urlErr}</span>}
                {!urlErr && manualDuplicate && (
                  <span className="field-warning">
                    Figyelem: ez a stream URL már szerepel a jelenlegi listában.
                  </span>
                )}
              </label>

              <div className="manual-row">
                <label className="form-field">
                  <span className="field-label">Műfaj (EQ)</span>
                  <select
                    className="cell-input"
                    value={manualGenre}
                    onChange={(e) => setManualGenre(e.target.value)}
                  >
                    <option value="">(üres)</option>
                    {EQUALIZER_GENRES.filter((g) => g !== '').map((genre) => (
                      <option key={genre} value={genre}>
                        {genre}
                      </option>
                    ))}
                  </select>
                </label>

                <label className="form-field checkbox-field">
                  <span className="field-label">Kedvenc</span>
                  <span className="checkbox-inline">
                    <input
                      type="checkbox"
                      checked={manualFavorite}
                      onChange={(e) => setManualFavorite(e.target.checked)}
                    />
                    <span>{manualFavorite ? 'Igen (1)' : 'Nem (0)'}</span>
                  </span>
                </label>
              </div>

              <div className="form-field">
                <span className="field-label">META ID / URL (opcionális)</span>
                <div className="meta-input-group">
                  <input
                    type="text"
                    className={`cell-input mono ${metaErr ? 'input-invalid' : ''}`}
                    value={manualMetaSource}
                    onChange={(e) => setManualMetaSource(e.target.value)}
                    onBlur={() => setManualTouched(true)}
                    placeholder="Üres (beágyazott) / 198 / https://.../status-json.xsl"
                  />
                  <button
                    type="button"
                    className="btn"
                    onClick={() =>
                      onOpenMyOnlineRadio(manualName.trim(), (id) => setManualMetaSource(id))
                    }
                    title="MyOnlineRadio ID keresése"
                  >
                    ID kereső
                  </button>
                </div>
                {metaErr && <span className="field-error">{metaErr}</span>}
                <span className="muted small">
                  Üres: beágyazott ICY/Ogg · 1–9 számjegy: MyOnlineRadio ID · Icecast status-json URL
                  (max. 255 ASCII, szóközök %20-ként, # és credentials nélkül).
                </span>
              </div>
            </div>

            <div className="modal-footer">
              <button type="button" className="btn" onClick={onClose}>
                Mégse
              </button>
              <button
                type="submit"
                className="btn btn-primary"
                disabled={manualHasErrors}
              >
                Hozzáadás a listához
              </button>
            </div>
          </form>
        )}
      </div>
    </div>
  );
}
