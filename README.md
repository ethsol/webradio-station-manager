# FusionBeat Web Station Manager

Platformfüggetlen, böngészőből használható Station Manager webalkalmazás és Go alapú helyi segédszerver a FusionBeat ESP32-S3 webrádióhoz.

## Funkciók (2. Fázis – teljes ESP32-S3 bekötés)
- `cmd/server/` – Go HTTP szerver, beágyazott (`go:embed`) SPA kiszolgálással, asztali mód (`127.0.0.1:8080`, automatikus `8081..8099` portkereséssel) és automatikus böngésző-megnyitással
- `internal/radio/`:
  - `MockRadioClient` – helyi munkaterület (staging) gyors, flash-koptatás nélküli szerkesztéshez
  - `Esp32RadioClient` – valós HTTP kliens a FusionBeat ESP32-S3 végpontjaihoz:
    - szekvenciális kérések egyetlen sor/mutex mögött (max. 2 ESP32 kliens socket)
    - `503` / átmeneti hálózati hiba újrapróbálás, tiszta timeoutok
    - `POST /api/station-manager` (`begin` / `end`) session-kezelés 5 perces lease automatikus hosszabbítással és garantált `end` lezárással hiba esetén is
    - `GET /api/player` állapotlekérdezés és `GET /api/station-logo?list=1` LittleFS `#storage` ellenőrzés (64 KiB biztonsági tartalék)
    - Írás előtti validáció (max. 512 állomás, max. 96 kedvenc, max. 256 KiB payload, becsült LittleFS hely >= 64 KiB tartalékkal)
    - Szigorú feltöltési sorrend: `begin` → árva `.png`-k törlése (`map.csv` és `plmode*.png` védett!) → új/módosult `.png`-k feltöltése → `map.csv` legutoljára → `POST /api/playlist` (V3 + 6. gain oszlop) → `end`
- `internal/api/` – REST + SSE API végpontok (beállítások perzisztálása, `POST /api/radio/test`, `POST /api/radio/read`, `POST /api/radio/write`, `/api/radio/sync/.../events`, META Manager, Radio Browser, MyOnlineRadio ID kereső, logókereső/konverter)
- `web/` – Vite + React + TypeScript SPA:
  - Futásidejű `Mock` / `ESP32 Rádió` módválasztó, `Radio IP` mező (perzisztált) és **Kapcsolat tesztelése** gomb
  - Állapotkártya (lejátszási állapot, szabad LittleFS tárhely, 64 KiB tartalék figyelmeztetés, szinkronizálatlan állapot jelzése)
  - Valós idejű SSE folyamatjelző **Beolvasás rádióból** / **Írás rádióra** műveleteknél
- `Dockerfile` és `docker-compose.yml` – multi-stage konténerbuild (`NO_BROWSER=1` alapértelmezve)

## Fejlesztői futtatás (lokálisan)
```bash
# 1. Frontend build (szükséges a go:embed miatt)
cd web && npm install && npm run build && cd ..

# 2. Ellenőrzés, tesztek és szerver indítás
go vet ./...
go test -race -v ./...
go run ./cmd/server
```
Asztali módban a szerver automatikusan a `127.0.0.1:8080` címen indul (foglalt portnál `8081..8099` között keres szabad portot), és megnyitja az alapértelmezett böngészőt.

### Parancssori kapcsolók és környezeti változók
- `--lan` – kötés `:8080`-ra (minden hálózati interfész, Docker/LAN eléréshez)
- `--listen` / `LISTEN_ADDR` – explicit kötési cím (pl. `127.0.0.1:8080` vagy `:8080`)
- `--no-browser` / `NO_BROWSER=1` – ne nyissa meg automatikusan a böngészőt indításkor
- `--data-dir` / `MOCK_RADIO_DIR` – helyi munkaterület / adatmappa (alapértelmezett: `./data/mock-radio`)
- `MOCK_SEED` – mintaállomások létrehozása üres munkaterületen (alapértelmezett: `true`)

## Önálló Windows `.exe` készítése (cross-compile)
Linuxról vagy macOS-ről egyetlen önálló, futtatható Windows bináris (a beágyazott webes UI-val együtt):

```bash
# 1. Frontend lefordítása
cd web && npm ci && npm run build && cd ..

# 2. Windows 64-bit .exe fordítása (CGO nélkül)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w" \
  -o fusionbeat-station-manager.exe ./cmd/server
```

### Használat Windowson
1. Másold a `fusionbeat-station-manager.exe` fájlt egy tetszőleges mappába.
2. Indítsd el dupla kattintással — alapértelmezetten a `127.0.0.1:8080` helyi címre köt (nem ugrik fel Windows tűzfal-ablak), és automatikusan megnyitja a böngészőt.
3. Ha a `8080`-as port foglalt, automatikusan választ egy szabad portot `8081..8099` között.
4. A fejlécben válts **ESP32 Rádió** módra, add meg a rádió IP-címét (pl. `192.168.1.50` vagy `fusionbeat.local`), majd kattints a **Kapcsolat tesztelése** és a **Beolvasás rádióból** gombra.
5. Szerkeszd a listát és a logókat kényelmesen helyben (nem koptatja a rádió flash memóriáját), majd az **Írás rádióra** gombbal töltsd fel a változtatásokat.
6. Kilépéshez nyomj `Ctrl+C`-t vagy egyszerűen zárd be a konzolablakot.

## Docker futtatás
A `Dockerfile` alapértelmezetten `LISTEN_ADDR=:8080` és `NO_BROWSER=1` beállítással fut:
```bash
docker compose up --build
```
*(Linuxon `.local` mDNS névfeloldáshoz kapcsold be a `network_mode: host` opciót a `docker-compose.yml`-ben.)*
