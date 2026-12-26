# FusionBeat Web Station Manager

Platformfüggetlen, böngészőből használható Station Manager webalkalmazás és Go alapú helyi segédszerver a FusionBeat ESP32-S3 webrádióhoz.

## Jelenlegi állapot (1. Fázis – 1. lépés)
Ez a repó jelenleg a futtatható alapvázat tartalmazza:
- `cmd/server/` – Go HTTP szerver (`:8080`), beágyazott (`go:embed`) SPA kiszolgálással és graceful shutdownnal
- `internal/radio/` – `RadioClient` interfész és fájl alapú `MockRadioClient` implementáció (`stations.json` + `logos/`)
- `internal/api/` – REST végpontok:
  - `GET /api/health`
  - `GET /api/radio/status`
  - `GET /api/radio/stations`, `PUT /api/radio/stations`
  - `GET /api/radio/logos`, `GET/PUT/DELETE /api/radio/logos/{name}`
- `web/` – Minimál Vite + React + TypeScript SPA, amely megjeleníti a `/api/health`, `/api/radio/status` és `/api/radio/stations` állapotát
- `Dockerfile` és `docker-compose.yml` – multi-stage konténerbuild

## Fejlesztői futtatás (lokálisan)
```bash
# 1. Frontend build (szükséges a go:embed miatt)
cd web && npm install && npm run build && cd ..

# 2. Tesztek és szerver indítás
go test ./...
go run ./cmd/server
```
Ezután nyisd meg: `http://localhost:8080`

Környezeti változók:
- `LISTEN_ADDR` (alapértelmezett: `:8080`)
- `MOCK_RADIO_DIR` (alapértelmezett: `./data/mock-radio`)
- `MOCK_SEED` (alapértelmezett: `true` – mintaállomások létrehozása, ha a fájl még nem létezik)

## Docker futtatás
```bash
docker compose up --build
```
