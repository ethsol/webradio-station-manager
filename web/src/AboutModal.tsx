import { useEffect } from 'react';
import { useI18n } from './i18n';

interface AboutModalProps {
  open: boolean;
  version?: string;
  onClose: () => void;
}

const REPO_URL = 'https://github.com/ethsol/webradio-station-manager';
const AUTHOR_URL = 'https://github.com/ethsol';
const FUSIONBEAT_URL = 'https://github.com/SimZs/FusionBeat';

export function AboutModal({ open, version, onClose }: AboutModalProps) {
  const { tr } = useI18n();

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onClose]);

  if (!open) return null;

  const displayVersion = version ? `v${version}` : '—';

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="about-modal-title"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="modal about-modal">
        <div className="modal-header">
          <div>
            <h2 id="about-modal-title">
              {tr('Névjegy — WebRadio Station Manager', 'About — WebRadio Station Manager')}
            </h2>
            <p className="muted small about-subtitle">
              {tr('Verzió', 'Version')}: <span className="mono">{displayVersion}</span> ·{' '}
              {tr('Független, cross-platform Go + React eszköz', 'Independent cross-platform Go + React tool')}
            </p>
          </div>
          <button
            type="button"
            className="alert-close"
            onClick={onClose}
            aria-label={tr('Bezárás', 'Close')}
          >
            ×
          </button>
        </div>

        <div className="modal-body about-body">
          <div className="about-section">
            <h3>{tr('Alkalmazás és szerző', 'Application & Author')}</h3>
            <dl className="about-meta">
              <dt>{tr('Név', 'Name')}</dt>
              <dd>WebRadio Station Manager</dd>
              <dt>{tr('Verzió', 'Version')}</dt>
              <dd className="mono">{displayVersion}</dd>
              <dt>{tr('Szerző', 'Author')}</dt>
              <dd>
                {tr('Szabó László „Macsek”', 'László "Macsek" Szabó')}{' '}
                <a href={AUTHOR_URL} target="_blank" rel="noreferrer">
                  @ethsol
                </a>
              </dd>
              <dt>{tr('Licenc', 'License')}</dt>
              <dd>MIT License — Copyright (c) 2026 László Szabó (ethsol)</dd>
              <dt>{tr('Projekt repó', 'Repository')}</dt>
              <dd>
                <a href={REPO_URL} target="_blank" rel="noreferrer">
                  {REPO_URL}
                </a>
              </dd>
            </dl>
          </div>

          <div className="about-section">
            <h3>{tr('Köszönetnyilvánítás / Credits', 'Credits')}</h3>
            <ul className="about-list">
              <li>
                <strong>Scott Barber</strong> —{' '}
                {tr(
                  'az eredeti Station Manager koncepciójának és munkafolyamatának megalkotója',
                  'creator of the original Station Manager concept and workflow'
                )}{' '}
                (<span className="mono">tools/stationmanager_readme.md</span>).
              </li>
              <li>
                <strong>Simon Zsolt (SimZs)</strong> —{' '}
                {tr(
                  'a FusionBeat projekt, az ESP32-S3 firmware és a rádió oldali protokoll készítője:',
                  'creator of the FusionBeat project, ESP32-S3 firmware, and radio protocol:'
                )}{' '}
                <a href={FUSIONBEAT_URL} target="_blank" rel="noreferrer">
                  github.com/SimZs/FusionBeat
                </a>
                .
              </li>
            </ul>
            <p className="muted small about-note">
              {tr(
                'Ez az alkalmazás nem hivatalos FusionBeat komponens, hanem független, nulláról írt kompatibilis eszköz (nem tartalmazza az eredeti Windowsos program vagy a firmware forráskódját).',
                'This application is not an official FusionBeat component, but an independent from-scratch compatible tool (it contains no source code from the original Windows tool or the firmware).'
              )}
            </p>
          </div>

          <div className="about-section about-disclaimer">
            <h3>{tr('Felelősségkizárás', 'Disclaimer')}</h3>
            <p className="small">
              {tr(
                'A rádióstreamek, állomáslogók és külső metaadat-szolgáltatások (Radio Browser API, Wikimedia Commons, MyOnlineRadio) szerzői joga az adott rádióadókat / jogtulajdonosokat illeti. A szoftver „AS IS”, garanciavállalás nélkül használható. Rádióra írás előtt ajánlott biztonsági mentést készíteni a Mentés (Export) gombbal.',
                'Radio streams, station logos, and external metadata services (Radio Browser API, Wikimedia Commons, MyOnlineRadio) belong to their respective stations and rights holders. This software is provided "AS IS" without warranty. Creating a backup with Save (Export) before writing to your radio is recommended.'
              )}
            </p>
          </div>

          <div className="modal-footer">
            <button type="button" className="btn btn-primary" onClick={onClose}>
              {tr('Bezárás', 'Close')}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
