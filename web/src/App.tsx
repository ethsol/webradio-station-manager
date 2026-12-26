import { useCallback, useEffect, useState } from 'react';
import type { HealthResponse, RadioStatus, Station, StationsResponse } from './types';

function formatUptime(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (h > 0) return `${h}ó ${m}p ${rem}mp`;
  if (m > 0) return `${m}p ${rem}mp`;
  return `${rem}mp`;
}

async function fetchJson<T>(url: string): Promise<T> {
  const res = await fetch(url, { cache: 'no-store' });
  if (!res.ok) {
    throw new Error(`${url} -> HTTP ${res.status}`);
  }
  return (await res.json()) as T;
}

export function App() {
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [radioStatus, setRadioStatus] = useState<RadioStatus | null>(null);
  const [stations, setStations] = useState<Station[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [lastLoaded, setLastLoaded] = useState<Date | null>(null);

  const loadData = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [h, s, list] = await Promise.all([
        fetchJson<HealthResponse>('/api/health'),
        fetchJson<RadioStatus>('/api/radio/status'),
        fetchJson<StationsResponse>('/api/radio/stations'),
      ]);
      setHealth(h);
      setRadioStatus(s);
      setStations(list.stations ?? []);
      setLastLoaded(new Date());
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Ismeretlen hiba az API elérésekor');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const isHealthy = health?.status === 'ok';

  return (
    <div className="page">
      <header className="header">
        <div>
          <p className="eyebrow">FusionBeat · 1. Fázis – Alap váz</p>
          <h1>Web Station Manager</h1>
        </div>
        <div className="header-actions">
          <span className={`pill ${isHealthy ? 'pill-ok' : 'pill-warn'}`}>
            {loading && !health ? 'Csatlakozás...' : isHealthy ? 'Backend OK' : 'Hiba'}
          </span>
          <button type="button" className="btn" onClick={() => void loadData()} disabled={loading}>
            {loading ? 'Frissítés...' : 'Frissítés'}
          </button>
        </div>
      </header>

      {error && (
        <div className="alert" role="alert">
          <strong>Kapcsolati hiba:</strong> {error}
        </div>
      )}

      <section className="grid" aria-label="Rendszerállapot">
        <article className="card">
          <span className="card-label">API / Health</span>
          <strong className="card-value">{health ? health.status.toUpperCase() : '—'}</strong>
          <span className="card-meta">
            Verzió: {health?.version ?? '—'} · Uptime: {health ? formatUptime(health.uptimeSeconds) : '—'}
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
          <span className="card-label">Mock állomások</span>
          <strong className="card-value">{radioStatus?.stationCount ?? 0}</strong>
          <span className="card-meta">Logók: {radioStatus?.logoCount ?? 0} db</span>
        </article>
      </section>

      <section className="panel" aria-label="Mock rádiólista">
        <div className="panel-header">
          <div>
            <h2>Mock rádiólista</h2>
            <p className="muted">
              Forrás: <code>{radioStatus?.target ?? '—'}</code>
            </p>
          </div>
          {lastLoaded && (
            <span className="muted small">
              Frissítve: {lastLoaded.toLocaleTimeString('hu-HU')}
            </span>
          )}
        </div>

        {stations.length === 0 ? (
          <p className="empty">A mock rádiólista jelenleg üres.</p>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>#</th>
                  <th>Név</th>
                  <th>Műfaj</th>
                  <th>META forrás</th>
                  <th>Stream URL</th>
                  <th>Kedvenc</th>
                </tr>
              </thead>
              <tbody>
                {stations.map((station, idx) => (
                  <tr key={`${station.name}-${idx}`}>
                    <td className="mono">{idx + 1}</td>
                    <td className="strong">{station.name}</td>
                    <td>{station.genre || '—'}</td>
                    <td className="mono small">{station.metaSource || 'Beágyazott (ICY/Ogg)'}</td>
                    <td className="mono url">{station.url}</td>
                    <td>{station.favorite ? '★' : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <footer className="footer">
        Alapváz (`cmd/server`, `internal/radio`, `internal/api`, `go:embed`). A FusionBeat V3
        szerkesztő, META Manager, logó-átalakító és Radio Browser kereső a következő lépésekben
        érkezik.
      </footer>
    </div>
  );
}
