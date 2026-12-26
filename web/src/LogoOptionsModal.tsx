import { useEffect, useRef, useState, type ChangeEvent } from 'react';
import { previewLogo, saveLogoOptions, type LogoPreviewResponse } from './api';
import {
  DEFAULT_LOGO_OPTIONS,
  LOGO_COLOR_MODE_LABELS,
  LOGO_SIZE_PRESETS,
  type LogoColorMode,
  type LogoFitMode,
  type LogoLimits,
  type LogoOptions,
} from './types';

interface LogoOptionsModalProps {
  open: boolean;
  initialOptions: LogoOptions;
  limits: LogoLimits | null;
  onClose: () => void;
  onSaved: (opts: LogoOptions) => void;
}

async function createSampleLogoFile(): Promise<File> {
  const canvas = document.createElement('canvas');
  canvas.width = 256;
  canvas.height = 192;
  const ctx = canvas.getContext('2d');
  if (ctx) {
    const grad = ctx.createLinearGradient(0, 0, 256, 192);
    grad.addColorStop(0, '#0284c7');
    grad.addColorStop(0.55, '#1d4ed8');
    grad.addColorStop(1, '#7c3aed');
    ctx.fillStyle = grad;
    ctx.beginPath();
    ctx.roundRect(12, 12, 232, 168, 32);
    ctx.fill();

    ctx.strokeStyle = 'rgba(255,255,255,0.45)';
    ctx.lineWidth = 4;
    ctx.stroke();

    ctx.fillStyle = '#ffffff';
    ctx.font = 'bold 58px system-ui, sans-serif';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.fillText('FB', 128, 88);

    ctx.font = '600 22px system-ui, sans-serif';
    ctx.fillStyle = '#bae6fd';
    ctx.fillText('RADIO', 128, 138);
  }
  const blob = await new Promise<Blob>((resolve, reject) => {
    canvas.toBlob((b) => (b ? resolve(b) : reject(new Error('Sample hiba'))), 'image/png');
  });
  return new File([blob], 'sample.png', { type: 'image/png' });
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  return `${(bytes / 1024).toFixed(1)} KiB`;
}

export function LogoOptionsModal({
  open,
  initialOptions,
  limits,
  onClose,
  onSaved,
}: LogoOptionsModalProps) {
  const [opts, setOpts] = useState<LogoOptions>(initialOptions);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [sampleFile, setSampleFile] = useState<File | null>(null);
  const [sampleUrl, setSampleUrl] = useState<string | null>(null);
  const [preview, setPreview] = useState<LogoPreviewResponse | null>(null);
  const [previewUrl, setPreviewUrl] = useState<string | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);
  const [previewError, setPreviewError] = useState<string | null>(null);

  const fileInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!open) return;
    setOpts(initialOptions);
    setError(null);
    if (!sampleFile) {
      let active = true;
      void createSampleLogoFile().then((f) => {
        if (active) setSampleFile(f);
      });
      return () => {
        active = false;
      };
    }
  }, [open, initialOptions, sampleFile]);

  useEffect(() => {
    if (!sampleFile) return;
    const url = URL.createObjectURL(sampleFile);
    setSampleUrl(url);
    return () => URL.revokeObjectURL(url);
  }, [sampleFile]);

  useEffect(() => {
    if (!open || !sampleFile) return;
    let cancelled = false;
    const timer = window.setTimeout(() => {
      setPreviewLoading(true);
      setPreviewError(null);
      void previewLogo(sampleFile, opts)
        .then((res) => {
          if (cancelled) return;
          const nextUrl = URL.createObjectURL(res.blob);
          setPreview(res);
          setPreviewUrl((prev) => {
            if (prev) URL.revokeObjectURL(prev);
            return nextUrl;
          });
        })
        .catch((err) => {
          if (cancelled) return;
          setPreviewError(err instanceof Error ? err.message : 'Előnézet hiba.');
        })
        .finally(() => {
          if (!cancelled) setPreviewLoading(false);
        });
    }, 180);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [open, sampleFile, opts]);

  useEffect(() => {
    return () => {
      if (previewUrl) URL.revokeObjectURL(previewUrl);
    };
  }, [previewUrl]);

  if (!open) return null;

  const maxDim = limits?.maxDimension ?? 256;
  const maxBytes = limits?.maxFileBytes ?? 256 * 1024;
  const sizePct = preview ? Math.min(100, Math.round((preview.sizeBytes / maxBytes) * 100)) : 0;

  const handleSamplePick = (e: ChangeEvent<HTMLInputElement>) => {
    const f = e.target.files?.[0];
    e.target.value = '';
    if (f) setSampleFile(f);
  };

  const handleSave = async () => {
    setSaving(true);
    setError(null);
    try {
      const res = await saveLogoOptions(opts);
      onSaved(res.options);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Mentés sikertelen.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-label="Logo options">
      <div className="modal modal-wide">
        <div className="modal-header">
          <div>
            <h2>Logo options – Képfeldolgozó beállítások</h2>
            <p className="muted">
              FusionBeat firmware szabvány: PNG (<code>lodepng_decode32</code>), max. {maxDim}×
              {maxDim} px, max. {formatBytes(maxBytes)}, <code>map.csv</code> TSV párosítás.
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

          <div className="logo-options-layout">
            <div className="logo-options-form">
              <div className="form-field">
                <label className="field-label" htmlFor="logo-size-input">
                  Kimeneti méret: <strong>{opts.size}×{opts.size} px</strong> (firmware megjelenítés:{' '}
                  {limits?.artworkDimension ?? 136}×{limits?.artworkDimension ?? 136} px)
                </label>
                <input
                  id="logo-size-input"
                  type="range"
                  min={32}
                  max={maxDim}
                  step={4}
                  value={opts.size}
                  onChange={(e) =>
                    setOpts((prev) => ({ ...prev, size: Number(e.target.value) }))
                  }
                />
                <div className="logo-presets">
                  {LOGO_SIZE_PRESETS.map((sz) => (
                    <button
                      key={sz}
                      type="button"
                      className={`btn btn-sm ${opts.size === sz ? 'btn-primary' : ''}`}
                      onClick={() => setOpts((prev) => ({ ...prev, size: sz }))}
                    >
                      {sz}px
                    </button>
                  ))}
                </div>
              </div>

              <div className="form-field">
                <label className="field-label" htmlFor="logo-fit-select">
                  Átméretezés / illesztés
                </label>
                <select
                  id="logo-fit-select"
                  className="select"
                  value={opts.fit}
                  onChange={(e) =>
                    setOpts((prev) => ({ ...prev, fit: e.target.value as LogoFitMode }))
                  }
                >
                  <option value="contain">Arányos illesztés (contain – középre igazítva)</option>
                  <option value="cover">Négyzet kitöltés (cover – szélek vágásával)</option>
                  <option value="stretch">Pontos négyzetre nyújtás (stretch)</option>
                </select>
              </div>

              <div className="form-field">
                <label className="field-label" htmlFor="logo-color-select">
                  Színmélység / PNG formátum
                </label>
                <select
                  id="logo-color-select"
                  className="select"
                  value={opts.colorMode}
                  onChange={(e) =>
                    setOpts((prev) => ({
                      ...prev,
                      colorMode: e.target.value as LogoColorMode,
                    }))
                  }
                >
                  {(Object.keys(LOGO_COLOR_MODE_LABELS) as LogoColorMode[]).map((mode) => (
                    <option key={mode} value={mode}>
                      {LOGO_COLOR_MODE_LABELS[mode]}
                    </option>
                  ))}
                </select>
              </div>

              <div className="form-field">
                <label className="field-label" htmlFor="logo-quality-input">
                  Minőség / tömörítés: <strong>{opts.quality}%</strong>
                  <span className="muted small">
                    {' '}
                    (70%+ esetén enyhe Floyd-Steinberg dithering fotókhoz)
                  </span>
                </label>
                <input
                  id="logo-quality-input"
                  type="range"
                  min={10}
                  max={100}
                  step={5}
                  value={opts.quality}
                  onChange={(e) =>
                    setOpts((prev) => ({ ...prev, quality: Number(e.target.value) }))
                  }
                />
              </div>

              <div className="form-field">
                <span className="field-label">Háttér</span>
                <div className="logo-bg-row">
                  <label className="checkbox-inline">
                    <input
                      type="checkbox"
                      checked={opts.background === ''}
                      onChange={(e) =>
                        setOpts((prev) => ({
                          ...prev,
                          background: e.target.checked ? '' : '#0f141b',
                        }))
                      }
                    />
                    Átlátszó háttér
                  </label>
                  {opts.background !== '' && (
                    <div className="logo-color-picker">
                      <input
                        type="color"
                        value={opts.background}
                        aria-label="Háttérszín"
                        onChange={(e) =>
                          setOpts((prev) => ({ ...prev, background: e.target.value }))
                        }
                      />
                      <span className="mono small">{opts.background}</span>
                    </div>
                  )}
                </div>
              </div>

              <div className="logo-reset-row">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => setOpts(DEFAULT_LOGO_OPTIONS)}
                >
                  Alapértelmezés (136px, 256 szín)
                </button>
              </div>
            </div>

            <div className="logo-preview-box">
              <div className="logo-preview-header">
                <strong>Élő előnézet</strong>
                <div>
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept="image/png,image/jpeg,image/gif,image/webp,.ico"
                    hidden
                    onChange={handleSamplePick}
                  />
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => fileInputRef.current?.click()}
                  >
                    Tesztkép választása…
                  </button>
                </div>
              </div>

              <div className="logo-preview-compare">
                <div className="logo-preview-card">
                  <span className="small muted">Eredeti</span>
                  <div className="logo-checker">
                    {sampleUrl ? (
                      <img src={sampleUrl} alt="Eredeti minta" />
                    ) : (
                      <span className="muted small">…</span>
                    )}
                  </div>
                </div>
                <div className="logo-preview-card">
                  <span className="small muted">
                    Konvertált PNG {previewLoading ? '(…)' : ''}
                  </span>
                  <div className="logo-checker">
                    {previewUrl ? (
                      <img src={previewUrl} alt="Konvertált előnézet" />
                    ) : (
                      <span className="muted small">…</span>
                    )}
                  </div>
                </div>
              </div>

              {previewError && <div className="alert alert-error">{previewError}</div>}

              {preview && (
                <div className="logo-preview-stats">
                  <div>
                    <span className="muted small">Méret:</span>{' '}
                    <strong className="mono">
                      {preview.width}×{preview.height} px
                    </strong>
                    {preview.sourceSize && (
                      <span className="muted small"> (forrás: {preview.sourceSize})</span>
                    )}
                  </div>
                  <div>
                    <span className="muted small">Formátum:</span>{' '}
                    <strong className="mono">{preview.colorMode}</strong>
                    {preview.paletteColors > 0 && (
                      <span className="muted small"> ({preview.paletteColors} szín)</span>
                    )}
                  </div>
                  <div>
                    <span className="muted small">Fájlméret:</span>{' '}
                    <strong className="mono">
                      {formatBytes(preview.sizeBytes)} / {formatBytes(maxBytes)}
                    </strong>
                    <div className="progress-track logo-size-bar">
                      <div
                        className={`progress-fill ${sizePct > 90 ? 'progress-warn' : ''}`}
                        style={{ width: `${Math.max(2, sizePct)}%` }}
                      />
                    </div>
                  </div>
                  {preview.adjusted && (
                    <div className="field-warning">
                      A kép a 256 KiB firmware limit miatt automatikusan tovább lett tömörítve.
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>

          <div className="modal-footer">
            <button type="button" className="btn" onClick={onClose} disabled={saving}>
              Mégse
            </button>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void handleSave()}
              disabled={saving}
            >
              {saving ? 'Mentés…' : 'Beállítások mentése'}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
