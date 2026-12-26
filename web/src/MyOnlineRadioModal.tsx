import { useEffect, useRef, useState, type FormEvent } from 'react';
import { fetchMyOnlineRadioCountries, searchMyOnlineRadio } from './api';
import type { MyOnlineRadioCountry, MyOnlineRadioSearchResult } from './types';

interface MyOnlineRadioModalProps {
  open: boolean;
  initialQuery: string;
  targetLabel?: string;
  onClose: () => void;
  onSelectId?: (id: string, stationName: string) => void;
}

const FALLBACK_COUNTRIES: MyOnlineRadioCountry[] = [
  { code: 'HU', domain: 'https://myonlineradio.hu', firmwareCompatible: true },
  { code: 'DE', domain: 'https://myonlineradio.de', firmwareCompatible: false },
  { code: 'AT', domain: 'https://myonlineradio.at', firmwareCompatible: false },
  { code: 'SK', domain: 'https://myonlineradio.sk', firmwareCompatible: false },
  { code: 'RO', domain: 'https://myonlineradio.ro', firmwareCompatible: false },
  { code: 'PL', domain: 'https://myonlineradio.pl', firmwareCompatible: false },
  { code: 'CZ', domain: 'https://myonlineradio.cz', firmwareCompatible: false },
  { code: 'GB', domain: 'https://myonlineradio.co.uk', firmwareCompatible: false },
];

export function MyOnlineRadioModal({
  open,
  initialQuery,
  targetLabel,
  onClose,
  onSelectId,
}: MyOnlineRadioModalProps) {
  const [query, setQuery] = useState(initialQuery);
  const [country, setCountry] = useState('HU');
  const [countries, setCountries] = useState<MyOnlineRadioCountry[]>(FALLBACK_COUNTRIES);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<MyOnlineRadioSearchResult | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    if (!open) {
      abortRef.current?.abort();
      return;
    }
    setQuery(initialQuery);
    setError(null);
    setCopiedId(null);

    let cancelled = false;
    void fetchMyOnlineRadioCountries()
      .then((res) => {
        if (!cancelled && res.countries?.length) {
          setCountries(res.countries);
        }
      })
      .catch(() => {
        // fallback list already set
      });

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      cancelled = true;
      window.removeEventListener('keydown', onKeyDown);
    };
  }, [initialQuery, open, onClose]);

  if (!open) return null;

  const selectedCountryMeta = countries.find((c) => c.code === country);

  const runSearch = async (e: FormEvent) => {
    e.preventDefault();
    const trimmed = query.trim();
    if (!trimmed) {
      setError('Add meg az állomás nevét vagy egy MyOnlineRadio oldal URL-t.');
      return;
    }
    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;

    setLoading(true);
    setError(null);
    try {
      const res = await searchMyOnlineRadio(trimmed, country, 20, ctrl.signal);
      setResult(res);
    } catch (err) {
      if ((err as Error).name === 'AbortError') return;
      setResult(null);
      setError(err instanceof Error ? err.message : 'MyOnlineRadio keresés sikertelen.');
    } finally {
      if (abortRef.current === ctrl) {
        setLoading(false);
      }
    }
  };

  const handleCopy = async (id: string) => {
    try {
      await navigator.clipboard.writeText(id);
      setCopiedId(id);
      window.setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 1500);
    } catch {
      // ignore clipboard restrictions
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="presentation"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal" role="dialog" aria-modal="true" aria-labelledby="mor-modal-title">
        <div className="modal-header">
          <div>
            <h2 id="mor-modal-title">MyOnlineRadio ID kereső</h2>
            <p className="muted small">
              {targetLabel
                ? `Cél sor: ${targetLabel} — a kiválasztott 1–9 számjegyű ID az Undo stackbe kerül.`
                : 'Numerikus MetaSource ID keresése állomásnév vagy MyOnlineRadio oldal URL alapján.'}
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

        <div className="modal-body">
          <form className="search-form" onSubmit={(e) => void runSearch(e)}>
            <div className="mor-search-row">
              <label className="form-field search-field-wide">
                <span className="field-label">Állomásnév vagy MyOnlineRadio URL</span>
                <input
                  type="search"
                  className="cell-input"
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  placeholder="pl. Petőfi Rádió, Bartók, https://myonlineradio.hu/retro-radio"
                  autoFocus
                />
              </label>
              <label className="form-field">
                <span className="field-label">Ország</span>
                <select
                  className="cell-input"
                  value={country}
                  onChange={(e) => setCountry(e.target.value)}
                >
                  {countries.map((c) => (
                    <option key={c.code} value={c.code}>
                      {c.code} ({c.domain.replace(/^https?:\/\//, '')})
                      {c.firmwareCompatible ? ' ★' : ''}
                    </option>
                  ))}
                </select>
              </label>
              <div className="mor-submit-cell">
                <button type="submit" className="btn btn-primary" disabled={loading}>
                  {loading ? 'Keresés...' : 'Keresés'}
                </button>
              </div>
            </div>
          </form>

          {selectedCountryMeta && !selectedCountryMeta.firmwareCompatible && (
            <div className="alert alert-warning small" role="note">
              <span>
                Megjegyzés: a FusionBeat firmware jelenleg a{' '}
                <code>myonlineradio.hu/get-radio-list-songs</code> végpontot használja, ezért a
                másik ország domainjén talált ID-k nem biztos, hogy működnek az ESP32-n.
              </span>
            </div>
          )}

          {result?.warning && (
            <div className="alert alert-warning small" role="note">
              <span>{result.warning}</span>
            </div>
          )}

          {error && (
            <div className="alert alert-error" role="alert">
              <span>{error}</span>
            </div>
          )}

          {!result && !loading && !error && (
            <p className="empty">
              Írd be az állomás nevét (ékezetek nélkül is működik, pl. „petofi”), majd kattints a
              „Keresés” gombra.
            </p>
          )}

          {result && !loading && result.stations.length === 0 && !error && (
            <p className="empty">
              Nem található numerikus ID a(z) „{result.query}” keresésre ({result.domain}).
            </p>
          )}

          {result && result.stations.length > 0 && (
            <div className="modal-table-wrap">
              <table className="search-table">
                <thead>
                  <tr>
                    <th>ID</th>
                    <th>Állomás / Aktuális dalcím</th>
                    <th className="col-search-action">Művelet</th>
                  </tr>
                </thead>
                <tbody>
                  {result.stations.map((st) => (
                    <tr key={`${st.domain}-${st.id}`}>
                      <td className="mono mor-id-cell">
                        <strong>{st.id}</strong>
                      </td>
                      <td>
                        <div className="rb-station-head">
                          {st.logoUrl ? (
                            <img src={st.logoUrl} alt="" className="rb-favicon" loading="lazy" />
                          ) : (
                            <span className="rb-favicon rb-favicon-fallback" aria-hidden="true">
                              #
                            </span>
                          )}
                          <div>
                            <div className="rb-station-name">
                              {st.name || `ID ${st.id}`}
                              {st.exactMatch && (
                                <span className="meta-chip match-exact badge-inline">Pontos</span>
                              )}
                            </div>
                            {st.currentTitle && (
                              <div className="small muted">Most szól: {st.currentTitle}</div>
                            )}
                            {st.pageUrl && (
                              <div className="small mono muted rb-url">{st.pageUrl}</div>
                            )}
                          </div>
                        </div>
                      </td>
                      <td className="col-search-action">
                        <div className="row-actions">
                          {onSelectId && (
                            <button
                              type="button"
                              className="btn btn-sm btn-primary"
                              onClick={() => {
                                onSelectId(st.id, st.name);
                                onClose();
                              }}
                            >
                              Használ
                            </button>
                          )}
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => void handleCopy(st.id)}
                          >
                            {copiedId === st.id ? 'Másolva' : 'Másol'}
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
